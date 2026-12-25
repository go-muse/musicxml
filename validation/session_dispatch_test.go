package validation

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// A document prerequisite defers the applicable child rule until Finish.
// Unknown component evidence must record an outcome even before root close.
func dispatchMixedEngine(t *testing.T) *Engine {
	t.Helper()
	rules, profiles, plans := catalogFixture(t)
	doc := rules[0]
	doc.Scope = ScopeDocument
	child := cloneRule(doc)
	child.Key.ID = "child-dependent"
	child.Scope = ScopeNode
	child.Selector.Declaration.Occurrence = "test.child"
	child.Requires = []Dependency{{Kind: DependencyRule, Rule: doc.Key, Relation: RelationDocument}}
	unknown := cloneRule(child)
	unknown.Key.ID = "unknown-type"
	unknown.Requires = nil
	unknown.Selector = Selector{Component: &ComponentID{Assembly: AssemblyMusicXML, Kind: ComponentType, Name: QName{Local: "type"}}}
	p := profiles[0]
	for _, r := range []RuleDefinition{child, unknown} {
		p.Required = append(p.Required, r.Key)
		p.Support = append(p.Support, RuleSupport{Rule: r.Key, State: ImplementationAvailable})
	}
	c, err := NewCatalog([]RuleDefinition{unknown, doc, child}, []Profile{p}, plans)
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestSessionDispatch(t *testing.T) {
	e := dispatchMixedEngine(t)
	for _, tc := range []string{"complete", "truncated", "interrupted", "canceled"} {
		t.Run(tc, func(t *testing.T) {
			run := func(strategy evaluationStrategy, observe bool, limit int64, want error) (Report, int64) {
				t.Helper()
				limits := Budgets{MaxRuleSteps: limit}
				if tc == "truncated" {
					limits.MaxDiagnostics = 1
				}
				a, err := NewBudgetAccount(limits)
				if err != nil {
					t.Fatal(err)
				}
				if err := a.Charge(BudgetRuleSteps, 1); err != nil {
					t.Fatal(err)
				}
				ctx := t.Context()
				s, err := e.Begin(ctx, RunOptions{DocumentID: "doc", Profile: "test.source", Account: a, Context: ContextFamilyAll})
				if err != nil {
					t.Fatal(err)
				}
				s.strategy = strategy
				s.accumulator.deferred = strategy == strategyWindowed
				const root = NodeID(91)
				if err := s.OpenNode(ctx, factHeader(root, 0, "test.root", "root")); err != nil {
					t.Fatal(err)
				}
				for i, occ := range []string{"test.child", "other", "test.child"} {
					id := NodeID(i + 50000)
					if err := s.OpenNode(ctx, factHeader(id, root, occ, "child")); err != nil {
						t.Fatal(err)
					}
					qaClose(t, s, factEnd(id))
				}
				completion := Completion{InputComplete: true, Syntax: SyntaxWellFormed}
				closed := 4
				if tc == "interrupted" {
					completion = Completion{Syntax: SyntaxIncomplete}
					closed--
				} else {
					qaClose(t, s, factEnd(root))
				}
				if tc == "canceled" {
					canceled, cancel := context.WithCancel(ctx)
					cancel()
					ctx = canceled
				}
				calls := 0
				if observe {
					old := finishObserver
					defer func() { finishObserver = old }()
					finishObserver = func(stage string, _ *Account) {
						if stage == "evaluated" {
							calls++
						}
					}
				}
				r, err := s.Finish(ctx, completion)
				if !errors.Is(err, want) || errors.Is(err, ErrIncompleteAssessment) != (want != nil) {
					t.Fatalf("err=%v want=%v", err, want)
				}
				if observe && want == nil && calls != closed*3 {
					t.Fatalf("observed %d want %d", calls, closed*3)
				}
				for _, kind := range []BudgetKind{BudgetBufferedBytes, BudgetDepth} {
					if live, err := a.Usage(kind); err != nil || live != 0 {
						t.Fatalf("live %s=%d err=%v", kind, live, err)
					}
				}
				steps, _ := a.Usage(BudgetRuleSteps)
				return r, steps
			}
			var want error
			if tc == "canceled" {
				want = context.Canceled
			}
			reference, steps := run(strategyBuffered, true, 0, want)
			if tc == "truncated" && (!reference.DiagnosticsTruncated || len(reference.Findings) != 1) {
				t.Fatal("missing truncation")
			}
			if tc == "complete" && (reference.Counts.Unknown == 0 || reference.Counts.NotApplicable == 0 || reference.Counts.Fail == 0) {
				t.Fatalf("missing outcomes: %+v", reference.Counts)
			}
			t.Logf("steps=%d counts=%+v verdict=%v findings=%d", steps, reference.Counts, reference.Conformance, len(reference.Findings))
			for _, strategy := range []evaluationStrategy{strategyBuffered, strategyWindowed} {
				got, used := run(strategy, false, steps, want)
				if !reflect.DeepEqual(got, reference) || steps != used {
					t.Fatalf("strategy=%v got=%+v steps=%d want=%+v steps=%d", strategy, got, used, reference, steps)
				}
				if tc == "complete" {
					short, used := run(strategy, false, steps-1, ErrResourceLimit)
					baseline, prior := run(strategy, true, steps-1, ErrResourceLimit)
					if used > steps-1 || prior != used || !reflect.DeepEqual(short, baseline) {
						t.Fatal("one-under report or charge changed")
					}
				}
			}
		})
	}
}
