package validation

import (
	"fmt"
	"testing"
)

// Use real schema binding at root close and a mix of document obligations
// and node obligations. The engine is shared, but every iteration owns a run.
func dispatchEngine(t testing.TB) *Engine {
	t.Helper()
	child := &SchemaElement{Name: QName{Local: "child"}, Type: SchemaTypeRef{Name: QName{Space: "http://www.w3.org/2001/XMLSchema", Local: "string"}}}
	p := &SchemaParticle{Kind: SchemaParticleElement, Occurrence: SchemaOccurrence{Unbounded: true}, Element: child}
	schema, err := CompileSchema(AssemblyMusicXML, SchemaData{Elements: map[QName]*SchemaElement{
		{Local: "root"}: {Name: QName{Local: "root"}, Type: SchemaTypeRef{InlineComplex: &SchemaComplex{Form: SchemaComplexDirect, Particle: p}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	profile := Profile{ID: "dispatch", Target: TargetSource,
		MusicXMLVersion: "4.0", RegistryCommit: "3e33e4c80aa2a46ec323a5c2ea2c473e9f47905c", SupportedRoots: []QName{{Local: "root"}},
		NormativeClosure: "Only the synthetic schema obligations."}
	var rules []RuleDefinition
	var plans []PlanBinding
	assembly := AssemblyMusicXML
	for i := range 9 {
		check := XSDCheckContent
		scope := ScopeNode
		if i%3 == 0 {
			check = XSDCheckIdentity
			scope = ScopeDocument
		}
		plan, err := NewXSDPlan(schema, check)
		if err != nil {
			t.Fatal(err)
		}
		key := RuleKey{RuleID(fmt.Sprintf("test.dispatch.%d", i)), 1}
		r := RuleDefinition{Key: key, Targets: []Target{TargetSource}, Scope: scope,
			Category: CategoryNormative, Class: ClassMandatory, Role: RolePredicate, Selector: Selector{Assembly: &assembly}, Predicate: string(key.ID),
			Text:    RuleText{Title: "Schema", Explanation: "Test binding.", Message: "Test schema."},
			Sources: []SourceRef{{IDs: []string{"test.source"}, URL: "https://example.org/spec", Locator: string(check)}}}
		rules = append(rules, r)
		plans = append(plans, PlanBinding{ID: r.Predicate, Plan: plan})
		profile.Required = append(profile.Required, key)
		profile.Support = append(profile.Support, RuleSupport{Rule: key, State: ImplementationAvailable})
	}
	c, err := NewCatalog(rules, []Profile{profile}, plans)
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func BenchmarkSessionDispatch(b *testing.B) {
	e := dispatchEngine(b)
	for _, stage := range []string{"RootClose", "Finish", "Whole"} {
		b.Run(stage, func(b *testing.B) {
			ctx := b.Context()
			for b.Loop() {
				if stage != "Whole" {
					b.StopTimer()
				}
				s, err := e.Begin(ctx, RunOptions{DocumentID: "source", Profile: "dispatch"})
				if err != nil {
					b.Fatal(err)
				}
				if err := s.OpenNode(ctx, schemaPendingHeader()); err != nil {
					b.Fatal(err)
				}
				for i := range 1000 {
					h := schemaPendingHeader()
					h.ID, h.Parent, h.Name.Local, h.Location.Path = NodeID(i+2), 1, "child", "/root/child"
					if err := s.OpenNode(ctx, h); err != nil {
						b.Fatal(err)
					}
					end := schemaLexemeEnd("x")
					end.ID = h.ID
					if err := s.CloseNode(ctx, end); err != nil {
						b.Fatal(err)
					}
				}
				if stage == "RootClose" {
					b.StartTimer()
				}
				if err := s.CloseNode(ctx, schemaLexemeEnd("")); err != nil {
					b.Fatal(err)
				}
				if stage == "RootClose" {
					b.StopTimer()
				}
				if stage == "Finish" {
					b.StartTimer()
				}
				report, err := s.Finish(ctx, Completion{InputComplete: true, Syntax: SyntaxWellFormed})
				if err != nil || !report.Satisfied() {
					b.Fatalf("err=%v counts=%+v", err, report.Counts)
				}
				if stage == "RootClose" {
					b.StartTimer()
				}
			}
		})
	}
}
