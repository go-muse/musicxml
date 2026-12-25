package validation

import "testing"

func BenchmarkLayoutProperty(b *testing.B) {
	for _, tc := range []struct {
		name     string
		property ContextProperty
		want     bool
	}{
		{"early", "layout.implicit-measure", true},
		{"declared", "layout.declared-measure-distance", true},
		{"late", ContextProperty("layout." + layoutAttributes[len(layoutAttributes)-1].name), true},
		{"fixed", "layout.geometry", true},
		{"state", "layout.measure-number-display", true},
		{"miss", "layout.declared-note", false},
		{"other", ContextPropertySpan, false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				if layoutPropertyValid(tc.property) != tc.want {
					b.Fatal(tc.property)
				}
			}
		})
	}
}
