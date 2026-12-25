package xsd

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestParticlePositionSetAdmission(t *testing.T) {
	// Baseline work includes one duplicate add and the deterministic sort.
	// Scratch covers two endpoints, additional distinct entries and the copy.
	for _, tc := range []struct {
		ends         []int
		work, buffer int64
	}{
		{[]int{1, 0}, 53, 144},
		{[]int{3, 2, 1, 0}, 137, 224},
		{[]int{4, 3, 2, 1, 0}, 171, 264},
		{[]int{5, 4, 3, 2, 1, 0}, 205, 304},
	} {
		for _, short := range []string{"", "work", "buffer"} {
			m := &boundaryMeter{}
			r, err := NewRun(testRunSchema(t), m)
			if err != nil {
				t.Fatal(err)
			}
			r.current = context.Background()
			before := m.buffer
			m.bufferLimit = before + tc.buffer
			m.workLimit = m.work + tc.work
			if short == "work" {
				m.workLimit--
			}
			if short == "buffer" {
				m.bufferLimit--
			}
			var got []int
			func() {
				defer recoverRun(&err)
				defer r.releaseScratch()
				var set ParticlePositionSet
				for i := range tc.ends {
					set.add(i, &r.context)
				}
				set.add(1, &r.context)
				got = set.Ordered(&ParticleMatcher{Context: &r.context})
			}()
			if short == "" {
				if err != nil || !slices.Equal(got, tc.ends) || m.work != m.workLimit || m.peak != m.bufferLimit {
					t.Fatalf("ends=%v got=%v err=%v meter=%+v", tc.ends, got, err, m)
				}
			} else if !errors.Is(err, errMeterStop) || got != nil {
				t.Fatalf("%v one under %s: %v, %v", tc.ends, short, got, err)
			}
			if m.buffer != before {
				t.Fatalf("scratch retained: %d", m.buffer-before)
			}
			if err := r.Close(); err != nil || m.buffer != 0 {
				t.Fatalf("Close=%v retained=%d", err, m.buffer)
			}
		}
	}
}

func TestParticlePositionSetOwnsOrderedEndpoints(t *testing.T) {
	var set ParticlePositionSet
	m := &ParticleMatcher{Context: &Context{}}
	for _, i := range []int{2, 5, 0, 2, 4} {
		set.Add(i)
	}
	first := set.Ordered(m)
	for _, i := range []int{3, 5, 1, 0} {
		set.Add(i)
	}
	second := set.Ordered(m)
	if !slices.Equal(first, []int{5, 4, 2, 0}) || !slices.Equal(second, []int{5, 4, 3, 2, 1, 0}) {
		t.Fatalf("first=%v second=%v", first, second)
	}
}

func TestParticleScratchBind(t *testing.T) {
	for _, count := range []int{2, 5} {
		c := prefixRunSchema(t)
		u, _ := c.Root(QName{Local: "root"})
		sub := Subject{ID: 1, Name: QName{Local: "root"}, Path: "/root", TextKnown: true, AttributesComplete: true, ChildrenComplete: true}
		for i := range count {
			sub.Children = append(sub.Children, Child{ID: SubjectID(i + 2), Name: QName{Local: "child"}})
		}
		sub.Children = append(sub.Children, Child{ID: SubjectID(count + 2), Name: QName{Local: "tail"}})
		bind := func(m *boundaryMeter, ctx context.Context, want error) {
			t.Helper()
			r, err := NewRun(c, m)
			if err != nil {
				t.Fatal(err)
			}
			b, err := r.Bind(ctx, u, sub)
			if !errors.Is(err, want) || r.scratchRetained != 0 {
				t.Fatalf("Bind=%v want=%v scratch=%d", err, want, r.scratchRetained)
			}
			if err == nil {
				ws := r.Witnesses(b)
				if len(ws) != len(sub.Children) {
					t.Fatalf("witnesses=%v", ws)
				}
				for i, w := range ws {
					if w.Index != i || w.Child != sub.Children[i].ID || w.Use.Declaration() != sub.Children[i].Name {
						t.Fatalf("witness %d: %+v", i, w)
					}
				}
			}
			if err := r.Close(); err != nil || m.buffer != 0 {
				t.Fatalf("Close=%v retained=%d", err, m.buffer)
			}
		}
		ctx := context.Background()
		m := &boundaryMeter{}
		bind(m, ctx, nil)
		bind(&boundaryMeter{workLimit: m.work, bufferLimit: m.peak}, ctx, nil)
		bind(&boundaryMeter{workLimit: m.work - 1}, ctx, errMeterStop)
		bind(&boundaryMeter{bufferLimit: m.peak - 1}, ctx, errMeterStop)
		stop := &boundaryMeter{}
		bind(stop, &witnessAllocationStopContext{Context: ctx, when: func() bool { return stop.work >= m.work/2 }}, context.Canceled)
		t.Logf("%d repeated children: work=%d peak=%d", count, m.work, m.peak)
	}
}
