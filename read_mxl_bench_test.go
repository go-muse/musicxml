package musicxml

import (
	"bytes"
	"testing"

	"github.com/go-muse/musicxml/validation"
)

// Use identical bytes and full XML processing across all four consumers.
func BenchmarkReadMXL(b *testing.B) {
	for _, tc := range []struct {
		name            string
		capture, assess bool
	}{
		{"Decode", false, false}, {"Preserve", true, false}, {"Assess", false, true}, {"Both", true, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			data := ruleStepMXL(b, benchmarkRead(b, "testdata/corpus/musicxml-test-suite/01a-Pitches-Pitches.xml"))
			opts := MXLReadOptions{SourceValues: tc.capture}
			want := AcceptanceUnchecked
			if tc.assess {
				opts.Source = &MXLGraphOptions{Profile: ProfileMXLSourceLine}
				opts.Model = &MXLGraphOptions{}
				want = AcceptanceAccepted
			}
			benchmarkValidation(b, func() {
				r, err := ReadMXL(b.Context(), bytes.NewReader(data), opts)
				if err != nil || r.Package == nil || r.Conversion.State != validation.ConversionConverted || r.Acceptance != want ||
					(r.Source != nil) != tc.assess || (r.Model != nil) != tc.assess || tc.assess && (!r.Source.Satisfied() || !r.Model.Satisfied()) {
					b.Fatalf("ReadMXL: conversion=%s acceptance=%s err=%v", r.Conversion.State, r.Acceptance, err)
				}
				checkBenchmarkValues(b, r.SourceValues, tc.capture)
			})
		})
	}
}
