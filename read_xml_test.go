package musicxml

import (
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

const preciseDuration = "1.00000000000000000001"

func readNote(t *testing.T, doc Document, index int) *Note {
	t.Helper()
	score, ok := AsScorePartwise(doc)
	require.True(t, ok)
	return score.Part[0].Measure[0].Content[index+1].Note
}

func TestReadXMLIndependentConsumers(t *testing.T) {
	const dtd = `<!DOCTYPE score-partwise [<!ATTLIST note attack CDATA "0.25"><!ENTITY n "2">]>`
	second := strings.Replace(processingExplicit, ">1<", ">&n;<", 1)
	for _, tc := range []struct {
		name, input string
		grammar     bool
	}{
		{"full", dtd + processingScore(processingNote+second), false},
		{"grammar", processingDefault + processingScore(processingNote+processingExplicit), true},
		{"namespace", processingScore(processingNote + `<f:note xmlns:f="urn:foreign"><duration>9</duration></f:note>` + processingExplicit), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var expected Document
			for mask := 0; mask < 8; mask++ {
				t.Run(fmt.Sprintf("mask%d", mask), func(t *testing.T) {
					o := XMLReadOptions{XML: XMLProcessingOptions{GrammarOnly: tc.grammar}, SourceValues: mask&1 != 0}
					if mask&2 != 0 {
						o.Source = &SourceOptions{Profile: ProfileSourceXSDPreview}
					}
					if mask&4 != 0 {
						o.Model = &ModelOptions{Profile: ProfileModelXSD}
					}
					in := &assessmentCountingReader{source: iotest.OneByteReader(strings.NewReader(tc.input))}
					r, err := ReadXML(t.Context(), in, o)
					require.NoError(t, err)
					require.Equal(t, len(tc.input), in.bytes)
					require.False(t, in.closed)
					require.Equal(t, validation.ConversionConverted, r.Conversion.State)
					require.Equal(t, o.Source != nil, r.Source.Requested)
					require.Equal(t, o.Model != nil, r.Model.Requested)
					if o.Source != nil {
						require.Equal(t, ProfileSourceXSDPreview.ID(), r.Source.Profile.ID)
					}
					if o.Model != nil {
						require.True(t, r.Model.Satisfied())
					}
					if mask < 2 {
						require.Equal(t, AcceptanceUnchecked, r.Acceptance)
					}
					if expected == nil {
						expected = r.Document
					}
					require.Equal(t, expected, r.Document)
					first, last := readNote(t, r.Document, 0), readNote(t, r.Document, 1)
					if tc.name == "full" {
						require.Equal(t, Divisions(0.25), *first.Attack)
						require.Equal(t, PositiveDivisions(2), *last.Duration)
					} else {
						require.Nil(t, first.Attack)
					}
					if !o.SourceValues {
						require.Nil(t, r.SourceValues)
						return
					}
					values := r.SourceValues
					require.True(t, values.Complete)
					for _, n := range []*Note{first, last} {
						field := values.Lookup(n, "Duration")
						require.Same(t, n, field.Value.Owner)
						missing := values.Lookup(n, "DefaultX")
						if tc.grammar {
							require.Equal(t, SourceFieldDTDUnread, missing.Reason)
						} else {
							require.Equal(t, SourcePresenceAbsent, missing.Presence)
						}
					}
					require.Contains(t, values.Lookup(last, "Duration").Value.Location.Path, "note[2]")
					require.Equal(t, SourcePresenceWritten, values.Lookup(last, "Attack").Presence)
					if tc.name == "full" {
						attack := values.Lookup(first, "Attack")
						require.Equal(t, SourcePresenceDTDDefault, attack.Presence)
						require.Nil(t, attack.Value.Location.Position)
					}
				})
			}
		})
	}
}

func TestReadXMLAcceptanceAndProjection(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		bad, capture, requireValid bool
		want                       Acceptance
	}{
		{"exact-evidence", false, true, true, AcceptanceAccepted},
		{"without-evidence", false, false, false, AcceptanceRejected},
		{"other-violation", true, true, true, AcceptanceRejected},
		{"report-only", true, true, false, AcceptanceRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := processingScore(strings.Replace(processingNote, ">1<", ">"+preciseDuration+"<", 1))
			if tc.bad {
				input = strings.Replace(input, "<note>", `<note bogus="yes">`, 1)
			}
			r, err := ReadXML(t.Context(), strings.NewReader(input), XMLReadOptions{Source: &SourceOptions{Profile: ProfileSourceLine, Context: validation.ContextFamilyAll}, Model: &ModelOptions{}, SourceValues: tc.capture, RequireValid: tc.requireValid})
			require.Equal(t, tc.want, r.Acceptance, "%v", err)
			require.False(t, r.Source.Satisfied())
			require.True(t, r.Source.AssessmentComplete)
			require.NotEmpty(t, r.Source.Context)
			require.True(t, r.Model.Satisfied())
			require.Equal(t, tc.requireValid && tc.bad, errors.Is(err, ErrInvalidDocument))
			note := readNote(t, r.Document, 0)
			require.Equal(t, PositiveDivisions(1), *note.Duration)
			if !tc.capture {
				require.NoError(t, err)
				return
			}
			var projection *ProjectionError
			require.ErrorAs(t, err, &projection)
			require.Same(t, r.Projection, projection)
			v := r.SourceValues.Lookup(note, "Duration").Value
			require.Same(t, note, v.Owner)
			require.Equal(t, ModelValueRounded, v.Model)
			require.Equal(t, preciseDuration, v.Lexical)
			require.Equal(t, preciseDuration, v.Value.Value.Decimal.String())
			require.Equal(t, int64(strings.Index(input, "<duration>")), v.Location.Position.ByteOffset)
		})
	}
}

func TestReadXMLObserverStopsAfterFirstNote(t *testing.T) {
	// The first note ends with node 11. The third note exhausts the source
	// session's node allowance, while conversion and capture still see the tail.
	input := processingScore(processingNote + processingNote + sourceValuesNote(preciseDuration))
	for _, tc := range []struct {
		name    string
		budgets validation.Budgets
		kind    validation.BudgetKind
	}{
		{"mid-stream", validation.Budgets{MaxNodes: 14}, validation.BudgetNodes},
		{"rule", validation.Budgets{MaxRuleSteps: 1}, validation.BudgetRuleSteps},
		{"startup", validation.Budgets{MaxBufferedBytes: 1}, validation.BudgetBufferedBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ReadXML(t.Context(), strings.NewReader(input), XMLReadOptions{Source: &SourceOptions{Profile: ProfileSourceLine, Budgets: tc.budgets}, SourceValues: true, Model: &ModelOptions{Profile: ProfileModelLocal}})
			var limit *validation.ResourceError
			require.ErrorAs(t, err, &limit)
			require.Equal(t, tc.kind, limit.Kind)
			require.Equal(t, AcceptanceIncomplete, r.Acceptance)
			require.True(t, r.Source.Requested)
			require.False(t, r.Source.AssessmentComplete)
			require.True(t, r.Model.Satisfied())
			require.True(t, r.SourceValues.Complete)
			require.ErrorIs(t, err, ErrInexactProjection)
			n := readNote(t, r.Document, 2)
			v := r.SourceValues.Lookup(n, "Duration").Value
			require.Same(t, n, v.Owner)
			require.Equal(t, preciseDuration, v.Lexical)
			require.Contains(t, v.Location.Path, "note[3]")
		})
	}
}

func TestReadXMLRejectedCandidate(t *testing.T) {
	input := processingScore(strings.Replace(processingNote, "<note>", `<note unknown="x">`, 1))
	for _, lenient := range []bool{false, true} {
		legacy, err := DecodeAssessed(t.Context(), strings.NewReader(input), DecodeAssessmentOptions{Lenient: lenient})
		require.Equal(t, lenient, legacy.Document != nil)
		require.Equal(t, lenient, err == nil)
		require.False(t, legacy.Accepted)
	}
	for _, limit := range []int64{0, 1} {
		r, err := ReadXML(t.Context(), strings.NewReader(input), XMLReadOptions{Source: &SourceOptions{}, Model: &ModelOptions{Budgets: validation.Budgets{MaxRuleSteps: limit}}, RequireValid: true, SourceValues: true})
		require.Equal(t, validation.ConformanceViolated, r.Source.Conformance)
		require.True(t, r.Model.Requested)
		if limit == 0 {
			require.ErrorIs(t, err, ErrInvalidDocument)
			require.Equal(t, AcceptanceRejected, r.Acceptance)
		} else {
			require.ErrorIs(t, err, validation.ErrResourceLimit)
			require.ErrorIs(t, err, ErrIncompleteAssessment)
			require.Equal(t, AcceptanceIncomplete, r.Acceptance)
		}
		note := readNote(t, r.Document, 0)
		require.Same(t, note, r.SourceValues.Lookup(note, "Duration").Value.Owner)
	}
}

func TestReadXMLFailureEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		complete    bool
		state       validation.ConversionState
	}{
		{"invalid-numeral", processingScore(processingNote + sourceValuesNote("abc")), true, validation.ConversionFailed},
		{"malformed", strings.Split(processingScore(processingNote), "</measure>")[0] + "<", false, validation.ConversionIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ReadXML(t.Context(), strings.NewReader(tc.input), XMLReadOptions{SourceValues: true, Source: &SourceOptions{Profile: ProfileSourceLine}, Model: &ModelOptions{}})
			require.Nil(t, r.Document)
			require.Nil(t, r.Projection)
			require.Equal(t, tc.state, r.Conversion.State)
			require.True(t, r.Model.Requested)
			require.False(t, r.Model.AssessmentComplete)
			require.Equal(t, AcceptanceIncomplete, r.Acceptance)
			require.Equal(t, tc.complete, r.SourceValues.Complete)
			first := sourceValueAt(t, r.SourceValues, "/score-partwise/part/measure/note/duration")
			require.Equal(t, "1", first.Lexical)
			require.Nil(t, first.Owner)
			if tc.complete {
				var conversion *ConversionError
				require.ErrorAs(t, err, &conversion)
				v := sourceValueAt(t, r.SourceValues, "/score-partwise/part/measure/note[2]/duration")
				require.Equal(t, "abc", v.Lexical)
				require.Equal(t, SourceValueNotDecimal, v.Value.Reason)
			} else {
				var syntax *xml.SyntaxError
				require.ErrorAs(t, err, &syntax)
			}
		})
	}
}

func TestReadXMLPreflightAndMandatoryLimits(t *testing.T) {
	for _, o := range []XMLReadOptions{
		{RequireValid: true}, {Source: &SourceOptions{DTD: &DTDOptions{}}},
		{XML: XMLProcessingOptions{GrammarOnly: true}, Source: &SourceOptions{}},
		{Model: &ModelOptions{Profile: "invalid"}},
	} {
		reader := &assessmentCountingReader{}
		_, err := ReadXML(t.Context(), reader, o)
		require.ErrorIs(t, err, validation.ErrInvalidConfiguration)
		require.Zero(t, reader.reads)
	}
	input := processingScore(processingNote + processingNote)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		in    io.Reader
		limit int64
		cause error
	}{
		{"canceled", ctx, &cancelingReader{data: []byte(input), chunk: 10, cancel: cancel}, 0, context.Canceled},
		{"input", t.Context(), strings.NewReader(input), int64(strings.LastIndex(input, "<note>")), validation.ErrResourceLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ReadXML(tc.ctx, tc.in, XMLReadOptions{XML: XMLProcessingOptions{Budgets: validation.Budgets{MaxInputBytes: tc.limit}}, SourceValues: true})
			require.ErrorIs(t, err, tc.cause)
			require.Nil(t, r.Document)
			require.False(t, r.SourceValues.Complete)
			require.Equal(t, AcceptanceUnchecked, r.Acceptance)
		})
	}
}

func TestReadXMLCaptureWithoutChecks(t *testing.T) {
	input := processingScore(sourceValuesNote(preciseDuration))
	r, err := ReadXML(t.Context(), strings.NewReader(input), XMLReadOptions{SourceValues: true})
	require.ErrorIs(t, err, ErrInexactProjection)
	require.Equal(t, AcceptanceUnchecked, r.Acceptance)
	require.Zero(t, r.Source)
	require.Zero(t, r.Model)
	note := readNote(t, r.Document, 0)
	field := r.SourceValues.Lookup(note, "Duration")
	require.Same(t, note, field.Value.Owner)
	require.Equal(t, preciseDuration, field.Value.Value.Value.Decimal.String())

	const opus = `<opus xmlns:xlink="http://www.w3.org/1999/xlink"><score xlink:href="a.xml#m2"/></opus>`
	r, err = ReadXML(t.Context(), strings.NewReader(opus), XMLReadOptions{SourceValues: true})
	require.NoError(t, err)
	require.Len(t, r.SourceValues.Links, 1)
	link := r.SourceValues.Links[0]
	require.Same(t, r.Document.(*OpusDocument).Content[0].Score, link.Owner)
	require.Equal(t, SourceLinkUnresolved, link.State)
	require.Equal(t, "m2", link.Fragment)
}

func TestSourceValuesRefusedGrowthKeepsBindings(t *testing.T) {
	a, err := validation.NewBudgetAccount(validation.Budgets{MaxBufferedBytes: 1024})
	require.NoError(t, err)
	recorder, err := newSourceValueRecorder(a, sourceDocumentID, "")
	require.NoError(t, err)
	defer recorder.release()
	// Simulate a full binding array with one already admitted occurrence.
	recorder.records = []sourceValueRecord{{}}
	recorder.out.Values = []SourceValue{{Lexical: "1"}}
	recorder.records, err = sourceValuesGrow(recorder, recorder.records)
	require.ErrorIs(t, err, validation.ErrResourceLimit)
	require.Len(t, recorder.records, 1)
	values, err := recorder.finish(nil, false, false)
	require.NoError(t, err)
	require.False(t, values.Complete)
	require.Equal(t, "1", values.Values[0].Lexical)
	require.Nil(t, values.Values[0].Owner)
}

func TestReadXMLMandatoryCounts(t *testing.T) {
	// Eleven elements and four attributes on separate tags. A defaulted
	// attribute and a skipped foreign element also count on the input side.
	base := processingScore(processingNote)
	for _, tc := range []struct {
		name, input  string
		nodes, attrs int64
	}{
		{"written", base, 11, 4},
		{"defaulted", processingDefault + base, 11, 5},
		{"foreign", processingScore(processingNote + `<f:extra xmlns:f="urn:skip" a="1"/>`), 12, 6},
	} {
		for mask := 0; mask < 4; mask++ {
			t.Run(fmt.Sprintf("%s/mask%d", tc.name, mask), func(t *testing.T) {
				o := XMLReadOptions{SourceValues: mask&1 != 0}
				if mask&2 != 0 {
					o.Source = &SourceOptions{Profile: ProfileSourceLine}
					o.Model = &ModelOptions{}
				}
				o.XML.Budgets = validation.Budgets{MaxNodes: tc.nodes, MaxAttributes: tc.attrs}
				r, err := ReadXML(t.Context(), strings.NewReader(tc.input), o)
				require.NoError(t, err)
				require.NotNil(t, r.Document)
				for _, kind := range []validation.BudgetKind{validation.BudgetNodes, validation.BudgetAttributes} {
					below := o
					if kind == validation.BudgetNodes {
						below.XML.Budgets.MaxNodes--
					} else {
						below.XML.Budgets.MaxAttributes--
					}
					r, err := ReadXML(t.Context(), strings.NewReader(tc.input), below)
					var limit *validation.ResourceError
					require.ErrorAs(t, err, &limit)
					require.Equal(t, kind, limit.Kind)
					require.Nil(t, r.Document)
					require.Equal(t, validation.ConversionIncomplete, r.Conversion.State)
					if o.SourceValues {
						require.False(t, r.SourceValues.Complete)
						for _, v := range r.SourceValues.Values {
							require.Nil(t, v.Owner)
						}
						if tc.name == "foreign" {
							require.Equal(t, "1", sourceValueAt(t, r.SourceValues, "/score-partwise/part/measure/note/duration").Lexical)
						}
					}
				}
			})
		}
	}
}
