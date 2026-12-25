package musicxml

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/go-muse/musicxml/validation"
)

// MXLReadOptions selects package conversion and independent graph checks.
// Zero options decode the first rootfile with bounded full DTD processing
// and retain the other resources as bytes, without capture or assessment.
type MXLReadOptions struct {
	// MXL supplies archive and expansion caps. Use only XML.Decode.DTD for
	// caller DTDs. Nonzero depth caps must agree.
	MXL MXLOptions
	// XML applies to the container, primary and all selected XML resources.
	XML XMLProcessingOptions
	// SourceValues captures the primary and each selected XML resource.
	SourceValues bool
	// XMLResources names additional distinct non-primary documents by exact
	// archive path. Selection does not change either graph's traversal.
	XMLResources []string
	// Source selects InspectMXL and Model selects AssessMXLPackage. A nil
	// pointer skips that graph. Each graph has its own finite budgets.
	Source, Model *MXLGraphOptions
	// Identity, Resolver and Dependencies apply only to requested graphs.
	Identity     ResourceIdentity
	Resolver     validation.ResourceResolver
	Dependencies []ResourceDependency
	// RequireValid adds an error for a rejected or incomplete assessment.
	// It requires a check and never hides an otherwise safe package.
	RequireValid bool
}

// MXLReadResult separates package conversion from assessment. Conversion and
// Projection describe the primary. Resources gives the progress of additional
// selections in caller order. A nil bundle means the check was not requested.
type MXLReadResult struct {
	Package       *MXLPackage
	Conversion    validation.ConversionResult
	SourceValues  *SourceValues
	Projection    *ProjectionError
	Resources     []MXLXMLResource
	Source, Model *validation.AssessmentBundle
	Acceptance    Acceptance
}

// MXLXMLResource describes one explicitly selected XML entry. Its document
// owns its source bindings. The package retains the original bytes separately.
type MXLXMLResource struct {
	Entry        string
	Document     Document
	Conversion   validation.ConversionResult
	SourceValues *SourceValues
	Projection   *ProjectionError
}

// ReadMXL reads one package without closing r. RootFiles[0] selects the
// primary. Each conversion captures its own values in the same parse.
// Optional graph checks use the original archive and current package,
// respectively, and can independently inspect raw resources.
//
// Inspect Package even on error. Optional failures and projection loss
// preserve it. A mandatory failure or cancellation withholds all documents
// and owners but keeps available evidence. Errors from different stages and
// entries can be joined. No external resource is opened implicitly.
func ReadMXL(ctx context.Context, r io.Reader, opts MXLReadOptions) (result MXLReadResult, err error) {
	result.Conversion.State = validation.ConversionIncomplete
	if opts.Source != nil {
		result.Source = new(validation.AssessmentBundle)
	}
	if opts.Model != nil {
		result.Model = new(validation.AssessmentBundle)
	}
	if result.Source != nil || result.Model != nil {
		result.Acceptance = AcceptanceIncomplete
	}
	if err := assessmentContext(ctx, "canceled-before-source"); err != nil {
		return result, err
	}
	if nilValue(r) {
		return result, ErrNilReader
	}
	settings, err := opts.prepare(ctx)
	if err != nil {
		return result, err
	}
	// Apply the requested verdict to every operational return, including
	// failures before the archive is complete enough to start a graph.
	if opts.RequireValid {
		defer func() {
			err = errors.Join(err, result.Acceptance.requiredError(true))
		}()
	}
	// Use the bounded archive reader even without a graph. Compressed input
	// is charged once. Expansion is bounded separately by the MXL caps.
	input, err := newMXLAssessmentArchive(ctx, opts.MXL, settings.Account)
	if err != nil {
		return result, err
	}
	defer input.Close()
	reader := &mxlReadErrorRecorder{reader: r}
	data, readErr := input.readBounded(reader, input.limits.archiveSize, validation.BudgetInputBytes, false)
	if readErr != nil {
		return result, decodeMXLOpenError(ctx, input, readErr, reader.err)
	}
	var sourceErr, modelErr error
	if result.Source != nil {
		*result.Source, sourceErr = InspectMXL(ctx, bytes.NewReader(data), opts.graph(opts.Source))
	}
	limits := input.limits
	settings.ByteOwner = sourceBytesAccounted
	limits.containerXML = &settings
	primary, pkg, convErr := result.convert(ctx, data, limits, opts)
	if convErr == nil && result.Model != nil && ctx.Err() == nil {
		*result.Model, modelErr = AssessMXLPackage(ctx, pkg, opts.graph(opts.Model))
	}
	err = errors.Join(convErr, sourceErr, modelErr)
	if convErr != nil || ctx.Err() != nil {
		result.unbind()
		return result, errors.Join(err, ctx.Err())
	}
	result.Package = pkg
	if result.Acceptance != AcceptanceUnchecked {
		result.Acceptance = AcceptanceAccepted
		result.combine(result.Source, sourceErr, primary)
		result.combine(result.Model, modelErr, nil)
	}
	if result.Projection != nil {
		err = errors.Join(err, result.Projection)
	}
	for _, resource := range result.Resources {
		if resource.Projection != nil {
			err = errors.Join(err, fmt.Errorf("musicxml: entry %q: %w", resource.Entry, resource.Projection))
		}
	}
	return result, err
}

func (o *MXLReadOptions) prepare(ctx context.Context) (sourceXMLConfig, error) {
	invalid := func(field, reason string) (sourceXMLConfig, error) {
		return sourceXMLConfig{}, &validation.ConfigurationError{Field: field, Reason: reason}
	}
	if o.RequireValid && o.Source == nil && o.Model == nil {
		return invalid("RequireValid", "request a source or model graph")
	}
	if o.MXL.DTD != nil {
		return invalid("MXL.DTD", "use XML.Decode.DTD")
	}
	if o.MXL.MaxXMLDepth != 0 && o.XML.Decode.MaxXMLDepth != 0 && o.MXL.MaxXMLDepth != o.XML.Decode.MaxXMLDepth {
		return invalid("MaxXMLDepth", "conflicting XML and MXL limits")
	}
	if o.MXL.MaxXMLDepth == 0 {
		o.MXL.MaxXMLDepth = o.XML.Decode.MaxXMLDepth
	}
	o.XML.Decode.MaxXMLDepth = o.MXL.MaxXMLDepth
	if _, err := o.MXL.limits(); err != nil {
		return sourceXMLConfig{}, err
	}
	settings, err := o.XML.settings(ctx)
	if err != nil {
		return sourceXMLConfig{}, err
	}
	if len(o.XMLResources) != 0 {
		// Bound the selection index and result slots before allocation.
		if err := settings.Account.Charge(validation.BudgetBufferedBytes, int64(len(o.XMLResources))*256); err != nil {
			return sourceXMLConfig{}, err
		}
		seen := make(map[string]bool, len(o.XMLResources))
		for _, entry := range o.XMLResources {
			if !validMXLContentPath(entry) {
				return sourceXMLConfig{}, fmt.Errorf("%w: %q", ErrMXLInvalidPath, entry)
			}
			if seen[entry] {
				return sourceXMLConfig{}, fmt.Errorf("%w: %q", ErrMXLDuplicateEntry, entry)
			}
			seen[entry] = true
		}
	}
	if o.Source != nil {
		if err := o.checkGraph(ctx, o.Source, true); err != nil {
			return sourceXMLConfig{}, err
		}
	}
	if o.Model != nil {
		if err := o.checkGraph(ctx, o.Model, false); err != nil {
			return sourceXMLConfig{}, err
		}
	}
	return settings, nil
}

func (o MXLReadOptions) graph(graph *MXLGraphOptions) MXLAssessmentOptions {
	a := MXLAssessmentOptions{MXL: o.MXL, Graph: *graph, Identity: o.Identity, Resolver: o.Resolver, Dependencies: o.Dependencies}
	a.Graph.DTD = o.XML.Decode.DTD
	return a
}

// Check configuration without starting a graph or importing dictionaries.
func (o MXLReadOptions) checkGraph(ctx context.Context, graph *MXLGraphOptions, source bool) error {
	if graph.DTD != nil {
		return &validation.ConfigurationError{Field: "Graph.DTD", Reason: "use XML.Decode.DTD"}
	}
	plain, semantic, dictionary := profileMXLModel, profileMXLModelSemantics, profileMXLModelDictionaries
	if source {
		plain, semantic, dictionary = profileMXLSource, profileMXLSourceSemantics, profileMXLSourceDictionaries
	}
	linked := o.graph(graph).internal().linked()
	normalized, dictionaries, load := linked.Graph.scenario(semantic)
	linked.Graph = normalized
	full := source && normalized.Profile == profileMXLSourceLine
	expected := plain
	if load {
		var err error
		expected, full, err = selectDictionaryPackageProfile(normalized.Profile, dictionary)
		if err != nil {
			return err
		}
		if err := validateDictionaryOptions(dictionaries); err != nil {
			return err
		}
	} else if full {
		expected = profileMXLSourceLine
	}
	if full && o.XML.GrammarOnly {
		return &validation.ConfigurationError{Field: "GrammarOnly", Reason: "selected graph profile requires full DTD processing"}
	}
	_, err := validateLinkedAssessmentOptions(ctx, linked, expected)
	return err
}

func (r *MXLReadResult) combine(bundle *validation.AssessmentBundle, err error, primary *sourceValueRecorder) {
	if bundle == nil || r.Acceptance == AcceptanceIncomplete {
		return
	}
	if err != nil {
		r.Acceptance = AcceptanceIncomplete
		return
	}
	if bundle.Satisfied() {
		return
	}
	failures := bundle.Failures()
	if failures.Incomplete || !failures.Violated {
		r.Acceptance = AcceptanceIncomplete
		return
	}
	if primary != nil && primary.out.Complete && primary.accounts(failures.Failed) &&
		primaryFailures(*bundle, failures, primary.out.Entry) {
		return
	}
	r.Acceptance = AcceptanceRejected
}

// Only the source line checks representability and its sole score is the
// primary. Verify the failing intrinsic report, not an aggregate count
// across entries. Truncated diagnostics do not change that profile's scope.
func primaryFailures(b validation.AssessmentBundle, f validation.BundleFailures, entry string) bool {
	pkg := b.PackageReport()
	if pkg.Profile.ID != profileMXLSourceLine || !pkg.Satisfied() {
		return false
	}
	var found bool
	for _, report := range b.Resources() {
		if report.Satisfied() {
			continue
		}
		n, only := reportOnlyModelFailures(report)
		if found || !only || n != f.Failed || report.Profile.ID != profileSourceLine || report.Target != validation.TargetSource {
			return false
		}
		found = true
	}
	for _, finding := range f.Findings {
		if finding.Location.Entry != entry || finding.Location.Target != validation.TargetSource {
			return false
		}
	}
	return found
}
