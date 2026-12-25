package validation_test

import (
	"reflect"
	"strings"
	"testing"

	musicxml "github.com/go-muse/musicxml"
	"github.com/go-muse/musicxml/validation"
)

func TestContextReaderGeometrySourceAndModel(t *testing.T) {
	for _, tc := range []struct {
		name, dtd, attribute string
		source, model        validation.EvidenceState
		value                string
	}{
		{"written", "", ` default-x="12"`, validation.EvidenceKnown, validation.EvidenceKnown, "12"},
		{"DTDDefault", `<!DOCTYPE score-partwise [<!ATTLIST note default-x CDATA "12">]>`, "", validation.EvidenceKnown, validation.EvidenceKnown, "12"},
		{"absent", "", "", validation.EvidenceAbsent, validation.EvidenceAbsent, ""},
		// An exponent is not an XML Schema decimal. The lenient model can
		// represent it and serializes the assessed field as a decimal.
		{"invalidLexeme", "", ` default-x="1e2"`, validation.EvidenceInvalid, validation.EvidenceKnown, "100"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			xml := tc.dtd + `<score-partwise version="4.0"><part-list><score-part id="P1"><part-name>A</part-name></score-part></part-list><part id="P1"><measure number="1"><note` + tc.attribute + `><rest/><duration>1</duration></note></measure></part></score-partwise>`
			result, err := musicxml.DecodeAssessed(t.Context(), strings.NewReader(xml), musicxml.DecodeAssessmentOptions{Lenient: true, Assessment: &musicxml.SourceOptions{Context: validation.ContextFamilyLayout}})
			if err != nil {
				t.Fatal(err)
			}
			check := func(report validation.Report, want validation.EvidenceState, path string) {
				t.Helper()
				for _, v := range report.Context {
					if v.Property != "layout.default-x" || len(v.Origins) != 1 || v.Origins[0].Path != path {
						continue
					}
					l := v.Layout
					if l == nil || l.Origin != v.Subject || l.Scope != v.Subject || v.Origins[0].DocumentID != v.Subject.DocumentID ||
						l.Applicability.State != validation.EvidenceKnown || !l.Applicability.Value || l.Provenance != validation.ContextExplicit ||
						v.Value.State != want || !reflect.DeepEqual(l.Raw, v.Value) {
						t.Fatalf("unexpected geometry: %+v layout=%+v", v, l)
					}
					if want == validation.EvidenceInvalid && v.Value.Cause == nil {
						t.Fatal("missing invalid cause")
					}
					if want == validation.EvidenceKnown && v.Value.Value.Decimal.String() != tc.value {
						t.Fatalf("value=%+v", v.Value)
					}
					return
				}
				t.Fatal("missing note geometry")
			}
			source, err := musicxml.InspectXML(t.Context(), strings.NewReader(xml), musicxml.SourceOptions{Context: validation.ContextFamilyLayout, Profile: musicxml.ProfileSourceSemantics})
			if err != nil {
				t.Fatal(err)
			}
			check(source, tc.source, "/score-partwise/part/measure/note")
			check(result.ModelLine, tc.model, "ScorePartwise.Part[0].Measure[0].Content[0].Note")
		})
	}
}
