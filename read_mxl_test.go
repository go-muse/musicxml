package musicxml

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/go-muse/musicxml/validation"
	"github.com/stretchr/testify/require"
)

func TestReadMXLConsumers(t *testing.T) {
	const dtd = `<!DOCTYPE score-partwise [<!ATTLIST note attack CDATA "0.25"><!ENTITY n "2">]>`
	const foreign = `<f:note xmlns:f="urn:foreign"><duration>9</duration></f:note>`
	for _, tc := range []struct {
		name, input string
		grammar     bool
	}{
		{"full", dtd + processingScore(processingNote+foreign+strings.Replace(processingExplicit, ">1<", ">&n;<", 1)), false},
		{"grammar", processingDefault + processingScore(processingNote+processingExplicit), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := rawMXL(t, tc.input)
			settings := XMLProcessingOptions{GrammarOnly: tc.grammar}
			standalone, err := ReadXML(t.Context(), strings.NewReader(tc.input), XMLReadOptions{XML: settings, SourceValues: true})
			require.NoError(t, err)
			var expected *MXLPackage
			for mask := 0; mask < 8; mask++ {
				t.Run(fmt.Sprintf("mask%d", mask), func(t *testing.T) {
					o := MXLReadOptions{SourceValues: mask&1 != 0, XML: settings}
					if mask&2 != 0 {
						o.Source = &MXLGraphOptions{Profile: ProfileMXLSource}
						if !tc.grammar {
							o.Source.Profile = ProfileMXLSourceLine
						}
					}
					if mask&4 != 0 {
						o.Model = &MXLGraphOptions{Profile: ProfileMXLModel}
					}
					in := &assessmentCountingReader{source: bytes.NewReader(data)}
					r, err := ReadMXL(t.Context(), in, o)
					require.NoError(t, err)
					require.Equal(t, len(data), in.bytes)
					require.False(t, in.closed)
					require.Equal(t, validation.ConversionConverted, r.Conversion.State)
					require.Equal(t, o.Source != nil, r.Source != nil)
					require.Equal(t, o.Model != nil, r.Model != nil)
					if expected == nil {
						expected = r.Package
					}
					require.Equal(t, expected, r.Package)
					require.Equal(t, standalone.Document, r.Package.Document)
					if mask < 2 {
						require.Equal(t, AcceptanceUnchecked, r.Acceptance)
					}
					if !o.SourceValues {
						require.Nil(t, r.SourceValues)
						return
					}
					require.True(t, r.SourceValues.Complete)
					require.Equal(t, r.Package.RootFiles, r.SourceValues.RootFiles)
					require.Len(t, r.SourceValues.Values, len(standalone.SourceValues.Values))
					for i, got := range r.SourceValues.Values {
						require.Equal(t, "score.musicxml", got.Location.Entry)
						want := standalone.SourceValues.Values[i]
						got.Location.Entry, got.Location.DocumentID = "", want.Location.DocumentID
						require.Equal(t, want, got)
					}
					for i := 0; i < 2; i++ {
						note := readNote(t, r.Package.Document, i)
						require.Same(t, note, r.SourceValues.Lookup(note, "Duration").Value.Owner)
					}
				})
			}
		})
	}
}

func resourceScores(first, second, part string) []byte {
	return structuralRolesArchive(`<container><rootfiles><rootfile full-path="a/main.xml"/><rootfile full-path="b/main.xml"/><rootfile full-path="file.pdf" media-type="application/pdf"/></rootfiles></container>`,
		assessmentZIPFixture{name: "a/main.xml", body: first},
		assessmentZIPFixture{name: "b/main.xml", body: second},
		assessmentZIPFixture{name: "a/part.xml", body: part},
		assessmentZIPFixture{name: "b/part.xml", body: processingScore(processingNote)},
		assessmentZIPFixture{name: "file.pdf", body: "%PDF-1.4\n%%EOF\n"})
}

func TestReadMXLResources(t *testing.T) {
	score := structuralRolesScore(`<part-link xlink:href="part.xml"/>`)
	later := strings.Replace(score, ">1</duration>", ">2</duration>", 1)
	data := resourceScores(score, later, processingScore(processingNote))
	o := MXLReadOptions{XMLResources: []string{"a/part.xml", "b/main.xml"}, SourceValues: true, Source: &MXLGraphOptions{}, Model: &MXLGraphOptions{}}
	r, err := ReadMXL(t.Context(), bytes.NewReader(data), o)
	require.NoError(t, err)
	control, err := DecodeMXLPackage(bytes.NewReader(data))
	require.NoError(t, err)
	require.Equal(t, control, r.Package)
	require.Len(t, r.Resources, 2)
	require.Equal(t, "a/part.xml", r.Resources[0].Entry)
	require.Equal(t, "b/main.xml", r.Resources[1].Entry)
	require.Equal(t, "a/main.xml", r.Package.RootFiles[0].FullPath)
	require.Equal(t, "file.pdf", r.Package.RootFiles[2].FullPath)
	for i, doc := range []Document{r.Package.Document, r.Resources[1].Document} {
		values := []*SourceValues{r.SourceValues, r.Resources[1].SourceValues}[i]
		note := readNote(t, doc, 0)
		v := values.Lookup(note, "Duration").Value
		require.Same(t, note, v.Owner)
		require.Equal(t, r.Package.RootFiles[i].FullPath, v.Location.Entry)
		require.Equal(t, fmt.Sprint(i+1), v.Lexical)
		require.Len(t, values.Links, 1)
		link := values.Links[0]
		require.Equal(t, SourceLinkArchiveEntry, link.State)
		require.Equal(t, []string{"a/part.xml", "b/part.xml"}[i], link.Target)
		require.Same(t, &doc.(*ScorePartwise).PartList.Content[0].ScorePart.PartLink[0], link.Owner)
	}
	require.Equal(t, SourcePresenceUnknown, r.SourceValues.Lookup(readNote(t, r.Resources[1].Document, 0), "Duration").Presence)
	for _, b := range []*validation.AssessmentBundle{r.Source, r.Model} {
		require.Equal(t, validation.TargetPackage, b.PackageReport().Target)
		require.GreaterOrEqual(t, b.ResourceCount(), 2)
		require.True(t, b.EnumerationComplete())
		targets := map[validation.Target]int{}
		for _, report := range b.Resources() {
			targets[report.Target]++
		}
		require.GreaterOrEqual(t, targets[validation.TargetSource], 1)
		if b == r.Model {
			require.Equal(t, 1, targets[validation.TargetModel])
		} else {
			require.Zero(t, targets[validation.TargetModel])
		}
	}
}

func TestReadMXLProjection(t *testing.T) {
	precise := processingScore(strings.Replace(processingNote, ">1<", ">"+preciseDuration+"<", 1))
	data := rawMXL(t, precise)
	for _, profile := range []MXLProfile{ProfileMXLSourceLine, ""} {
		r, err := ReadMXL(t.Context(), bytes.NewReader(data), MXLReadOptions{SourceValues: true, Source: &MXLGraphOptions{Profile: profile}, Model: &MXLGraphOptions{}, RequireValid: true})
		require.ErrorIs(t, err, ErrInexactProjection)
		require.Equal(t, AcceptanceAccepted, r.Acceptance, "%v %+v", err, r.Source.Failures())
		require.Equal(t, profile == "", r.Source.Satisfied())
		require.True(t, r.Model.Satisfied())
		require.Equal(t, 1, r.Projection.Rounded)
		n := readNote(t, r.Package.Document, 0)
		v := r.SourceValues.Lookup(n, "Duration").Value
		require.Same(t, n, v.Owner)
		require.Equal(t, preciseDuration, v.Value.Value.Decimal.String())
	}
	// Exact evidence for a linked score cannot excuse its source violation.
	data = structuralRolesArchive(`<container><rootfiles><rootfile full-path="main.xml"/></rootfiles></container>`,
		assessmentZIPFixture{name: "main.xml", body: `<opus xmlns:xlink="http://www.w3.org/1999/xlink" version="4.0"><title>T</title><score xlink:href="b/main.xml"/></opus>`},
		assessmentZIPFixture{name: "b/main.xml", body: strings.Replace(precise, "<note>", `<note bogus="yes">`, 1)})
	r, err := ReadMXL(t.Context(), bytes.NewReader(data), MXLReadOptions{SourceValues: true, Source: &MXLGraphOptions{}, XMLResources: []string{"b/main.xml"}, RequireValid: true})
	require.ErrorIs(t, err, ErrInvalidDocument, "%+v", r.Source.Failures())
	require.ErrorIs(t, err, ErrInexactProjection)
	require.Equal(t, AcceptanceRejected, r.Acceptance, "%+v", r.Source.Failures())
	require.Nil(t, r.Projection)
	require.Equal(t, 1, r.Resources[0].Projection.Rounded)
	require.True(t, r.Source.Failures().Violated)
	require.Equal(t, "b/main.xml", r.Source.Failures().Findings[0].Location.Entry)
}

func TestReadMXLMandatoryProgress(t *testing.T) {
	base := processingScore(processingNote)
	const container = `<container><rootfiles><rootfile full-path="main.xml"/></rootfiles></container>`
	data := structuralRolesArchive(container, assessmentZIPFixture{name: "main.xml", body: base}, assessmentZIPFixture{name: "other.xml", body: base})
	// Container 3/1 plus two documents with 11 nodes and 4 attributes each.
	for _, capture := range []bool{false, true} {
		opts := MXLReadOptions{SourceValues: capture, XMLResources: []string{"other.xml"}, XML: XMLProcessingOptions{Budgets: validation.Budgets{MaxNodes: 25, MaxAttributes: 9}}}
		r, err := ReadMXL(t.Context(), bytes.NewReader(data), opts)
		require.NoError(t, err)
		require.NotNil(t, r.Package)
		for _, kind := range []validation.BudgetKind{validation.BudgetNodes, validation.BudgetAttributes} {
			below := opts
			if kind == validation.BudgetNodes {
				below.XML.Budgets.MaxNodes--
			} else {
				below.XML.Budgets.MaxAttributes--
			}
			r, err := ReadMXL(t.Context(), bytes.NewReader(data), below)
			var limit *validation.ResourceError
			require.ErrorAs(t, err, &limit)
			require.Equal(t, kind, limit.Kind)
			require.Nil(t, r.Package)
			require.Equal(t, validation.ConversionConverted, r.Conversion.State)
			require.Len(t, r.Resources, 1)
			require.Nil(t, r.Resources[0].Document)
			require.Equal(t, validation.ConversionIncomplete, r.Resources[0].Conversion.State)
			if capture {
				require.True(t, r.SourceValues.Complete)
				require.Nil(t, r.SourceValues.document)
				require.Nil(t, r.SourceValues.Values[0].Owner)
				require.False(t, r.Resources[0].SourceValues.Complete)
			}
		}
	}
	broken := strings.Split(base, "</measure>")[0] + "<"
	data = resourceScores(base, broken, base)
	r, err := ReadMXL(t.Context(), bytes.NewReader(data), MXLReadOptions{XMLResources: []string{"a/part.xml", "b/main.xml"}, SourceValues: true, Model: &MXLGraphOptions{}})
	var syntax *xml.SyntaxError
	require.ErrorAs(t, err, &syntax)
	require.Nil(t, r.Package)
	require.NotNil(t, r.Model)
	require.Zero(t, *r.Model)
	require.Equal(t, AcceptanceIncomplete, r.Acceptance)
	require.Len(t, r.Resources, 2)
	for i, extra := range r.Resources {
		require.Nil(t, extra.Document)
		require.Equal(t, i == 0, extra.SourceValues.Complete)
		require.Nil(t, extra.SourceValues.document)
		require.Nil(t, extra.SourceValues.owners)
		for _, v := range extra.SourceValues.Values {
			require.Nil(t, v.Owner)
		}
	}
}

func TestReadMXLChecksAndLegacyPolicy(t *testing.T) {
	input := processingScore(strings.Replace(processingNote, "<note>", `<note bogus="yes">`, 1))
	data := rawMXL(t, input)
	for _, lenient := range []bool{false, true} {
		legacy, err := DecodeMXLAssessed(t.Context(), bytes.NewReader(data), DecodeMXLAssessmentOptions{Lenient: lenient})
		require.Equal(t, lenient, legacy.Package != nil)
		require.Equal(t, lenient, err == nil)
		require.False(t, legacy.Accepted)
	}
	for _, limited := range []string{"source", "model", "neither"} {
		o := MXLReadOptions{SourceValues: true, RequireValid: true, Source: &MXLGraphOptions{Profile: ProfileMXLSourceLine}, Model: &MXLGraphOptions{}}
		switch limited {
		case "source":
			o.Source.Budgets.MaxRuleSteps = 1
		case "model":
			o.Model.Budgets.MaxRuleSteps = 1
		}
		r, err := ReadMXL(t.Context(), bytes.NewReader(data), o)
		if limited == "neither" {
			require.ErrorIs(t, err, ErrInvalidDocument)
			require.Equal(t, AcceptanceRejected, r.Acceptance)
		} else {
			require.ErrorIs(t, err, validation.ErrResourceLimit)
			require.ErrorIs(t, err, ErrIncompleteAssessment)
			require.Equal(t, AcceptanceIncomplete, r.Acceptance)
		}
		if limited != "model" {
			require.True(t, r.Model.Satisfied())
		}
		if limited != "source" {
			require.True(t, r.Source.Failures().Violated)
		}
		require.True(t, r.SourceValues.Complete)
		n := readNote(t, r.Package.Document, 0)
		require.Same(t, n, r.SourceValues.Lookup(n, "Duration").Value.Owner)
	}
}

func TestReadMXLPreflight(t *testing.T) {
	for _, o := range []MXLReadOptions{
		{RequireValid: true},
		{MXL: MXLOptions{DTD: &DTDOptions{}}},
		{MXL: MXLOptions{MaxXMLDepth: 12}, XML: XMLProcessingOptions{Decode: DecodeOptions{MaxXMLDepth: 13}}},
		{Model: &MXLGraphOptions{DTD: &DTDOptions{}}},
		{Source: &MXLGraphOptions{Profile: ProfileMXLModel}},
		{Model: &MXLGraphOptions{Profile: ProfileMXLSourceLine}},
		{XML: XMLProcessingOptions{GrammarOnly: true}, Source: &MXLGraphOptions{}},
		{XML: XMLProcessingOptions{GrammarOnly: true}, Model: &MXLGraphOptions{}},
	} {
		in := &assessmentCountingReader{}
		_, err := ReadMXL(t.Context(), in, o)
		require.ErrorIs(t, err, validation.ErrInvalidConfiguration)
		require.Zero(t, in.reads)
	}
}

func TestReadMXLArchiveFailures(t *testing.T) {
	score := processingScore(processingNote)
	data := resourceScores(score, score, score)
	for _, tc := range []struct {
		name  string
		input []byte
		opts  MXLReadOptions
		want  error
	}{
		{"broken", []byte("broken"), MXLReadOptions{}, ErrInvalidMXL},
		{"missing-root", sourceValuesArchive(t, `<container><rootfiles><rootfile full-path="absent"/></rootfiles></container>`, nil), MXLReadOptions{}, ErrMXLRootFileNotFound},
		{"unsafe-archive", sourceValuesArchive(t, "", map[string]string{"../bad": score}), MXLReadOptions{}, ErrMXLInvalidPath},
		{"primary", data, MXLReadOptions{XMLResources: []string{"a/main.xml"}}, ErrMXLDuplicateEntry},
		{"missing", data, MXLReadOptions{XMLResources: []string{"a/MaIn.xml"}}, ErrMXLLinkedDocumentNotFound},
		{"duplicate", data, MXLReadOptions{XMLResources: []string{"a/part.xml", "a/part.xml"}}, ErrMXLDuplicateEntry},
		{"unsafe", data, MXLReadOptions{XMLResources: []string{"../secret"}}, ErrMXLInvalidPath},
		{"metadata", data, MXLReadOptions{XMLResources: []string{mxlContainerPath}}, ErrMXLInvalidPath},
		{"archive", data, MXLReadOptions{MXL: MXLOptions{MaxArchiveBytes: int64(len(data) - 1)}}, ErrMXLTooLarge},
		{"input", data, MXLReadOptions{XML: XMLProcessingOptions{Budgets: validation.Budgets{MaxInputBytes: int64(len(data) - 1)}}}, validation.ErrResourceLimit},
		{"primary-size", data, MXLReadOptions{MXL: MXLOptions{MaxDocumentBytes: 5}}, ErrMXLTooLarge},
		{"metadata-size", data, MXLReadOptions{MXL: MXLOptions{MaxMetadataBytes: 5}}, ErrMXLTooLarge},
		{"entry-size", data, MXLReadOptions{MXL: MXLOptions{MaxResourceBytes: 5}}, ErrMXLTooLarge},
		{"total", data, MXLReadOptions{MXL: MXLOptions{MaxResourcesBytes: 5}}, ErrMXLTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ReadMXL(t.Context(), bytes.NewReader(tc.input), tc.opts)
			require.ErrorIs(t, err, tc.want)
			require.Nil(t, r.Package)
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, err := ReadMXL(ctx, &cancelingReader{data: data, chunk: 10, cancel: cancel}, MXLReadOptions{SourceValues: true})
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, r.Package)
}

func TestReadMXLSkipsChecks(t *testing.T) {
	// Serial cache probe, as in TestBundledDictionaryCacheDoesNotCacheFailure.
	bundledDictionaryCache.mu.Lock()
	saved := bundledDictionaryCache.set
	bundledDictionaryCache.set = nil
	bundledDictionaryCache.mu.Unlock()
	t.Cleanup(func() {
		bundledDictionaryCache.mu.Lock()
		bundledDictionaryCache.set = saved
		bundledDictionaryCache.mu.Unlock()
	})
	resolver := &countingResolver{}
	data := rawMXL(t, `<opus xmlns:xlink="http://www.w3.org/1999/xlink"><score xlink:href="https://example.com/a"/></opus>`)
	for _, capture := range []bool{false, true} {
		r, err := ReadMXL(t.Context(), bytes.NewReader(data), MXLReadOptions{SourceValues: capture, Resolver: resolver, Dependencies: []ResourceDependency{ResourceDocuments}})
		require.NoError(t, err)
		require.NotNil(t, r.Package)
		require.Nil(t, r.Source)
		require.Nil(t, r.Model)
		require.Equal(t, AcceptanceUnchecked, r.Acceptance)
	}
	require.Zero(t, resolver.calls)
	bundledDictionaryCache.mu.Lock()
	loaded := bundledDictionaryCache.set != nil
	bundledDictionaryCache.mu.Unlock()
	require.False(t, loaded)
}

func TestReadMXLGraphOnlyFailure(t *testing.T) {
	// A graph-only visit to malformed XML cannot turn a raw child into a
	// mandatory conversion or erase the successfully read primary.
	data := structuralRolesArchive(`<container><rootfiles><rootfile full-path="main.xml"/><rootfile full-path="broken.xml"/></rootfiles></container>`,
		assessmentZIPFixture{name: "main.xml", body: processingScore(processingNote)},
		assessmentZIPFixture{name: "broken.xml", body: "<score-partwise>"})
	r, err := ReadMXL(t.Context(), bytes.NewReader(data), MXLReadOptions{SourceValues: true, Source: &MXLGraphOptions{Profile: ProfileMXLSourceLine}, Model: &MXLGraphOptions{}, RequireValid: true})
	require.ErrorIs(t, err, ErrIncompleteAssessment)
	require.True(t, r.Source.Satisfied())
	require.False(t, r.Model.Satisfied())
	require.GreaterOrEqual(t, r.Model.ResourceCount(), 1)
	require.Equal(t, AcceptanceIncomplete, r.Acceptance)
	require.Empty(t, r.Resources)
	require.Equal(t, "<score-partwise>", string(r.Package.Resources[0].Data))
	n := readNote(t, r.Package.Document, 0)
	require.Same(t, n, r.SourceValues.Lookup(n, "Duration").Value.Owner)
}

func TestReadMXLContainerErrors(t *testing.T) {
	data := rawMXL(t, processingScore(processingNote))
	r, err := ReadMXL(t.Context(), bytes.NewReader(data), MXLReadOptions{
		XML: XMLProcessingOptions{Budgets: validation.Budgets{MaxNodes: 1}},
	})
	require.Nil(t, r.Package)
	var limit *validation.ResourceError
	require.ErrorAs(t, err, &limit)
	require.Equal(t, validation.BudgetNodes, limit.Kind)
	require.ErrorIs(t, err, validation.ErrResourceLimit)
	require.NotErrorIs(t, err, ErrMXLInvalidContainer)
	require.NotErrorIs(t, err, ErrInvalidMXL)

	malformed := structuralRolesArchive("<container><")
	_, err = ReadMXL(t.Context(), bytes.NewReader(malformed), MXLReadOptions{})
	require.ErrorIs(t, err, ErrMXLInvalidContainer)
	require.NotErrorIs(t, err, validation.ErrResourceLimit)
}

func TestReadMXLRequiredReadErrors(t *testing.T) {
	data := rawMXL(t, processingScore(processingNote))
	for _, required := range []bool{false, true} {
		for _, tc := range []struct {
			reader io.Reader
			limit  int64
			cause  error
		}{
			{bytes.NewReader(data), 1, ErrMXLTooLarge},
			{iotest.ErrReader(io.ErrUnexpectedEOF), 0, io.ErrUnexpectedEOF},
		} {
			r, err := ReadMXL(t.Context(), tc.reader, MXLReadOptions{
				MXL:   MXLOptions{MaxArchiveBytes: tc.limit},
				Model: &MXLGraphOptions{Profile: ProfileMXLModel}, RequireValid: required,
			})
			require.ErrorIs(t, err, tc.cause)
			require.Equal(t, required, errors.Is(err, ErrIncompleteAssessment))
			require.Equal(t, AcceptanceIncomplete, r.Acceptance)
			require.Nil(t, r.Package)
			require.Nil(t, r.Source)
			require.NotNil(t, r.Model)
			require.Zero(t, *r.Model)
		}
	}
}
