package musicxml

import (
	"testing"

	"github.com/go-muse/musicxml/validation"
)

// Measure the model walk and context session with a precompiled engine.
// Charged context facts measure work even when no records are retained.
func BenchmarkContextReaderReview(b *testing.B) {
	for _, tc := range []struct {
		name   string
		source []byte
	}{
		{"MozartTrio", benchmarkRead(b, "testdata/official/MozartTrio.musicxml")},
		{"notes100", []byte(independentTimelineScore(100, false, "1"))},
		{"notes1000", []byte(independentTimelineScore(1000, false, "1"))},
	} {
		for _, retain := range benchmarkRetention {
			b.Run(tc.name+"/"+retain.name, func(b *testing.B) {
				doc := benchmarkDecode(b, tc.source)
				engine, err := newContextAssessmentEngine()
				if err != nil {
					b.Fatal(err)
				}
				ctx := b.Context()
				var account *validation.Account
				var records int
				benchmarkValidation(b, func() {
					account, err = validation.NewBudgetAccount(benchmarkThroughputBudgets())
					if err != nil {
						b.Fatal(err)
					}
					session, err := engine.Begin(ctx, validation.RunOptions{Profile: ProfileModelContext.ID(), DocumentID: modelDocumentID, Account: account, Context: retain.mask})
					if err != nil {
						b.Fatal(err)
					}
					if _, err := walkModel(ctx, doc, session, account, modelDocumentID, modelWalkOptions{}); err != nil {
						b.Fatal(err)
					}
					r, err := session.Finish(ctx, validation.Completion{InputComplete: true, Syntax: validation.SyntaxNotAssessed})
					checkBenchmarkReport(b, r, err, ProfileModelContext.ID(), retain.mask != 0)
					records = len(r.Context)
				})
				steps, err := account.Usage(validation.BudgetRuleSteps)
				if err != nil {
					b.Fatal(err)
				}
				facts, err := account.Usage(validation.BudgetContextFacts)
				if err != nil || facts == 0 {
					b.Fatalf("context facts = %d, err = %v", facts, err)
				}
				b.ReportMetric(float64(steps), "rule-steps/op")
				b.ReportMetric(float64(facts), "context-facts/op")
				b.ReportMetric(float64(records), "retained-records/op")
			})
		}
	}
}
