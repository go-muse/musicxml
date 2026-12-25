package musicxml

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/go-muse/musicxml/validation"
)

// assessmentOptions is the normalized form of SourceOptions, ModelOptions,
// GraphOptions and MXLGraphOptions that the engine adapters share.
type assessmentOptions struct {
	Profile      validation.ProfileID
	Budgets      validation.Budgets
	DTD          *DTDOptions
	Dictionaries *DictionaryOptions
	Context      validation.ContextFamilies
}

// DecodeAssessmentOptions configures strict loading (scenario 2). Nil
// Assessment and an empty Profile select validation line 2, ProfileSourceLine,
// and line 3, ProfileModelSemantics. A nonempty Profile must be
// ProfileSourceLine; it cannot narrow validation. Budgets are shared by
// both lines and the dictionary set of line 3. Decode remains the separate
// conversion-only API (scenario 1).
type DecodeAssessmentOptions struct {
	Decode     DecodeOptions
	Assessment *SourceOptions
	// Lenient returns the converted document even when an assessment finds
	// violations or is incomplete, with err == nil and DecodeResult.Accepted
	// false. Operational failures still return an error and no document:
	// malformed XML, I/O, cancellation, resource limits, conversion failure,
	// dictionary import failure and invalid configuration. The model is
	// assessed even after source findings, so both reports are complete.
	Lenient bool
	// SourceValues fills DecodeResult.SourceValues with the exact numeric
	// values of the source, read from the same parse that builds the model.
	// The reports, the conversion and the model stay those of the call
	// without it. The source is then judged apart from its projection: a
	// value the model cannot hold unchanged does not reject a valid source
	// that SourceValues holds exactly. A document whose float64 fields round
	// such values comes back, Accepted in the strict mode, with a
	// *ProjectionError; a value beyond its Go type leaves only the
	// *ConversionError. Both match ErrInexactProjection, not
	// ErrInvalidDocument.
	SourceValues bool
}

// DecodeResult preserves the reports of validation line 2 (SourceLine, the
// original source) and line 3 (ModelLine, the converted model) separately.
// Document is nonnil only after conversion, source EOF, and both lines
// succeed. ModelLine may be unrequested after an earlier failure or
// model-session startup failure; it does not distinguish those cases. Converted
// means successful mapping under the existing Go model contract, not exact
// numeric or lexical round-trip equality.
// Conversion.Findings is optional bounded detail; State and the returned typed
// error remain authoritative if the diagnostic quota omits that detail.
type DecodeResult struct {
	Document   Document
	SourceLine validation.Report
	ModelLine  validation.Report
	Conversion validation.ConversionResult
	// Accepted reports that conversion succeeded and both the source and the
	// model assessment were accepted. In the default strict mode Document is
	// non-nil exactly when Accepted. In the lenient mode Document is also
	// returned when Accepted is false. With SourceValues, line 2 accepts a
	// valid source although the model rounds some of its values, and the
	// returned error is then a *ProjectionError.
	Accepted bool
	// SourceValues holds the exact numeric values of the source when
	// DecodeAssessmentOptions.SourceValues asks for them; nil otherwise or
	// when the source could not be opened. It is returned with every result
	// that read the source, including a rejection or a failed conversion, so
	// a value the model rounds or cannot hold is still visible. Owner links
	// are set only with a returned Document.
	SourceValues *SourceValues
}

// ConversionError preserves a model-mapping failure independently of source
// conformance. A machine-range failure is Unrepresentable and does not itself
// match ErrInvalidDocument. Cause retains the original mapper or transport error.
type ConversionError struct {
	State validation.ConversionState
	Cause error
}

// Error describes the conversion state and, when present, its cause.
func (e *ConversionError) Error() string {
	if e == nil {
		return "musicxml: nil conversion error"
	}
	message := "musicxml: model conversion " + string(e.State)
	if e.Cause != nil {
		message += ": " + e.Cause.Error()
	}
	return message
}

// Is matches ErrInexactProjection in the state
// validation.ConversionUnrepresentable: a value beyond its field's Go type.
func (e *ConversionError) Is(target error) bool {
	return e != nil && target == ErrInexactProjection && e.State == validation.ConversionUnrepresentable
}

// Unwrap preserves the original conversion cause for errors.Is and errors.As.
func (e *ConversionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// InspectXML assesses original XML once without building a Go document. Ordinary
// normative findings have a nil operation error; inspect Report.Satisfied for
// acceptance. Fatal syntax, I/O, capability, cancellation and resource errors
// return the best partial report with their causes. The input is never closed.
//
// Positions use original, zero-based byte offsets including any BOM, with
// one-based decoded-character line/column coordinates. CRLF is one line break.
// If either coordinate exceeds the host integer range, both are omitted as 0/0
// for the rest of the source; original-byte offsets remain available.
// Overlong display paths are omitted without dropping occurrence IDs/positions.
// Context is checked during parsing and evaluation; it cannot interrupt a Read
// blocked inside an arbitrary reader, which must provide its own cancellation.
//
// InspectXML is a diagnostic tool outside the three scenarios. An empty
// Profile selects ProfileSourceSemantics with the bundled required
// dictionaries, or options.Dictionaries: every source rule, including the
// line-3 rules that strict loading checks on the model. ProfileSourceLine
// gives the line-2 report of DecodeAssessed. Otherwise Profile must be a
// source-target profile, and a non-nil options.Dictionaries requires a
// dictionary or semantic one.
func InspectXML(ctx context.Context, reader io.Reader, options SourceOptions) (report validation.Report, err error) {
	normalized := options.internal()
	if assessment, dictionaries, ok := normalized.scenario(profileSourceSemantics); ok {
		return inspectXMLWithDictionaries(ctx, reader, dictionaryAssessmentOptions{Assessment: assessment, Dictionaries: dictionaries})
	}
	run, err := newSourceAssessmentRun(ctx, reader, DecodeOptions{}, &normalized, false)
	if err != nil {
		if run != nil {
			return run.startupReport, err
		}
		return validation.Report{}, err
	}
	err = run.drain()
	report, finishErr := run.finish(err)
	return report, errors.Join(err, finishErr)
}

// DecodeAssessed is scenario 2, strict loading of one MusicXML document: it
// returns a valid MusicXML 4.0 structure or an error. Validation line 1 is the
// XML decoder. Line 2, ProfileSourceLine, runs while the document is read and
// checks what the converted structure cannot show: XSD on the original bytes
// and their DTD infoset, source provenance, schema hints and the numeric
// values the Go model cannot hold. Line 3, ProfileModelSemantics, checks the
// converted structure exactly as AssessModel does (scenario 3). Source
// observation precedes namespace filtering and skipped fields; model
// assessment walks the converted graph directly, without encoding/replay.
// After recoverable conversion failure, the healthy parser is drained so later
// source violations remain visible. Line 3 runs only after line 2 and
// conversion accept the document. Both lines share one finite budget account;
// the bundled pinned canonical SMuFL and IPA representation data serve line 3,
// which obtains them when it starts, so in the strict mode a document line 2
// rejects never opens a dictionary source. A dictionary import that fails but still returns a set keeps line 3
// running, so that its report shows the unavailable evidence; the failure
// still rejects the document.
//
// Nil/empty assessment options enable both validation lines. A narrower profile is
// a configuration error. options.Assessment.Dictionaries replaces the bundled
// required dictionary data and must select canonical SMuFL and IPA
// representation relations. By default, violated, incomplete or unavailable
// assessment never returns a document; nil operation error alone is not
// acceptance. options.Lenient returns the document with its reports instead,
// and DecodeResult.Accepted tells the two outcomes apart. The profiles
// retain their bounded coverage: unsupported cases remain incomplete. No DTD,
// schema, dictionary or linked resource is fetched. The input is never closed.
// A DOCTYPE external subset is read from the bundled official MusicXML DTDs
// or options.Decode.DTD; an unrecognized one cannot satisfy this loader.
// Ordinary Decode provides conversion only, not validation.
// InspectXML documents source coordinates and cancellation limits.
//
// Any binary referencing DecodeAssessed embeds all five bundled dictionary
// components, even with custom dictionary options; API.md lists the other
// entry points that do.
// Distribute their notice/license files; see THIRD_PARTY_NOTICES.md.
//
// ValidationError contains stored normative/model failure details, possibly
// empty when diagnostic quotas omit them. SourceLine and ModelLine preserve
// authoritative counts and completion separately; Conversion describes
// mapping, not acceptance.
func DecodeAssessed(ctx context.Context, reader io.Reader, options DecodeAssessmentOptions) (DecodeResult, error) {
	var assessment *dictionaryAssessmentOptions
	if options.Assessment != nil {
		assessment = &dictionaryAssessmentOptions{Assessment: options.Assessment.internal()}
		if dictionaries := options.Assessment.Dictionaries; dictionaries != nil {
			assessment.Dictionaries = *dictionaries
		}
		assessment.Assessment.Dictionaries = nil
	}
	return decodeValidatedValues(ctx, reader, options.Decode, assessment, options.Lenient, options.SourceValues)
}

// decodeAssessedRun preserves the single source/parser owner for both the
// original public API and additive capability wrappers.
func decodeAssessedRun(ctx context.Context, run *sourceAssessmentRun, loadModel func() (assessmentRunConfig, error), lenient bool) (result DecodeResult, err error) {
	result.Conversion.State = validation.ConversionIncomplete
	// The mapping decoder only receives namespace-neutral projected elements and
	// the existing allowlisted expanded attributes. Its namespace table is empty.
	projected := run.source.musicXMLTokens()
	modelTokens := &assessedModelTokenReader{source: projected, account: run.account, ctx: ctx, observer: run.source.observer}
	document, mapErr := decodeProjectedDocument(xml.NewTokenDecoder(modelTokens))
	var conversionErr error
	conversionLocation := validation.Location{Target: validation.TargetSource, DocumentID: run.documentID, Entry: run.entry}
	var conversionNode validation.NodeID
	if mapErr != nil {
		state := validation.ConversionFailed
		switch {
		case errors.Is(mapErr, strconv.ErrRange):
			state = validation.ConversionUnrepresentable
		case run.source.failure != nil || sourceFatalError(mapErr):
			state = validation.ConversionIncomplete
		}
		result.Conversion.State = state
		conversionErr = &ConversionError{State: state, Cause: mapErr}
		conversionLocation = modelTokens.last.location
		conversionNode = modelTokens.last.node
	} else {
		result.Conversion.State = validation.ConversionConverted
	}
	var converted Document
	if mapErr == nil {
		converted = document
	}
	// Never ask the failed reflection decoder to resume. Only the independent,
	// authoritative source owner can safely continue after UnmarshalXML unwinds.
	sourceErr := run.source.failure
	if sourceErr == nil && !sourceFatalError(mapErr) {
		sourceErr = run.drain()
	} else if sourceErr == nil {
		sourceErr = mapErr
	}
	// The candidate remains live through root/identity/report finalization and
	// source acceptance. Releasing it earlier would admit overlapping retained
	// data against a budget that no longer represented the live operation.
	report, reportLease, finishErr := run.finishRetained(sourceErr)
	result.SourceLine = report
	if conversionErr != nil && result.Conversion.State != validation.ConversionIncomplete {
		result.Conversion.Findings = run.conversionFinding(result.Conversion.State, conversionLocation, conversionNode)
	}
	// Acceptance errors describe the assessments; every other error is an
	// operational failure, which no mode tolerates. The lenient mode still
	// assesses the model after source findings, so that both reports exist.
	acceptanceErr := sourceAcceptanceError(report)
	// With SourceValues, a value the model cannot hold unchanged is a limit
	// of the projection, not of the source: line 2 accepts the document when
	// its representability failures are its only ones and SourceValues
	// holds each such value exactly. The failures stay in the report.
	if acceptanceErr != nil && run.source.values != nil && sourceErr == nil && run.source.eof {
		if failures, ok := reportOnlyModelFailures(report); ok {
			if run.source.values.accounts(failures) {
				acceptanceErr = nil
			}
		}
	}
	// A conversion error that already wraps the source failure carries its
	// text; joining the failure again would only repeat it.
	joinedSourceErr := sourceErr
	if conversionErr != nil && sourceErr != nil && errors.Is(conversionErr, sourceErr) {
		joinedSourceErr = nil
	}
	operationErr := errors.Join(conversionErr, joinedSourceErr, finishErr)
	modelAssessed := false
	if operationErr == nil && (acceptanceErr == nil || lenient) {
		// Line 3 imports its dictionaries only now. An import failure that
		// still returned a set lets line 3 run, so that its report shows the
		// unavailable dictionary evidence; the failure still rejects the
		// document.
		modelConfig, importErr := loadModel()
		operationErr = importErr
		if modelConfig.Dictionaries != nil {
			var modelErr error
			var modelStatus modelWalkStatus
			result.ModelLine, modelStatus, modelErr = assessModelWithConfig(ctx, document, modelConfig, modelWalkOptions{})
			operationErr = errors.Join(importErr, modelErr, modelConfig.Dictionaries.Close())
			acceptanceErr = errors.Join(acceptanceErr, modelAcceptanceError(result.ModelLine, modelStatus))
			modelAssessed = true
		}
	}
	accepted := operationErr == nil && acceptanceErr == nil && modelAssessed
	err = operationErr
	if !lenient {
		err = errors.Join(operationErr, acceptanceErr)
	}
	// Both reports and the candidate coexist throughout the model phase.
	// Closing the lease releases accounting, never the caller-owned report.
	err = errors.Join(err, reportLease.Close())
	if err != nil {
		document = nil
	}
	cleanupErr := modelTokens.close()
	err = errors.Join(err, cleanupErr)
	if values := run.source.values; values != nil {
		var valuesErr error
		result.SourceValues, valuesErr = values.finish(converted, err == nil, run.source.eof && run.source.failure == nil)
		if result.SourceValues != nil {
			values.resolveLinks()
		}
		err = errors.Join(err, valuesErr)
	}
	if err == nil {
		result.Document = document
		result.Accepted = accepted
		if values := run.source.values; values != nil && result.SourceValues != nil {
			err = sourceProjectionError(values)
		}
	}
	return result, err
}

// sourceProjectionError reports the rounded values of a returned document.
func sourceProjectionError(values *sourceValueRecorder) error {
	if rounded := values.rounded(); rounded != 0 {
		return &ProjectionError{Rounded: rounded}
	}
	return nil
}

// reportOnlyModelFailures reports that failed model-category decisions are
// the only reason report is not satisfied, and counts them. In a source
// report they are the representability rule's failures, one per element.
func reportOnlyModelFailures(report validation.Report) (uint64, bool) {
	failures := report.ModelFailures
	if failures == 0 || report.BlockingProblems < failures {
		return 0, false
	}
	report.BlockingProblems -= failures
	report.ModelFailures = 0
	return failures, report.Satisfied()
}

// bundleOnlyModelFailures is reportOnlyModelFailures for every report of a
// complete bundle: the package report and each resource's. It returns 0
// when another failure, or none, leaves the bundle unsatisfied.
func bundleOnlyModelFailures(bundle validation.AssessmentBundle) uint64 {
	if !bundle.EnumerationComplete() {
		return 0
	}
	if _, failed := bundle.Failure(); failed {
		return 0
	}
	var failures uint64
	reports := []validation.Report{bundle.PackageReport()}
	for _, report := range bundle.Resources() {
		reports = append(reports, report)
	}
	for _, report := range reports {
		if report.Satisfied() {
			continue
		}
		n, ok := reportOnlyModelFailures(report)
		if !ok {
			return 0
		}
		failures += n
	}
	return failures
}

type sourceAssessmentConfig struct {
	assessmentRunConfig
	ByteOwner sourceByteOwner
}

type sourceAssessmentRun struct {
	ctx               context.Context
	account           *validation.Account
	session           *validation.Session
	source            *observingXMLSource
	documentID, entry string
	inputFinished     bool
	startupReport     validation.Report
}

// Public wrappers alone create the root account. Resource orchestration supplies
// the same account to every child via newSourceAssessmentRunWithConfig.
func newSourceAssessmentRun(ctx context.Context, reader io.Reader, decode DecodeOptions, assessment *assessmentOptions, converting bool) (*sourceAssessmentRun, error) {
	if err := assessmentContext(ctx, "canceled-before-source"); err != nil {
		return nil, err
	}
	if nilValue(reader) {
		return nil, ErrNilReader
	}
	maxDepth, err := decode.xmlDepth()
	if err != nil {
		return nil, err
	}
	if assessment == nil {
		return nil, &validation.ConfigurationError{Field: "assessment", Reason: "source assessment requires an explicit configuration"}
	}
	engine, err := sourceAssessmentEngineForProfile(assessment.Profile)
	if err != nil {
		return nil, err
	}
	account, err := validation.NewBudgetAccount(assessment.Budgets)
	if err != nil {
		return nil, err
	}
	config := &sourceAssessmentConfig{assessmentRunConfig: assessmentRunConfig{Account: account, DocumentID: sourceDocumentID, Profile: assessment.Profile, Engine: engine, DTD: assessment.DTD, Context: assessment.Context}, ByteOwner: sourceBytesPrimary}
	return startLegacySourceRun(ctx, reader, maxDepth, decode.DTD, config, converting)
}

// Source assessment always requires an existing account and an explicit selected
// profile. Ordinary conversion does not use this adapter.
func newSourceAssessmentRunWithConfig(ctx context.Context, reader io.Reader, decode DecodeOptions, config *sourceAssessmentConfig, converting bool) (*sourceAssessmentRun, error) {
	if err := assessmentContext(ctx, "canceled-before-source"); err != nil {
		return nil, err
	}
	if nilValue(reader) {
		return nil, ErrNilReader
	}
	maxDepth, err := decode.xmlDepth()
	if err != nil {
		return nil, err
	}
	return startLegacySourceRun(ctx, reader, maxDepth, decode.DTD, config, converting)
}

// startLegacySourceRun receives the validated decode depth from its caller.
func startLegacySourceRun(ctx context.Context, reader io.Reader, maxDepth int, dtd *DTDOptions, config *sourceAssessmentConfig, converting bool) (*sourceAssessmentRun, error) {
	if config == nil {
		return nil, &validation.ConfigurationError{Field: "source assessment config", Reason: "must not be nil"}
	}
	if err := config.validate(validation.TargetSource); err != nil {
		return nil, err
	}
	if err := config.ByteOwner.validate(); err != nil {
		return nil, err
	}
	settings, observe := legacySourceXML(ctx, config, maxDepth, dtd, converting)
	return startObservedXML(reader, settings, config.assessmentRunConfig, observe)
}

// startObservedXML binds a preflighted session to an explicit XML policy.
// Only evidence publication depends on the session. The scanner, its limits
// and the conversion projection are the same as for an unobserved source.
func startObservedXML(reader io.Reader, settings sourceXMLConfig, config assessmentRunConfig, observe sourceObservation) (*sourceAssessmentRun, error) {
	if settings.Account == nil || settings.Account != config.Account {
		return nil, &validation.ConfigurationError{Field: "Account", Reason: "XML processing and assessment must share one account"}
	}
	session, err := config.begin(settings.Context)
	if err != nil {
		return nil, err
	}
	run := &sourceAssessmentRun{ctx: settings.Context, account: settings.Account, session: session, documentID: config.DocumentID, entry: config.Entry}
	fail := func(cause error) (*sourceAssessmentRun, error) {
		report, finishErr := run.finish(cause)
		run.startupReport = report
		return run, errors.Join(cause, finishErr)
	}
	run.source, err = newXMLSource(reader, settings)
	if err != nil {
		return fail(err)
	}
	if err := run.attachObserver(config, observe); err != nil {
		return fail(err)
	}
	return run, nil
}

func (run *sourceAssessmentRun) attachObserver(config assessmentRunConfig, observe sourceObservation) error {
	var err error
	run.source.observer, err = newSourceFactObserverWithIdentity(run.ctx, run.session, run.account, run.documentID, run.entry)
	if err != nil {
		return err
	}
	run.source.observer.sourceDeclarations = observe.declarations
	run.source.observer.sourceDTDIDs = observe.dtdIDs
	run.source.observer.captureAttributeLexical = observe.lexical
	if observe.origins {
		const originBridgeBytes = 512
		if err := run.account.Charge(validation.BudgetBufferedBytes, originBridgeBytes); err != nil {
			return err
		}
		run.source.observer.retained += originBridgeBytes
		run.source.observer.origins = &sourceOriginObserver{engine: config.Engine, session: run.session, profile: config.Profile}
	}
	return nil
}

func (r *sourceAssessmentRun) drain() error {
	if r.inputFinished || r.source == nil {
		return &validation.SessionError{Operation: "source drain", Reason: "input unavailable or finalized"}
	}
	for {
		_, err := r.source.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// finishInput closes only adapter-owned parsing state and returns the exact
// completion for one terminal core finalizer. A future resource finalizer uses
// this same seam before exporting its owned snapshot and cleaning the session.
func (r *sourceAssessmentRun) finishInput(cause error) (validation.Completion, error) {
	if r.inputFinished {
		return validation.Completion{}, &validation.SessionError{Operation: "source finish", Reason: "input already finalized"}
	}
	r.inputFinished = true
	var summary sourceXMLSummary
	inputComplete := false
	if r.source != nil {
		summary = r.source.lexical.Summary()
		inputComplete = r.source.eof && summary.InputComplete
		if r.source.failure != nil && !errors.Is(cause, r.source.failure) {
			cause = errors.Join(r.source.failure, cause)
		}
		if inputComplete && cause == nil {
			cause = r.source.observer.sealSourceOrigins(r.ctx)
			if cause == nil {
				cause = r.source.observer.sealSourceDTDIDs(r.ctx)
			}
		}
		cause = errors.Join(cause, r.source.observer.close())
		if r.source.detach == nil {
			cause = errors.Join(cause, r.source.lexical.Close())
		}
	}
	syntax := validation.SyntaxIncomplete
	if summary.SyntaxComplete {
		syntax = validation.SyntaxWellFormed
	} else {
		var syntaxErr *xml.SyntaxError
		if errors.As(cause, &syntaxErr) || errors.Is(cause, ErrEmptyDocument) {
			syntax = validation.SyntaxMalformed
		}
	}
	return validation.Completion{InputComplete: inputComplete, Syntax: syntax, Cause: cause}, nil
}

func (r *sourceAssessmentRun) finish(cause error) (validation.Report, error) {
	completion, err := r.finishInput(cause)
	if err != nil {
		return validation.Report{}, err
	}
	return r.session.Finish(r.ctx, completion)
}

func (r *sourceAssessmentRun) finishRetained(cause error) (validation.Report, *validation.ReportLease, error) {
	completion, err := r.finishInput(cause)
	if err != nil {
		return validation.Report{}, nil, err
	}
	return r.session.FinishWithRetainedReport(r.ctx, completion)
}

func sourceFatalError(err error) bool {
	return err != nil && (errors.Is(err, validation.ErrResourceLimit) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, validation.ErrInvalidSession))
}
func sourceAcceptanceError(report validation.Report) error {
	if report.Satisfied() {
		return nil
	}
	// A failed model-category rule, such as a value the Go model cannot hold
	// unchanged, rejects the document like a normative violation. It is counted
	// in ModelFailures and as a blocking problem, not in Counts.
	issues := make([]ValidationIssue, 0)
	for _, finding := range report.Findings {
		if finding.Outcome == validation.OutcomeFail && (finding.Category == validation.CategoryNormative || finding.Category == validation.CategoryModel) {
			issues = append(issues, assessmentIssue(finding))
		}
	}
	var invalid error
	if report.Conformance == validation.ConformanceViolated || report.ModelFailures != 0 {
		invalid = &ValidationError{Issues: issues}
		if report.DiagnosticsTruncated {
			// Counts measure rule evaluations, not individual details. Preserve
			// only stored details in Issues; a bounded operation summary neither
			// invents missing locations nor consumes another diagnostic slot.
			invalid = fmt.Errorf("%w; source assessment: failed rule evaluations: %d; diagnostic details were truncated", invalid, report.Counts.Fail+report.ModelFailures)
		}
	}
	if !report.AssessmentComplete || !report.InputComplete || report.Syntax != validation.SyntaxWellFormed || report.BlockingProblems > report.ModelFailures || report.Terminal != nil || report.Counts.Unknown != 0 || report.Counts.Unsupported != 0 || report.Counts.Blocked != 0 || invalid == nil {
		return errors.Join(invalid, &validation.IncompleteError{Reason: "source-profile-not-satisfied"})
	}
	return invalid
}
func (r *sourceAssessmentRun) conversionFinding(state validation.ConversionState, location validation.Location, node validation.NodeID) []validation.Finding {
	if r.account == nil {
		return nil
	}
	size := int64(256 + len(location.Path))
	// Diagnostic exhaustion is storage truncation; conversion State and the typed
	// operation error remain authoritative even when this optional detail is lost.
	used, _ := r.account.Usage(validation.BudgetDiagnostics)
	byteUsage, _ := r.account.Usage(validation.BudgetDiagnosticBytes)
	limits := r.account.Limits()
	if used >= limits.MaxDiagnostics || size > limits.MaxDiagnosticBytes-byteUsage {
		return nil
	}
	if err := r.account.Charge(validation.BudgetDiagnosticBytes, size); err != nil {
		return nil
	}
	if err := r.account.Charge(validation.BudgetDiagnostics, 1); err != nil {
		return nil
	}
	return []validation.Finding{{Decision: validation.Decision{Rule: validation.RuleKey{ID: "musicxml.model-conversion", Revision: 1}, Subject: validation.NodeRef{DocumentID: r.documentID, Node: node}, Outcome: validation.OutcomeFail, Reason: validation.Code(state)}, Category: validation.CategoryModel, Location: location}}
}

// assessedModelTokenReader reserves logical model-candidate retention before
// handing each projected token to reflection/generated unmarshalling. The
// allowance is deliberately separate from parser/session copies, not a claim to
// measure Go allocator overhead. The caller owns a successful model after return.
type assessedModelTokenReader struct {
	source   xml.TokenReader
	account  *validation.Account
	ctx      context.Context
	retained int64
	observer *sourceFactObserver
	scopes   []assessedModelScope
	last     assessedModelScope
}

type assessedModelScope struct {
	node     validation.NodeID
	location validation.Location
}

func (r *assessedModelTokenReader) Token() (xml.Token, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	token, err := r.source.Token()
	if err != nil || r.account == nil {
		return token, err
	}
	var size int64
	var scope assessedModelScope
	switch value := token.(type) {
	case xml.StartElement:
		size = 256 + int64(len(value.Name.Local)) + int64(len(value.Name.Space))
		if r.observer != nil {
			scope = assessedModelScope{node: r.observer.next, location: r.observer.last}
			size += 160 + int64(len(scope.location.Path))
		}
		for _, attr := range value.Attr {
			size += 96 + int64(len(attr.Name.Local)) + int64(len(attr.Name.Space)) + int64(len(attr.Value))
		}
	case xml.CharData:
		size = int64(len(value))
	}
	if err := r.account.Charge(validation.BudgetBufferedBytes, size); err != nil {
		return nil, err
	}
	r.retained += size
	// Track the projected mapping owner's start, not the latest source fact:
	// skipped nested content may be the last observed node when a scalar fails.
	switch token.(type) {
	case xml.StartElement:
		scope.location.Path = strings.Clone(scope.location.Path)
		if scope.location.Position != nil {
			position := *scope.location.Position
			scope.location.Position = &position
		}
		r.scopes = append(r.scopes, scope)
		r.last = scope
	case xml.EndElement:
		if len(r.scopes) > 0 {
			r.last = r.scopes[len(r.scopes)-1]
			r.scopes = r.scopes[:len(r.scopes)-1]
		}
	case xml.CharData:
		if len(r.scopes) > 0 {
			r.last = r.scopes[len(r.scopes)-1]
		}
	}
	return token, nil
}
func (r *assessedModelTokenReader) close() error {
	if r.account == nil {
		return nil
	}
	if err := r.account.Release(validation.BudgetBufferedBytes, r.retained); err != nil {
		return fmt.Errorf("musicxml: release candidate model: %w", err)
	}
	r.retained = 0
	r.scopes = nil
	r.last = assessedModelScope{}
	return nil
}

// decodeProjectedDocument maps the document element of a namespace-projected
// token stream into the model type its root names.
func decodeProjectedDocument(decoder *xml.Decoder) (Document, error) {
	start, err := readRoot(decoder)
	if err != nil {
		return nil, err
	}
	var document Document
	switch {
	case start.Name.Space != "":
		return nil, &UnsupportedRootError{Name: start.Name}
	case start.Name.Local == "score-partwise":
		document = &ScorePartwise{}
	case start.Name.Local == "score-timewise":
		document = &ScoreTimewise{}
	case start.Name.Local == "opus":
		document = &OpusDocument{}
	default:
		return nil, &UnsupportedRootError{Name: start.Name}
	}
	if err := decoder.DecodeElement(document, &start); err != nil {
		return document, err
	}
	return document, nil
}
