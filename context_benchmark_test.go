package musicxml

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/go-muse/musicxml/validation"
)

var benchmarkRetention = []struct {
	name string
	mask validation.ContextFamilies
}{
	{"retainNone", 0},
	{"retainAll", validation.ContextFamilyAll},
}

// Keep the original name prefix selectable. Timeline alone doesn't publish
// context records, even when the caller asks to retain every family.
func BenchmarkContextProfiles(b *testing.B) {
	for _, count := range []int{100, 1000} {
		source := []byte(independentTimelineScore(count, false, "1"))
		for _, profile := range []struct {
			extended bool
			source   SourceProfile
			model    ModelProfile
		}{
			{false, ProfileSourceTimeline, ProfileModelTimeline},
			{true, ProfileSourceContext, ProfileModelContext},
		} {
			for _, model := range []bool{false, true} {
				for _, retain := range benchmarkRetention {
					name := fmt.Sprintf("notes%d/model%t/context%t/%s", count, model, profile.extended, retain.name)
					b.Run(name, func(b *testing.B) {
						budgets := benchmarkThroughputBudgets()
						wantRecords := profile.extended && retain.mask != 0
						if model {
							doc := benchmarkDecode(b, source)
							opts := ModelOptions{Profile: profile.model, Budgets: budgets, Context: retain.mask}
							benchmarkValidation(b, func() {
								r, err := AssessModel(b.Context(), doc, opts)
								checkBenchmarkReport(b, r, err, profile.model.ID(), wantRecords)
							})
							return
						}
						opts := SourceOptions{Profile: profile.source, Budgets: budgets, Context: retain.mask}
						benchmarkValidation(b, func() {
							r, err := InspectXML(b.Context(), bytes.NewReader(source), opts)
							checkBenchmarkReport(b, r, err, profile.source.ID(), wantRecords)
						})
					})
				}
			}
		}
	}
}
