package musicxml

import (
	"bytes"
	"testing"

	"github.com/go-muse/musicxml/validation"
)

// Use identical bytes and full XML processing across all four consumers.
func BenchmarkReadXML(b *testing.B) {
	for _, tc := range []struct {
		name            string
		capture, assess bool
	}{
		{"Decode", false, false}, {"Preserve", true, false}, {"Assess", false, true}, {"Both", true, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			data := benchmarkRead(b, "testdata/corpus/musicxml-test-suite/01a-Pitches-Pitches.xml")
			opts := XMLReadOptions{SourceValues: tc.capture}
			want := AcceptanceUnchecked
			if tc.assess {
				opts.Source = &SourceOptions{Profile: ProfileSourceLine}
				opts.Model = &ModelOptions{}
				want = AcceptanceAccepted
			}
			benchmarkValidation(b, func() {
				r, err := ReadXML(b.Context(), bytes.NewReader(data), opts)
				if err != nil || r.Document == nil || r.Conversion.State != validation.ConversionConverted || r.Acceptance != want ||
					r.Source.Requested != tc.assess || r.Model.Requested != tc.assess || tc.assess && (!r.Source.Satisfied() || !r.Model.Satisfied()) {
					b.Fatalf("ReadXML: conversion=%s acceptance=%s err=%v", r.Conversion.State, r.Acceptance, err)
				}
				checkBenchmarkValues(b, r.SourceValues, tc.capture)
			})
		})
	}
}
