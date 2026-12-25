package musicxml

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"strconv"

	"github.com/go-muse/musicxml/validation"
)

// Acceptance describes the combined outcome of requested checks on a candidate.
type Acceptance string

// A missing candidate or an incomplete requested check takes precedence over
// a violation. Individual reports retain their own findings in either case.
const (
	AcceptanceUnchecked  Acceptance = ""
	AcceptanceAccepted   Acceptance = "accepted"
	AcceptanceRejected   Acceptance = "rejected"
	AcceptanceIncomplete Acceptance = "incomplete"
)

// XMLProcessingOptions fixes what conversion reads independently of assessment.
// Zero selects bounded full DTD processing with the bundled DTDs.
type XMLProcessingOptions struct {
	// Decode supplies the XML depth cap and the only caller DTD source.
	Decode DecodeOptions
	// Budgets bounds parsing, candidate construction and requested capture.
	// Zero fields select validation's finite defaults.
	Budgets validation.Budgets
	// GrammarOnly selects Decode's restricted DTD behavior. Limits still apply.
	GrammarOnly bool
}

// XMLReadOptions selects independent consumers of a single XML parse.
// Zero options convert without capture, assessment or an acceptance claim.
type XMLReadOptions struct {
	XML XMLProcessingOptions
	// SourceValues preserves exact numeric evidence and link occurrences.
	SourceValues bool
	// Source requests the corresponding InspectXML checks on the effective
	// stream. Leave Source.DTD nil. DTD profiles require full processing.
	Source *SourceOptions
	// Model requests AssessModel on the converted document.
	Model *ModelOptions
	// RequireValid also returns errors for violations and incomplete verdicts.
	// It requires at least one check and never hides the candidate.
	RequireValid bool
}

// XMLReadResult keeps the candidate, capture and assessment outcomes separate.
// A requested check that could not start has Requested set and is incomplete.
// An unrequested report is zero. Projection is also part of the returned error.
type XMLReadResult struct {
	Document      Document
	Conversion    validation.ConversionResult
	SourceValues  *SourceValues
	Projection    *ProjectionError
	Source, Model validation.Report
	Acceptance    Acceptance
}

// ReadXML converts one XML document and optionally preserves its exact source
// values and assesses the source, the model or both. It never closes r.
// Each assessment has its own finite account. An interrupted source observer
// leaves the parser, capture and model assessment free to continue.
//
// Check Document even on error. A violation, interrupted check or rounded
// projection can accompany a complete candidate. Failed conversion, malformed
// input, mandatory resource failure or cancellation withholds the document.
// Captured values then have no owners. With capture, exact evidence can account
// for a complete source report's representability-only failures. The report
// itself is unchanged and rounded values still produce a ProjectionError.
func ReadXML(ctx context.Context, r io.Reader, opts XMLReadOptions) (result XMLReadResult, err error) {
	result.Conversion.State = validation.ConversionIncomplete
	if opts.Source != nil {
		result.Source = requestedReport(validation.TargetSource, opts.Source.Profile.ID(), profileSourceSemantics)
	}
	if opts.Model != nil {
		result.Model = requestedReport(validation.TargetModel, opts.Model.Profile.ID(), profileModelSemantics)
	}
	if opts.Source != nil || opts.Model != nil {
		result.Acceptance = AcceptanceIncomplete
	} else if opts.RequireValid {
		return result, &validation.ConfigurationError{Field: "RequireValid", Reason: "request a source or model check"}
	}
	if err := assessmentContext(ctx, "canceled-before-source"); err != nil {
		return result, err
	}
	if nilValue(r) {
		return result, ErrNilReader
	}
	settings, err := opts.XML.settings(ctx)
	if err != nil {
		return result, err
	}
	var sourceCheck, modelCheck xmlReadCheck
	if opts.Source != nil {
		if opts.Source.DTD != nil {
			return result, &validation.ConfigurationError{Field: "Source.DTD", Reason: "use XML.Decode.DTD"}
		}
		sourceCheck, err = prepareXMLCheck(opts.Source.internal(), validation.TargetSource)
		if err != nil {
			return result, err
		}
		if opts.XML.GrammarOnly && observationForProfile(sourceCheck.config).origins {
			return result, &validation.ConfigurationError{Field: "GrammarOnly", Reason: "selected source profile requires full DTD processing"}
		}
	}
	if opts.Model != nil {
		modelCheck, err = prepareXMLCheck(opts.Model.internal(), validation.TargetModel)
		if err != nil {
			return result, err
		}
	}
	source, err := newXMLSource(r, settings)
	if err != nil {
		return result, err
	}
	defer source.lexical.Close()
	source.countInput = true
	if opts.SourceValues {
		source.values, err = newSourceValueRecorder(settings.Account, sourceDocumentID, "")
		if err != nil {
			return result, err
		}
		defer source.values.release()
	}
	if opts.Source != nil {
		sourceCheck.attach(source)
	}
	tokens := &assessedModelTokenReader{source: source.musicXMLTokens(), account: settings.Account, ctx: ctx}
	defer tokens.close()
	doc, state, parseErr := convertXMLSource(source, tokens)
	result.Conversion.State = state
	if source.detach != nil {
		source.detach(source.failure)
	}
	if sourceCheck.report.Requested {
		result.Source = sourceCheck.report
	}
	if doc != nil && opts.Model != nil && ctx.Err() == nil {
		modelCheck.assess(ctx, doc)
		if modelCheck.report.Requested {
			result.Model = modelCheck.report
		}
	}
	err = errors.Join(parseErr, sourceCheck.err, modelCheck.err)
	if canceled := ctx.Err(); canceled != nil {
		doc = nil
		if !errors.Is(err, canceled) {
			err = errors.Join(err, canceled)
		}
	}
	values := source.values
	if values != nil {
		captured, finishErr := values.finish(doc, doc != nil, source.eof && source.failure == nil)
		if finishErr != nil {
			// Owner resolution failed admission. Preserve the already charged
			// prefix without any model or owner claims.
			doc = nil
			captured, _ = values.finish(nil, false, false)
			err = errors.Join(err, finishErr)
		}
		values.resolveLinks()
		result.SourceValues = captured
		if doc != nil {
			if n := values.rounded(); n > 0 {
				result.Projection = &ProjectionError{Rounded: n}
				err = errors.Join(err, result.Projection)
			}
		}
	}
	result.Document = doc
	if doc != nil && result.Acceptance != AcceptanceUnchecked {
		result.Acceptance = AcceptanceAccepted
		result.combine(result.Source, sourceCheck.err, values)
		result.combine(result.Model, modelCheck.err, nil)
	}
	return result, errors.Join(err, result.Acceptance.requiredError(opts.RequireValid))
}

func (o XMLProcessingOptions) settings(ctx context.Context) (sourceXMLConfig, error) {
	depth, err := o.Decode.xmlDepth()
	if err != nil {
		return sourceXMLConfig{}, err
	}
	account, err := validation.NewBudgetAccount(o.Budgets)
	if err != nil {
		return sourceXMLConfig{}, err
	}
	// Keep scanner evidence and its cost fixed even with no observer.
	full := !o.GrammarOnly
	return sourceXMLConfig{Context: ctx, Account: account, MaxDepth: depth, DTD: newSourceDTDResolver(o.Decode.DTD),
		InternalDTD: full, CaptureAttributeLexical: full, CaptureDTDIDs: full}, nil
}

func requestedReport(target validation.Target, id, fallback validation.ProfileID) validation.Report {
	if id == "" {
		id = fallback
	}
	return validation.Report{Requested: true, Target: target, Profile: validation.Profile{ID: id, Target: target}}
}

func (a Acceptance) requiredError(required bool) error {
	if required {
		switch a {
		case AcceptanceRejected:
			return ErrInvalidDocument
		case AcceptanceIncomplete:
			return ErrIncompleteAssessment
		}
	}
	return nil
}

func (r *XMLReadResult) combine(report validation.Report, opErr error, values *sourceValueRecorder) {
	if !report.Requested || r.Acceptance == AcceptanceIncomplete {
		return
	}
	if opErr != nil || !report.InputComplete || !report.AssessmentComplete || report.Terminal != nil ||
		report.Counts.Unknown+report.Counts.Unsupported+report.Counts.Blocked != 0 || report.BlockingProblems > report.ModelFailures ||
		report.Target == validation.TargetSource && report.Syntax != validation.SyntaxWellFormed {
		r.Acceptance = AcceptanceIncomplete
		return
	}
	if report.Satisfied() {
		return
	}
	if failures, only := reportOnlyModelFailures(report); only && values != nil && values.out.Complete && values.accounts(failures) {
		return
	}
	if report.Conformance == validation.ConformanceViolated || report.Counts.Fail != 0 || report.ModelFailures != 0 {
		r.Acceptance = AcceptanceRejected
	} else {
		r.Acceptance = AcceptanceIncomplete
	}
}

// convertXMLSource drains the same scanner after recoverable mapping errors.
// Only a complete document including its tail can become the candidate.
func convertXMLSource(s *observingXMLSource, tokens *assessedModelTokenReader) (Document, validation.ConversionState, error) {
	decoder := xml.NewTokenDecoder(tokens)
	doc, err := decodeProjectedDocument(decoder)
	if err == nil {
		if err = readDocumentTail(decoder); err == nil {
			return doc, validation.ConversionConverted, nil
		}
	}
	state := validation.ConversionFailed
	switch {
	case s.failure != nil || sourceFatalError(err) || errors.Is(err, ErrEmptyDocument):
		state = validation.ConversionIncomplete
	case errors.Is(err, strconv.ErrRange):
		state = validation.ConversionUnrepresentable
	}
	var drainErr error
	if state != validation.ConversionIncomplete {
		for drainErr == nil {
			_, drainErr = s.Token()
		}
		if drainErr == io.EOF {
			drainErr = nil
		}
	}
	return nil, state, errors.Join(&ConversionError{State: state, Cause: err}, drainErr)
}
