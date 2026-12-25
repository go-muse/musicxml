package validation

import (
	"errors"
	"reflect"
	"testing"
)

// Consecutive nodes write different timing fields. Neither a retained copy
// nor a rejected publication may leave values in the next node's scratch.
func TestPerformanceScratchOwnershipAndLimits(t *testing.T) {
	run := func(mask ContextFamilies, budget Budgets) ([]ContextResult, int64, error) {
		s := rationalSession(t, budget)
		s.documentID = "doc"
		s.contextFamilies = mask
		defer func() {
			s.cleanup()
			if used := rationalUsage(t, s, BudgetBufferedBytes); used != 0 {
				t.Errorf("after cleanup: %d bytes", used)
			}
		}()
		b := &contextBindings{ElementRoles: map[DeclarationID][]contextRole{localDecl("pan"): {"perf-pan"}, localDecl("elevation"): {"perf-elevation"}}}
		r := &contextReader{ctx: t.Context(), s: s, b: b}
		sr := &stateReader{ctx: t.Context(), s: s, b: &timelineBindings{}}
		var scratch performanceScratch
		var order int64
		for i, name := range []string{"pan", "elevation"} {
			n := localNode(NodeID(i+1), 0, name)
			value := localDecimal(t, []string{"12.5", "3.25"}[i])
			n.end.Scalar.Value = testEvidence(stateKnown(Atomic{Kind: AtomicDecimal, Decimal: value}))
			err := scratch.projectNode(t.Context(), s, sr, r, RuleKey{"performance", 1}, nil, nil, nil, &order, n)
			if scratch.timing != nil && !reflect.DeepEqual(*scratch.timing, TimingContextResult{}) {
				t.Fatal("scratch retained node data")
			}
			if err != nil {
				return s.contextResults, 0, err
			}
		}
		if got := rationalUsage(t, s, BudgetContextFacts); got != 2 {
			t.Fatalf("charged %d facts", got)
		}
		return s.contextResults, rationalUsage(t, s, BudgetBufferedBytes), nil
	}
	first, used, err := run(ContextFamilyTiming, Budgets{})
	if err != nil || len(first) != 2 || used <= 1 {
		t.Fatalf("records=%d bytes=%d error=%v", len(first), used, err)
	}
	exact := Budgets{MaxContextFacts: 2, MaxBufferedBytes: used}
	next, _, err := run(ContextFamilyAll, exact)
	if err != nil || !reflect.DeepEqual(first, next) {
		t.Fatalf("exact limits: %v", err)
	}
	a, b := first[0], first[1]
	if a.Timing == nil || b.Timing == nil || a.Timing == b.Timing || a.Timing.Pan.Value.String() != "12.5" || b.Timing.Elevation.Value.String() != "3.25" || b.Timing.Pan.State == EvidenceKnown {
		t.Fatal("timing numbers or ownership changed after session cleanup")
	}
	if len(a.Origins) != 1 || a.Origins[0].Path != "/pan" || len(b.Origins) != 1 || b.Origins[0].Path != "/elevation" {
		t.Fatal("origins changed")
	}
	a.Origins[0].Path = "edited"
	a.Timing.Pan = Evidence[Decimal]{}
	if next[0].Origins[0].Path != "/pan" || next[0].Timing.Pan.Value.String() != "12.5" {
		t.Fatal("aliased records across calls")
	}
	if rows, _, err := run(0, Budgets{MaxContextFacts: 2}); err != nil || len(rows) != 0 {
		t.Fatalf("unselected: %v", err)
	}
	for _, test := range []struct {
		mask   ContextFamilies
		budget Budgets
		kind   BudgetKind
	}{
		{0, Budgets{MaxContextFacts: 1}, BudgetContextFacts},
		{ContextFamilyTiming, Budgets{MaxContextFacts: 1}, BudgetContextFacts},
		{ContextFamilyTiming, Budgets{MaxBufferedBytes: used - 1}, BudgetBufferedBytes},
	} {
		rows, _, err := run(test.mask, test.budget)
		var limit *ResourceError
		if !errors.As(err, &limit) || limit.Kind != test.kind || len(rows) > 1 {
			t.Fatalf("one under %v: rows=%d err=%v", test.kind, len(rows), err)
		}
	}
}
