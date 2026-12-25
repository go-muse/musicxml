package validation

import "testing"

func geometrySelectorFixture() (*factNode, *contextBindings) {
	n := localNode(1, 0, "positioned")
	typ := contextNamedType("positioned")
	n.header.Type = testEvidence(stateKnown(typ))
	bindings := &contextBindings{Attributes: make(map[contextRole]map[ComponentID]AttributeSelector)}
	for _, name := range []string{"default-x", "default-y", "relative-x", "relative-y", "bezier-x", "bezier-y", "bezier-x2", "bezier-y2", "bezier-offset", "bezier-offset2"} {
		bindings.Attributes[layoutRole("@"+name)] = map[ComponentID]AttributeSelector{typ: localAttr(name)}
		localSetAttr(n, name, localString("12"))
	}
	return n, bindings
}

// Exercise all ten geometry selectors on a single assessed owner. Account
// and session lifetime match a single independent pass over the node.
func BenchmarkLayoutGeometrySelectors(b *testing.B) {
	n, bindings := geometrySelectorFixture()
	p := &contextPlan{Bindings: bindings}
	ctx := b.Context()
	for b.Loop() {
		account, err := NewBudgetAccount(Budgets{})
		if err != nil {
			b.Fatal(err)
		}
		s := &Session{account: account, documentID: "doc", root: n, denseNodes: []*factNode{n}}
		r := &contextReader{ctx: ctx, s: s, b: bindings}
		if err := layoutStatic(r, RuleKey{"layout", 1}, n, p); err != nil {
			b.Fatal(err)
		}
		if facts, _ := account.Usage(BudgetContextFacts); facts != 10 {
			b.Fatalf("got %d facts", facts)
		}
		s.cleanup()
	}
}
