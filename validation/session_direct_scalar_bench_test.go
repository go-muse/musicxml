package validation

import (
	"fmt"
	"testing"
)

// Use the same rule order and release entry point across revisions. Already
// settled values isolate the cost of deciding whether release is allowed.
func BenchmarkSessionScalarRequirements(b *testing.B) {
	const id ProfileID = "scalar"
	c := &CompiledCatalog{profiles: map[ProfileID]Profile{id: {ID: id, Target: TargetSource}}, orders: map[ProfileID][]RuleKey{}, rules: map[RuleKey]RuleDefinition{}, plans: map[string]Plan{"children": {kind: planChildren}}}
	for i := range 64 {
		key := RuleKey{RuleID(fmt.Sprintf("children-%d", i)), 1}
		c.orders[id] = append(c.orders[id], key)
		c.rules[key] = RuleDefinition{Key: key, Predicate: "children"}
	}
	e, err := NewEngine(c)
	if err != nil {
		b.Fatal(err)
	}
	for _, count := range []int{0, 1000} {
		b.Run(fmt.Sprintf("nodes%d", count), func(b *testing.B) {
			nodes := make([]factNode, count)
			ctx := b.Context()
			for b.Loop() {
				s, err := e.Begin(ctx, RunOptions{DocumentID: "doc", Profile: id})
				if err != nil {
					b.Fatal(err)
				}
				if count != 0 {
					if err := s.ensureFactPool(); err != nil {
						b.Fatal(err)
					}
					s.nodeCount = 1000
					for i := range nodes {
						s.releaseSettledNodeFacts(&nodes[i])
					}
				}
				s.cleanup()
			}
		})
	}
}
