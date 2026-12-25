package validation

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// Use the schema fixture's actual declarations and required-slot proof, mapped
// to the same role spelling the geometry loop supplies.
func TestContextRoleSessionReuseGeometrySchema(t *testing.T) {
	for _, tc := range []struct {
		name, actual string
		attrs        map[QName]string
		complete     bool
	}{
		{"written", "A", map[QName]string{{Local: "type"}: "5"}, true},
		{"inherited", "inherited", map[QName]string{{Local: "type"}: "6"}, true},
		{"actualTypeOverride", "optional", map[QName]string{{Local: "type"}: "7"}, true},
		{"wrongNamespace", "A", map[QName]string{{Space: "urn:foreign", Local: "type"}: "1"}, true},
		{"missingRequired", "A", nil, true},
		{"invalid", "A", map[QName]string{{Local: "type"}: "bad"}, true},
		{"incomplete", "A", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, b := contextRequiredFixture(t, tc.actual, tc.attrs, tc.complete, XSDCheckAttributes)
			n := s.node(1)
			// Exercise the exact-use scan for inherited slots.
			b.AttributeRoles = nil
			for name, original := range map[string]contextRole{"type": "required", "number": "number"} {
				role := layoutRole("@" + name)
				b.Attributes[role] = b.Attributes[original]
				b.AttributeUses[role] = b.AttributeUses[original]
				r := &contextReader{ctx: t.Context(), s: s, b: b}
				wantOwned := r.attributeOwner(n, role)
				var want Evidence[Atomic]
				if wantOwned {
					want = layoutAttribute(r, n, name)
				}
				if r.err != nil {
					t.Fatal(r.err)
				}
				got, owned := layoutGeometryAttribute(r, n, name)
				if r.err != nil || owned != wantOwned || !reflect.DeepEqual(got, want) {
					t.Fatalf("%s: owned=%v raw=%+v err=%v, want %v %+v", name, owned, got, r.err, wantOwned, want)
				}
				if name == "type" {
					switch tc.name {
					case "written", "inherited":
						if !owned || got.State != EvidenceKnown {
							t.Fatalf("expected a known value: %+v", got)
						}
					case "missingRequired", "wrongNamespace", "invalid":
						if got.State != EvidenceInvalid || got.Cause == nil {
							t.Fatalf("lost invalid cause: %+v", got)
						}
					case "incomplete":
						if got.State == EvidenceAbsent || got.State == EvidenceKnown {
							t.Fatalf("incomplete treated as certain: %+v", got)
						}
					}
				} else if tc.name == "written" {
					effective := r.attribute(n, role)
					if got.State != EvidenceAbsent || effective.State != EvidenceKnown || effective.Value.Integer.String() != "1" {
						t.Fatalf("schema default: %+v / %+v", got, effective)
					}
				}
			}
		})
	}
}

func TestContextRoleSessionReuseGeometryAccounting(t *testing.T) {
	n, b := geometrySelectorFixture()
	read := func(t *testing.T, ctx context.Context, limit int64, reference bool, name string) (int64, error) {
		s := rationalSession(t, Budgets{MaxRuleSteps: limit})
		defer s.cleanup()
		r := &contextReader{s: s, ctx: ctx, b: b}
		var v Evidence[Atomic]
		var owned bool
		if reference {
			owned = r.attributeOwner(n, layoutRole("@"+name))
			if owned {
				v = layoutAttribute(r, n, name)
			}
		} else {
			v, owned = layoutGeometryAttribute(r, n, name)
		}
		if r.err == nil && (owned != (name == "bezier-offset2") || owned && v.State != EvidenceKnown) {
			t.Fatalf("unexpected result %q: owned=%v value=%+v", name, owned, v)
		}
		return rationalUsage(t, s, BudgetRuleSteps), r.err
	}
	for _, name := range []string{"bezier-offset2", "missing"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := &rationalCancelContext{Context: t.Context(), at: 1 << 30}
			exact, err := read(t, c, 0, true, name)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 3; i++ {
				used, err := read(t, t.Context(), exact, false, name)
				if err != nil || used != exact {
					t.Fatalf("used=%d want=%d err=%v", used, exact, err)
				}
			}
			if _, err := read(t, t.Context(), exact-1, false, name); !errors.Is(err, ErrResourceLimit) {
				t.Fatalf("one under: %v", err)
			}
			for at := 1; at <= c.calls; at++ {
				if _, err := read(t, &rationalCancelContext{Context: t.Context(), at: at}, 0, false, name); !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel at %d: %v", at, err)
				}
			}
		})
	}
}
