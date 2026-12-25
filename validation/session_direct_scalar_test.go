package validation

import "testing"

// Use an independent list of consumers rather than reading directScalarPlans.
func scalarReleaseOracle(c *CompiledCatalog, id ProfileID) bool {
	if c == nil || len(c.orders[id]) == 0 {
		return false
	}
	for _, key := range c.orders[id] {
		p, ok := c.plans[c.rules[key].Predicate]
		if !ok && c.supports[id][key].State != ImplementationUnsupported {
			return false
		}
		switch p.kind {
		case planAtomic, planIdentityDeclare, planIdentityReference, planContextDefault:
			return false
		}
	}
	return true
}

func TestSessionDirectScalarProfileOrder(t *testing.T) {
	// Only Begin's selection is under test here. The hand-built orders include
	// a reader between unrelated rules, and a profile with no prepared order.
	c := &CompiledCatalog{profiles: map[ProfileID]Profile{}, orders: map[ProfileID][]RuleKey{}, rules: map[RuleKey]RuleDefinition{}, plans: map[string]Plan{}}
	for _, k := range []planKind{planAtomic, planIdentityDeclare, planIdentityReference, planContextDefault, planContextValue, planContextCompare, planAttribute, planChildren, planXSD, planModelRepresentation, planContextLayout, planContextPerformance, "missing"} {
		id := ProfileID(k)
		c.profiles[id] = Profile{ID: id, Target: TargetSource}
		for _, kind := range []planKind{planChildren, k, planAttribute} {
			key := RuleKey{RuleID(kind), 1}
			c.orders[id] = append(c.orders[id], key)
			c.rules[key] = RuleDefinition{Key: key, Predicate: string(kind)}
			if kind != "missing" {
				c.plans[string(kind)] = Plan{kind: kind, key: "ids"}
			}
		}
	}
	c.profiles["unprepared"] = Profile{ID: "unprepared"}
	engine, err := NewEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	for id := range c.profiles {
		t.Run(string(id), func(t *testing.T) {
			t.Parallel()
			s, err := engine.Begin(t.Context(), RunOptions{Profile: id, DocumentID: string(id)})
			if err != nil {
				t.Fatal(err)
			}
			defer s.cleanup()
			if want := scalarReleaseOracle(c, id); s.directScalarFree != want {
				t.Fatalf("release=%t want=%t", s.directScalarFree, want)
			}
		})
	}
}

func TestSessionDirectScalarLifetime(t *testing.T) {
	rules, profiles, plans := catalogFixture(t)
	compare, err := NewAtomicComparisonPlan(ComparisonEqual, localString("kept"))
	if err != nil {
		t.Fatal(err)
	}
	direct := rules[0]
	direct.Key = RuleKey{"test.compare", 1}
	direct.Predicate = "compare"
	direct.Targets = []Target{TargetSource, TargetModel}
	p := profiles[0]
	p.ID = "direct"
	p.Required = []RuleKey{direct.Key}
	p.Support = []RuleSupport{{Rule: direct.Key, State: ImplementationAvailable}}
	m := p
	m.Target, m.ID = TargetModel, "model"
	c, err := NewCatalog(append(rules, direct), append(profiles, p, m), append(plans, PlanBinding{ID: "compare", Plan: compare}))
	if err != nil {
		t.Fatal(err)
	}
	engine, err := NewEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []ProfileID{"test.source", "direct", "model", "manual"} {
		t.Run(string(id), func(t *testing.T) {
			t.Parallel()
			var s *Session
			if id == "manual" {
				s = rationalSession(t, Budgets{})
				s.catalog = c
				s.profile = profiles[0]
			} else {
				var err error
				s, err = engine.Begin(t.Context(), RunOptions{DocumentID: "doc", Profile: id})
				if err != nil {
					t.Fatal(err)
				}
			}
			defer s.cleanup()
			if err := s.ensureFactPool(); err != nil {
				t.Fatal(err)
			}
			s.nodeCount = 2
			s.root = localNode(1, 0, "parent")
			s.schema = &schemaSession{keepTyped: true}
			n := localNode(2, 1, "child")
			localSetAttr(n, "attr", localString("kept"))
			a := &n.attributes[0]
			for _, v := range []Evidence[Atomic]{
				{State: EvidenceUnknown, Reason: "unknown"},
				{State: EvidenceInvalid, Cause: &DecisionRef{Rule: direct.Key, Subject: NodeRef{"doc", 2}}},
				{State: EvidenceKnown, Value: localString("kept"), Reason: "preserve"},
				{State: EvidenceKnown, Value: localString("kept"), Cause: &DecisionRef{Rule: direct.Key, Subject: NodeRef{"doc", 2}}},
				stateKnown(localString("kept")),
			} {
				owned, size, err := s.retainAtomicCounted(v)
				if err != nil {
					t.Fatal(err)
				}
				attr, attrSize, err := s.retainAtomicCounted(v)
				if err != nil {
					t.Fatal(err)
				}
				n.end.Scalar.Value, n.atomicRetainedBytes = owned, int32(size)
				a.Scalar.Value, a.atomicRetainedBytes = attr, int32(attrSize)
				before := rationalUsage(t, s, BudgetBufferedBytes)
				// Neither the root nor an uncounted node can be released.
				parent := s.root
				s.root = n
				s.releaseSettledNodeFacts(n)
				s.root, s.nodeCount = parent, 0
				s.releaseSettledNodeFacts(n)
				if n.end.Scalar.Value != owned || a.Scalar.Value != attr {
					t.Fatal("released protected values")
				}
				s.nodeCount = 2
				s.releaseSettledNodeFacts(n)
				delta := before - rationalUsage(t, s, BudgetBufferedBytes)
				if id == "test.source" && v.State == EvidenceKnown && v.Reason == "" && v.Cause == nil {
					if delta != size+attrSize || n.end.Scalar.Value != &s.facts.releasedAtomic || a.Scalar.Value != &s.facts.releasedAtomic {
						t.Fatal("did not release exactly the two known values")
					}
				} else if delta != 0 || n.end.Scalar.Value != owned || a.Scalar.Value != attr {
					t.Fatal("lost direct or uncertain evidence")
				}
			}
			if id == "direct" || id == "model" {
				d, pending, err := s.evaluatePlan(t.Context(), n, direct, compare, true)
				if err != nil || pending || d.Outcome != OutcomePass || s.schema.typedReleased || s.readAtomic(a.Scalar.Value).Value.Text != "kept" {
					t.Fatalf("direct read: %+v %v", d, err)
				}
			}
		})
	}
}

func TestSessionDirectScalarIndependentOfTypedRetention(t *testing.T) {
	e := sourceSchemaEngine(t, XSDCheckScalar)
	for _, opts := range []RunOptions{{}, {Context: ContextFamilyAll}, {resourceSnapshot: true}} {
		opts.Profile, opts.DocumentID = "source-schema-test", "score"
		s, err := e.Begin(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer s.cleanup()
		if !s.directScalarFree || s.schema.keepTyped != (opts.Context != 0 || opts.resourceSnapshot || keepTypedXSD) {
			t.Fatal("conflated typed retention and direct readers")
		}
	}
}
