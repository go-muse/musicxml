package validation

import (
	"strings"
	"testing"
)

// Keep the non-table vocabulary explicit and independent of the runtime switch.
var fixedLayoutTestProperties = []ContextProperty{
	"layout.name-display-onset",
	"layout.kind-text-placement",
	"layout.opus-new-page",
	"layout.opus-version",
	"layout.language",
	"layout.lyric-placement",
	"layout.scope",
	"layout.page-height",
	"layout.page-width",
	"layout.system-distance",
	"layout.top-system-distance",
	"layout.staff-distance",
	"layout.measure-distance",
	"layout.left-margin",
	"layout.right-margin",
	"layout.top-margin",
	"layout.bottom-margin",
	"layout.staff-number",
	"layout.margin-type",
	"layout.millimeters",
	"layout.tenths",
	"layout.millimeters-per-tenth",
	"layout.first-system-on-page",
	"layout.first-visible-staff",
	"layout.physical-page",
	"layout.system",
	"layout.breaks-complete",
	"layout.display",
	"layout.horizontal-anchor",
	"layout.geometry",
	"layout.width-outcome",
	"layout.display-active",
	"layout.page-left-margin",
	"layout.page-right-margin",
	"layout.page-top-margin",
	"layout.page-bottom-margin",
	"layout.system-left-margin",
	"layout.system-right-margin",
	"layout.effective-left-margin",
	"layout.effective-right-margin",
	"layout.left-divider-x",
	"layout.left-divider-y",
	"layout.right-divider-x",
	"layout.right-divider-y",
}

// Compare complete keys against the old linear membership rules.
func referenceLayoutTableProperty(p ContextProperty) bool {
	for _, r := range layoutConstantRules {
		if p == ContextProperty("layout."+r.Property) {
			return true
		}
	}
	for _, e := range layoutElements {
		if e.typ == "tenths" && p == ContextProperty("layout.declared-"+e.name) {
			return true
		}
	}
	for _, a := range layoutAttributes {
		if p == ContextProperty("layout."+a.name) {
			return true
		}
	}
	return false
}

func TestLayoutPropertyVocabulary(t *testing.T) {
	check := func(p ContextProperty, want bool) {
		t.Helper()
		_, indexed := layoutTableProperties[p]
		if indexed != referenceLayoutTableProperty(p) || layoutPropertyValid(p) != want {
			t.Errorf("%q: indexed=%v valid=%v want valid=%v", p, indexed, layoutPropertyValid(p), want)
		}
	}
	for p := range layoutTableProperties {
		check(p, true)
	}
	for _, r := range layoutConstantRules {
		check(ContextProperty("layout."+r.Property), true)
	}
	for _, e := range layoutElements {
		check(ContextProperty("layout.declared-"+e.name), e.typ == "tenths")
	}
	for _, a := range layoutAttributes {
		check(ContextProperty("layout."+a.name), true)
	}
	for _, group := range [][]ContextProperty{fixedLayoutTestProperties, layoutStateProperties} {
		for _, p := range group {
			check(p, true)
			check(ContextProperty(strings.ToUpper(string(p))), false)
		}
	}
	for _, p := range []ContextProperty{"", "layout.", "layout.unknown", "layout.declared-", "layout.declared-millimeters", "layout.Default-x", "layout.default-x ", "layouts.default-x", "layout.declared-page-heigh", ContextPropertySpan, ContextPrintObject} {
		check(p, false)
	}
}

func TestLayoutPropertyPayloadAndOrder(t *testing.T) {
	for _, mask := range []ContextFamilies{0, ContextFamilyAll} {
		s := rationalSession(t, Budgets{})
		defer s.cleanup()
		s.contextFamilies = mask
		r := ContextResult{Provider: RuleKey{"layout", 1}, Subject: NodeRef{"score", 1}, Property: "layout.default-x"}
		if err := s.publishContextResult(t.Context(), r); err == nil {
			t.Fatal("missing layout payload accepted")
		}
		r.Layout = &LayoutContextResult{}
		r.Property = "layout.declared-note"
		if err := s.publishContextResult(t.Context(), r); err == nil {
			t.Fatal("non-tenths declaration accepted")
		}
		if len(s.contextResults) != 0 {
			t.Fatal("invalid result published")
		}
		props := []ContextProperty{"layout.implicit-measure", "layout.declared-page-width", "layout.default-x", "layout.geometry", "layout.clef-line"}
		for _, property := range props {
			r.Property = property
			if err := s.publishContextResult(t.Context(), r); err != nil {
				t.Fatal(err)
			}
		}
		if mask == 0 {
			props = nil
		}
		if len(s.contextResults) != len(props) {
			t.Fatalf("mask %v: got %d records", mask, len(s.contextResults))
		}
		for i, p := range props {
			if s.contextResults[i].Property != p {
				t.Fatalf("record %d: want %q", i, p)
			}
		}
	}
}

func TestLayoutPropertyConcurrentReaders(t *testing.T) {
	for i := 0; i < 8; i++ {
		t.Run("reader", func(t *testing.T) {
			t.Parallel()
			if !layoutPropertyValid("layout.declared-page-width") || layoutPropertyValid("layout.declared-note") {
				t.Fatal("invalid membership")
			}
		})
	}
}

func BenchmarkLayoutPropertyBuild(b *testing.B) {
	for b.Loop() {
		if len(newLayoutTableProperties()) == 0 {
			b.Fatal("no table properties")
		}
	}
}
