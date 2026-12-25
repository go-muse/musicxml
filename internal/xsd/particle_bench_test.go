package xsd

import "testing"

type particleCase struct {
	name     string
	count    int
	mismatch bool
}

var particleCases = []particleCase{
	{"SmallSequence", 1, false},
	{"RepeatedChoice", 3, false},
	{"Long", 256, false},
	{"LateMismatch", 256, true},
}

func (tc particleCase) fixture(t testing.TB) (*Compiled, *ParticleSchema, []*Node) {
	t.Helper()
	leaf := func(name string, min uint64) *ParticleSchema {
		p := prefixLeaf(name, min, 1, false)
		p.Element.Type = TypeRef{Name: QName{Space: XSDNamespace, Local: "string"}}
		return p
	}
	body := leaf("a", 0)
	if tc.count > 1 {
		body = prefixGroup(ParticleChoice, 0, 0, true, leaf("a", 1), leaf("b", 1))
	}
	p := prefixGroup(ParticleSequence, 1, 1, false, body, leaf("tail", 1))
	data := inheritedUseFixture(0)
	data.Types[QName{Local: "Base"}].Complex.Particle = p
	c, err := Compile(data, CompileLimits{})
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, tc.count+1)
	for i := range tc.count {
		names[i] = []string{"a", "b"}[i%2]
	}
	names[tc.count] = "tail"
	if tc.mismatch {
		names[tc.count] = "wrong"
	}
	return c, c.namedTypes[QName{Local: "Base"}].complex.Particle, prefixChildren(names...)
}

func BenchmarkParticleScratch(b *testing.B) {
	for _, tc := range particleCases {
		b.Run(tc.name, func(b *testing.B) {
			_, p, children := tc.fixture(b)
			c := &Context{}
			for b.Loop() {
				result, _, ok := c.MatchParticle(p, children, 0)
				if ok == tc.mismatch || ok && result.Next != len(children) {
					b.Fatal("unexpected match")
				}
			}
		})
	}
}

func TestParticleScratchWork(t *testing.T) {
	for _, tc := range particleCases {
		_, p, children := tc.fixture(t)
		m := NewParticleMatcher(&Context{}, children)
		m.Work = &ParticleWork{}
		result, failure, ok := m.Run(p, 0)
		if ok == tc.mismatch || ok && result.Next != len(children) || !ok && failure.Position != tc.count {
			t.Fatalf("%s: next=%d failure=%+v", tc.name, result.Next, failure)
		}
		if m.Work.Transitions > int64(10*len(children)) {
			t.Fatalf("%s: %+v", tc.name, m.Work)
		}
		t.Logf("%s: %+v failure=%+v", tc.name, m.Work, failure)
	}
}
