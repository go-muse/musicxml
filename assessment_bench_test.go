package musicxml

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/go-muse/musicxml/validation"
)

// Go runs benchmarks serially. Only the first invocation can measure startup.
var benchmarkColdStarted bool

// Warm lazy catalogs and dictionaries outside Loop. For first-call costs,
// set MUSICXML_BENCH_COLD=1 and run one exact leaf with -benchtime=1x
// -count=1 in a fresh process. Never mix these samples with warm runs.
func benchmarkValidation(b *testing.B, run func()) {
	cold := os.Getenv("MUSICXML_BENCH_COLD") == "1"
	if cold {
		if benchmarkColdStarted {
			b.Fatal("select one cold benchmark and -count=1 per process")
		}
		benchmarkColdStarted = true
	} else {
		run()
	}
	b.ReportAllocs()
	for b.Loop() {
		run()
	}
	if cold {
		if b.N != 1 {
			b.Fatal("cold measurement requires -benchtime=1x")
		}
		b.ReportMetric(1, "cold-start/op")
	}
}

func benchmarkRead(b *testing.B, path string) []byte {
	b.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		b.Fatal(err)
	}
	return data
}

func benchmarkDecode(b *testing.B, data []byte) Document {
	doc, err := Decode(bytes.NewReader(data))
	if err != nil || doc == nil {
		b.Fatalf("Decode: %T, %v", doc, err)
	}
	return doc
}

// The synthetic series measures throughput, not the safety defaults. Keep
// even the 10,000-note runs finite and fail on any premature refusal.
func benchmarkThroughputBudgets() validation.Budgets {
	return validation.Budgets{MaxBufferedBytes: 2 << 30, MaxRuleSteps: 1 << 34}
}

func benchmarkInputs(b *testing.B, run func(*testing.B, []byte, validation.Budgets)) {
	for _, file := range []struct{ name, path string }{
		{"Pitches", "testdata/corpus/musicxml-test-suite/01a-Pitches-Pitches.xml"},
		{"StaffGroups", "testdata/corpus/musicxml-test-suite/41c-StaffGroups.xml"},
		{"MozartTrio", "testdata/official/MozartTrio.musicxml"},
		{"MozaChlo", "testdata/official/MozaChloSample.musicxml"},
	} {
		b.Run(file.name+"/default", func(b *testing.B) {
			run(b, benchmarkRead(b, file.path), validation.Budgets{})
		})
	}
	for _, tc := range []struct {
		name                        string
		notes                       int
		frequentAttributes, repeats bool
	}{
		{name: "notes100", notes: 100},
		{name: "notes1000", notes: 1000},
		{name: "notes10000", notes: 10000},
		{name: "frequentAttributes", notes: 1000, frequentAttributes: true},
		{name: "repeats", notes: 1000, repeats: true},
	} {
		b.Run(tc.name+"/throughput", func(b *testing.B) {
			run(b, benchmarkScore(tc.notes, tc.frequentAttributes, tc.repeats), benchmarkThroughputBudgets())
		})
	}
}

// Four quarter notes per measure. Repeat sections cover two measures each.
func benchmarkScore(notes int, frequentAttributes, repeats bool) []byte {
	var measures strings.Builder
	bar := strings.Repeat(sourceValuesNote("1"), 4)
	for i := range notes / 4 {
		fmt.Fprintf(&measures, `<measure number="%d">`, i+1)
		if repeats && i%2 == 0 {
			measures.WriteString(`<barline location="left"><repeat direction="forward"/></barline>`)
		}
		if i == 0 || frequentAttributes {
			measures.WriteString(`<attributes><divisions>1</divisions><time><beats>4</beats><beat-type>4</beat-type></time><clef><sign>G</sign><line>2</line></clef></attributes>`)
		}
		measures.WriteString(bar)
		if repeats && i%2 == 1 {
			measures.WriteString(`<barline location="right"><repeat direction="backward"/></barline>`)
		}
		measures.WriteString("</measure>")
	}
	return []byte(sourceValuesScore(measures.String()))
}

func checkBenchmarkReport(b *testing.B, r validation.Report, err error, profile validation.ProfileID, wantRecords bool) {
	if err != nil || r.Profile.ID != profile || !r.Satisfied() || (len(r.Context) > 0) != wantRecords {
		b.Fatalf("want satisfied %s, retain records=%t; got %s, records=%d, err=%v, findings=%s", profile, wantRecords, r.Profile.ID, len(r.Context), err, localFindings(r))
	}
}

// Standalone inspection does not include conversion. Its time is not the
// cost of the shared read/conversion pass inside DecodeAssessed.
func BenchmarkSourceLine(b *testing.B) {
	benchmarkInputs(b, func(b *testing.B, data []byte, budgets validation.Budgets) {
		opts := SourceOptions{Profile: ProfileSourceLine, Budgets: budgets}
		benchmarkValidation(b, func() {
			r, err := InspectXML(b.Context(), bytes.NewReader(data), opts)
			checkBenchmarkReport(b, r, err, ProfileSourceLine.ID(), false)
		})
	})
}

func BenchmarkModelProfiles(b *testing.B) {
	benchmarkInputs(b, func(b *testing.B, data []byte, budgets validation.Budgets) {
		doc := benchmarkDecode(b, data)
		for _, tc := range []struct {
			name    string
			profile ModelProfile
		}{
			{"XSD", ProfileModelXSD}, {"Local", ProfileModelLocal}, {"Timeline", ProfileModelTimeline},
			{"Context", ProfileModelContext}, {"Default", ""}, // Includes bundled dictionaries.
		} {
			b.Run(tc.name, func(b *testing.B) {
				opts := ModelOptions{Profile: tc.profile, Budgets: budgets}
				want := tc.profile
				if want == "" {
					want = ProfileModelSemantics
				}
				benchmarkValidation(b, func() {
					r, err := AssessModel(b.Context(), doc, opts)
					checkBenchmarkReport(b, r, err, want.ID(), false)
				})
			})
		}
	})
}

func BenchmarkStrictLoading(b *testing.B) {
	benchmarkInputs(b, func(b *testing.B, data []byte, budgets validation.Budgets) {
		b.Run("Decode", func(b *testing.B) {
			benchmarkValidation(b, func() { benchmarkDecode(b, data) })
		})
		b.Run("XML", func(b *testing.B) {
			opts := DecodeAssessmentOptions{Assessment: &SourceOptions{Budgets: budgets}}
			benchmarkValidation(b, func() { benchmarkStrictXML(b, data, opts) })
		})
		b.Run("MXL", func(b *testing.B) {
			archive := ruleStepMXL(b, data)
			opts := DecodeMXLAssessmentOptions{Assessment: MXLAssessmentOptions{Graph: MXLGraphOptions{Budgets: budgets}}}
			benchmarkValidation(b, func() { benchmarkStrictMXL(b, archive, opts, 1, 1) })
		})
	})
	b.Run("multiRootLinked/default/MXL", func(b *testing.B) {
		archive := structuralRolesArchive(`<container><rootfiles><rootfile full-path="score.musicxml"/><rootfile full-path="other.pdf" media-type="application/pdf"/></rootfiles></container>`,
			assessmentZIPFixture{name: "score.musicxml", body: structuralRolesScore(`<part-link xlink:href="part.musicxml"/>`)},
			assessmentZIPFixture{name: "part.musicxml", body: structuralRolesScore("")},
			assessmentZIPFixture{name: "other.pdf", body: "%PDF-1.4\n%%EOF\n"})
		benchmarkValidation(b, func() { benchmarkStrictMXL(b, archive, DecodeMXLAssessmentOptions{}, 2, 2) })
	})
	data := benchmarkScore(1000, false, false)
	b.Run("fullContext/throughput/XML", func(b *testing.B) {
		opts := DecodeAssessmentOptions{Assessment: &SourceOptions{Budgets: benchmarkThroughputBudgets(), Context: validation.ContextFamilyAll}}
		benchmarkValidation(b, func() { benchmarkStrictXML(b, data, opts) })
	})
	b.Run("SourceValues/throughput/XML", func(b *testing.B) {
		opts := DecodeAssessmentOptions{Assessment: &SourceOptions{Budgets: benchmarkThroughputBudgets()}, SourceValues: true}
		benchmarkValidation(b, func() { benchmarkStrictXML(b, data, opts) })
	})
	b.Run("SourceValues/throughput/MXL", func(b *testing.B) {
		archive := ruleStepMXL(b, data)
		opts := DecodeMXLAssessmentOptions{Assessment: MXLAssessmentOptions{Graph: MXLGraphOptions{Budgets: benchmarkThroughputBudgets()}}, SourceValues: true}
		benchmarkValidation(b, func() { benchmarkStrictMXL(b, archive, opts, 1, 1) })
	})
	benchmarkRejectedXML(b)
}

func benchmarkStrictXML(b *testing.B, data []byte, opts DecodeAssessmentOptions) {
	r, err := DecodeAssessed(b.Context(), bytes.NewReader(data), opts)
	if err != nil || !r.Accepted || r.Document == nil || r.Conversion.State != validation.ConversionConverted {
		b.Fatalf("XML accepted=%t conversion=%s err=%v", r.Accepted, r.Conversion.State, err)
	}
	retain := opts.Assessment != nil && opts.Assessment.Context != 0
	checkBenchmarkReport(b, r.SourceLine, nil, ProfileSourceLine.ID(), retain)
	checkBenchmarkReport(b, r.ModelLine, nil, ProfileModelSemantics.ID(), retain)
	checkBenchmarkValues(b, r.SourceValues, opts.SourceValues)
}

func benchmarkStrictMXL(b *testing.B, archive []byte, opts DecodeMXLAssessmentOptions, roots, resources int) {
	r, err := DecodeMXLAssessed(b.Context(), bytes.NewReader(archive), opts)
	if err != nil || !r.Accepted || r.Package == nil || r.Conversion.State != validation.ConversionConverted ||
		r.Package.Document == nil || len(r.Package.RootFiles) != roots ||
		!r.SourceLine.Satisfied() || !r.ModelLine.Satisfied() || r.ModelLine.ResourceCount() != resources {
		b.Fatalf("MXL accepted=%t conversion=%s resources=%d err=%v", r.Accepted, r.Conversion.State, r.ModelLine.ResourceCount(), err)
	}
	checkBenchmarkValues(b, r.SourceValues, opts.SourceValues)
}

func checkBenchmarkValues(b *testing.B, v *SourceValues, want bool) {
	if (v != nil) != want || v != nil && (!v.Complete || len(v.Values) == 0) {
		b.Fatalf("unexpected source values (requested=%t)", want)
	}
}

func benchmarkRejectedXML(b *testing.B) {
	b.Run("malformed/default/XML", func(b *testing.B) {
		data := []byte("<score-partwise>")
		benchmarkValidation(b, func() {
			r, err := DecodeAssessed(b.Context(), bytes.NewReader(data), DecodeAssessmentOptions{})
			var syntax *xml.SyntaxError
			if !errors.As(err, &syntax) || !errors.Is(err, ErrIncompleteAssessment) || r.Accepted || r.Document != nil ||
				r.Conversion.State != validation.ConversionIncomplete || r.SourceLine.Syntax != validation.SyntaxMalformed || r.SourceLine.InputComplete || r.ModelLine.Requested {
				b.Fatalf("unexpected malformed XML result: accepted=%t err=%v", r.Accepted, err)
			}
		})
	})
	// Conversion drops the unknown attribute, so only the source is invalid.
	data := []byte(sourceValuesScore(`<measure number="1" bogus="1"/>`))
	for _, tc := range []struct {
		name    string
		lenient bool
	}{{"earlyRejection", false}, {"lenientContinuation", true}} {
		b.Run(tc.name+"/default/XML", func(b *testing.B) {
			opts := DecodeAssessmentOptions{Lenient: tc.lenient}
			benchmarkValidation(b, func() {
				r, err := DecodeAssessed(b.Context(), bytes.NewReader(data), opts)
				s := r.SourceLine
				if r.Accepted || r.Conversion.State != validation.ConversionConverted || !s.InputComplete || !s.AssessmentComplete ||
					s.Profile.ID != ProfileSourceLine.ID() || s.Syntax != validation.SyntaxWellFormed ||
					s.Conformance != validation.ConformanceViolated || s.Counts.Fail == 0 || s.Terminal != nil {
					b.Fatalf("expected source violation: accepted=%t err=%v", r.Accepted, err)
				}
				if tc.lenient {
					if r.Document == nil {
						b.Fatalf("missing lenient document: %v", err)
					}
					checkBenchmarkReport(b, r.ModelLine, err, ProfileModelSemantics.ID(), false)
				} else if !errors.Is(err, ErrInvalidDocument) || errors.Is(err, ErrIncompleteAssessment) || r.Document != nil || r.ModelLine.Requested {
					b.Fatalf("expected rejection before model assessment: %v", err)
				}
			})
		})
	}
}
