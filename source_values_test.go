package musicxml

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/go-muse/musicxml/internal/xsd"
	"github.com/go-muse/musicxml/validation"
)

const sourceValuesPartwiseDoctype = `<!DOCTYPE score-partwise PUBLIC "-//Recordare//DTD MusicXML 4.0 Partwise//EN" "http://www.musicxml.org/dtds/partwise.dtd">`

// sourceValuesScore is a one-part score whose measures are given.
func sourceValuesScore(measures string) string {
	return `<score-partwise version="4.0"><part-list><score-part id="P1"><part-name>A</part-name></score-part></part-list><part id="P1">` + measures + `</part></score-partwise>`
}

func sourceValuesNote(duration string) string {
	return `<note><pitch><step>C</step><octave>4</octave></pitch><duration>` + duration + `</duration><type>quarter</type></note>`
}

func decodeSourceValues(t *testing.T, document string, lenient bool) (DecodeResult, error) {
	t.Helper()
	result, err := DecodeAssessed(context.Background(), strings.NewReader(document), DecodeAssessmentOptions{Lenient: lenient, SourceValues: true})
	if result.SourceValues == nil {
		t.Fatalf("no SourceValues: %v", err)
	}
	return result, err
}

// onlyProjection reports that err is the projection error alone, for
// rounded values.
func onlyProjection(err error, rounded int) bool {
	projection, ok := err.(*ProjectionError)
	return ok && projection.Rounded == rounded && errors.Is(err, ErrInexactProjection) && !errors.Is(err, ErrInvalidDocument)
}

// sourceValueAt returns the only value whose source path is path.
func sourceValueAt(t *testing.T, values *SourceValues, path string) *SourceValue {
	t.Helper()
	var found *SourceValue
	for i := range values.Values {
		if values.Values[i].Location.Path == path {
			if found != nil {
				t.Fatalf("two values at %s", path)
			}
			found = &values.Values[i]
		}
	}
	if found == nil {
		t.Fatalf("no value at %s; have %v", path, sourceValuePaths(values))
	}
	return found
}

func sourceValuePaths(values *SourceValues) []string {
	var paths []string
	for _, value := range values.Values {
		paths = append(paths, value.Location.Path)
	}
	return paths
}

func exactDecimal(t *testing.T, text string) validation.Decimal {
	t.Helper()
	r, ok := new(big.Rat).SetString(text)
	if !ok {
		t.Fatalf("bad decimal %q", text)
	}
	value, err := validation.NewDecimal(r)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func exactInteger(t *testing.T, text string) validation.Integer {
	t.Helper()
	n, ok := new(big.Int).SetString(text, 10)
	if !ok {
		t.Fatalf("bad integer %q", text)
	}
	value, err := validation.NewInteger(n)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// The model holds 1 and 1.00000000000000000001 as the same float64; the
// source values tell them apart, in both modes.
func TestSourceValuesTellOneFromALongDecimal(t *testing.T) {
	const path = "/score-partwise/part/measure/note/duration"
	score := func(duration string) string {
		return sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` + sourceValuesNote(duration) + `</measure>`)
	}
	read := func(duration string, lenient bool) (DecodeResult, error) {
		return decodeSourceValues(t, score(duration), lenient)
	}
	one, err := read("1", false)
	if err != nil || !one.Accepted {
		t.Fatalf("1: %v", err)
	}
	long, err := read("1.00000000000000000001", true)
	if !onlyProjection(err, 1) || long.Document == nil || !long.Accepted {
		t.Fatalf("lenient long: err=%v accepted=%v", err, long.Accepted)
	}
	if !Equal(one.Document, long.Document) {
		t.Fatal("the models should be equal: float64 holds both as 1")
	}
	a, b := sourceValueAt(t, one.SourceValues, path), sourceValueAt(t, long.SourceValues, path)
	if a.Value.State != validation.EvidenceKnown || b.Value.State != validation.EvidenceKnown {
		t.Fatalf("values not known: %+v %+v", a.Value, b.Value)
	}
	if a.Value.Value.Decimal.Equal(b.Value.Value.Decimal) {
		t.Fatal("1 and 1.00000000000000000001 read as equal")
	}
	if !b.Value.Value.Decimal.Equal(exactDecimal(t, "1.00000000000000000001")) || b.Value.Value.Decimal.String() != "1.00000000000000000001" {
		t.Fatalf("long value = %s", b.Value.Value.Decimal)
	}
	if a.Model != ModelValueExact || b.Model != ModelValueRounded {
		t.Fatalf("model states %s, %s", a.Model, b.Model)
	}
	note := long.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note
	if b.Owner != note || b.Field != "Duration" || *note.Duration != 1 {
		t.Fatalf("owner %T %p field %s, want note %p", b.Owner, b.Owner, b.Field, note)
	}
	if got := long.SourceValues.Lookup(note, "Duration"); got.Presence != SourcePresenceWritten || got.Value != b {
		t.Fatalf("Lookup = %+v", got)
	}

	// Strict loading accepts the valid source and reports the rounding of
	// the model apart: the projection error, and the model failure that line
	// 2 keeps beside a conformant source verdict.
	strict, err := read("1.00000000000000000001", false)
	if !onlyProjection(err, 1) || strict.Document == nil || !strict.Accepted || !strict.ModelLine.Satisfied() {
		t.Fatalf("strict: err=%v document=%v accepted=%v", err, strict.Document != nil, strict.Accepted)
	}
	if line := strict.SourceLine; line.Conformance != validation.ConformanceConformant || line.ModelFailures != 1 || line.BlockingProblems != 1 || line.Satisfied() {
		t.Fatalf("source line: conformance %s, model failures %d, blocking %d", line.Conformance, line.ModelFailures, line.BlockingProblems)
	}
	kept := sourceValueAt(t, strict.SourceValues, path)
	if kept.Model != ModelValueRounded || kept.Owner != strict.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note || !kept.Value.Value.Decimal.Equal(b.Value.Value.Decimal) {
		t.Fatalf("strict value %+v", kept)
	}
	// Without SourceValues no exact value comes back, so strict loading
	// rejects the document rather than return the rounded model.
	plain, err := DecodeAssessed(context.Background(), strings.NewReader(score("1.00000000000000000001")), DecodeAssessmentOptions{})
	if !errors.Is(err, ErrInvalidDocument) || errors.Is(err, ErrInexactProjection) || plain.Document != nil || plain.Accepted {
		t.Fatalf("strict without values: err=%v", err)
	}
	// The value and the representability finding name the same element.
	found := false
	for _, finding := range strict.SourceLine.Findings {
		if finding.Rule.ID == "MX40-SOURCE-REPRESENTABLE-musicxml" {
			found = true
			if finding.Subject.Node != kept.Node || finding.Location.Path != kept.Location.Path {
				t.Fatalf("finding %v %s, value %d %s", finding.Subject, finding.Location.Path, kept.Node, kept.Location.Path)
			}
		}
	}
	if !found {
		t.Fatal("no representability finding")
	}
}

// Values the field types allow but float64 or uint64 cannot hold.
func TestSourceValuesHoldWhatTheModelCannot(t *testing.T) {
	long := "123456789012345678901234567890.123456789"
	tiny := "0." + strings.Repeat("0", 400) + "1"
	result, err := decodeSourceValues(t, sourceValuesScore(`<measure number="1" width="`+long+`"><attributes><divisions>1</divisions></attributes>`+
		`<note default-x="`+tiny+`"><rest/><duration>1</duration></note></measure>`), true)
	if !onlyProjection(err, 2) || result.Document == nil {
		t.Fatal(err)
	}
	width := sourceValueAt(t, result.SourceValues, "/score-partwise/part/measure/@width")
	if width.Model != ModelValueRounded || width.Value.Value.Decimal.String() != long || width.Kind != validation.AtomicDecimal || width.Type != "Tenths" {
		t.Fatalf("width %+v %s", width, width.Value.Value.Decimal)
	}
	x := sourceValueAt(t, result.SourceValues, "/score-partwise/part/measure/note/@default-x")
	if x.Model != ModelValueRounded || !x.Value.Value.Decimal.Equal(exactDecimal(t, tiny)) {
		t.Fatalf("underflow %+v", x)
	}
	if *result.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note.DefaultX != 0 {
		t.Fatal("the model should hold the underflow as 0")
	}

	// Beyond the Go type: conversion fails, the values stay exact.
	for name, tc := range map[string]struct {
		attributes, path, want, typ string
		kind                        validation.AtomicKind
	}{
		"positiveInteger beyond uint64": {`<divisions>1</divisions><staves>18446744073709551616</staves>`, "/score-partwise/part/measure/attributes/staves", "18446744073709551616", "NonNegativeInteger", validation.AtomicInteger},
		"integer beyond int64":          {`<divisions>1</divisions><key><fifths>-9223372036854775809</fifths><mode>major</mode></key>`, "/score-partwise/part/measure/attributes/key/fifths", "-9223372036854775809", "Fifths", validation.AtomicInteger},
		"decimal beyond float64":        {`<divisions>1` + strings.Repeat("0", 400) + `</divisions>`, "/score-partwise/part/measure/attributes/divisions", "1" + strings.Repeat("0", 400), "PositiveDivisions", validation.AtomicDecimal},
	} {
		t.Run(name, func(t *testing.T) {
			for _, lenient := range []bool{false, true} {
				result, err := decodeSourceValues(t, sourceValuesScore(`<measure number="1"><attributes>`+tc.attributes+`</attributes></measure>`), lenient)
				// The source is valid; only its projection fails, and no
				// document comes back.
				var conversion *ConversionError
				if !errors.As(err, &conversion) || conversion.State != validation.ConversionUnrepresentable || result.Document != nil || result.Accepted ||
					!errors.Is(err, ErrInexactProjection) || errors.Is(err, ErrInvalidDocument) || result.SourceLine.Conformance != validation.ConformanceConformant {
					t.Fatalf("lenient=%v: err=%v", lenient, err)
				}
				value := sourceValueAt(t, result.SourceValues, tc.path)
				if value.Model != ModelValueOutOfRange || value.Owner != nil || value.ModelPath != "" || value.Kind != tc.kind || value.Type != tc.typ {
					t.Fatalf("value %+v", value)
				}
				got := value.Value.Value.Integer.String()
				if tc.kind == validation.AtomicDecimal {
					got = value.Value.Value.Decimal.String()
				}
				if got != tc.want {
					t.Fatalf("exact %s", got)
				}
				// The source line drained the document; the other values are
				// there, unconverted.
				if !result.SourceValues.Complete {
					t.Fatal("source not read to its end")
				}
			}
			// MXL loading, strict too, converts, fails, and keeps the value.
			document := sourceValuesScore(`<measure number="1"><attributes>` + tc.attributes + `</attributes></measure>`)
			for _, lenient := range []bool{false, true} {
				mxl, err := DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, document)), DecodeMXLAssessmentOptions{Lenient: lenient, SourceValues: true})
				if !errors.Is(err, ErrInexactProjection) || errors.Is(err, ErrInvalidDocument) || mxl.Package != nil || mxl.Accepted || mxl.SourceValues == nil || mxl.Conversion.State != validation.ConversionUnrepresentable {
					t.Fatalf("MXL lenient=%v: err=%v values=%v", lenient, err, mxl.SourceValues != nil)
				}
				if value := sourceValueAt(t, mxl.SourceValues, tc.path); value.Model != ModelValueOutOfRange || value.Owner != nil || len(mxl.SourceValues.RootFiles) != 1 {
					t.Fatalf("MXL value %+v", value)
				}
			}
		})
	}
}

// One field, beam@number, written, absent with the XSD default, and supplied
// by the DTD; a field with no default; what cannot be established.
func TestSourceValuesPresenceOfOneField(t *testing.T) {
	score := func(doctype, beam string) string {
		return doctype + sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>`+
			`<note><pitch><step>C</step><octave>4</octave></pitch><duration>1</duration><type>eighth</type>`+beam+`</note></measure>`)
	}
	beamOf := func(result DecodeResult) *Beam {
		return &result.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note.Beam[0]
	}
	written, err := decodeSourceValues(t, score("", `<beam number="2">begin</beam>`), true)
	if err != nil {
		t.Fatal(err)
	}
	got := written.SourceValues.Lookup(beamOf(written), "Number")
	if got.Presence != SourcePresenceWritten || got.Value == nil || got.Value.Origin != SourceValueWritten || !got.Effective.Value.Integer.Equal(exactInteger(t, "2")) {
		t.Fatalf("written: %+v", got)
	}

	schema, err := decodeSourceValues(t, score("", `<beam>begin</beam>`), true)
	if err != nil {
		t.Fatal(err)
	}
	beam := beamOf(schema)
	got = schema.SourceValues.Lookup(beam, "Number")
	if beam.Number != nil || got.Presence != SourcePresenceSchemaDefault || got.Value != nil || got.Effective.State != validation.EvidenceKnown || !got.Effective.Value.Integer.Equal(exactInteger(t, "1")) || beam.EffectiveNumber() != 1 {
		t.Fatalf("schema default: %+v, field %v", got, beam.Number)
	}

	dtd, err := decodeSourceValues(t, score(sourceValuesPartwiseDoctype, `<beam>begin</beam>`), true)
	if err != nil {
		t.Fatal(err)
	}
	beam = beamOf(dtd)
	got = dtd.SourceValues.Lookup(beam, "Number")
	if beam.Number == nil || *beam.Number != 1 || got.Presence != SourcePresenceDTDDefault || got.Value == nil || got.Value.Origin != SourceValueDTDDefault ||
		got.Value.Location.Position != nil || got.Value.Model != ModelValueExact || got.Value.Owner != beam || !got.Effective.Value.Integer.Equal(exactInteger(t, "1")) {
		t.Fatalf("DTD default: %+v, field %v", got, beam.Number)
	}
	if !dtd.SourceValues.DTDDefaultsKnown || !written.SourceValues.DTDDefaultsKnown {
		t.Fatal("DTD defaults should be known")
	}
	// The same field of a note: a written value versus no value.
	note := dtd.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note
	if got := dtd.SourceValues.Lookup(note, "DefaultX"); got.Presence != SourcePresenceAbsent || got.Effective.State != validation.EvidenceAbsent {
		t.Fatalf("absent: %+v", got)
	}
	if got := dtd.SourceValues.Lookup(note, "Duration"); got.Presence != SourcePresenceWritten {
		t.Fatalf("duration: %+v", got)
	}

	// An external subset that is not read can hold defaults.
	unread, err := decodeSourceValues(t, score(`<!DOCTYPE score-partwise SYSTEM "local.dtd">`, `<beam>begin</beam>`), true)
	if err != nil {
		t.Fatal(err)
	}
	if unread.SourceValues.DTDDefaultsKnown {
		t.Fatal("unread DTD reported as known")
	}
	if got := unread.SourceValues.Lookup(beamOf(unread), "Number"); got.Presence != SourcePresenceUnknown || got.Reason != SourceFieldDTDUnread || got.Effective.State != validation.EvidenceUnknown {
		t.Fatalf("unread DTD: %+v", got)
	}
	// An element is not defaulted by a DTD.
	if got := unread.SourceValues.Lookup(unread.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note, "DefaultX"); got.Presence != SourcePresenceUnknown {
		t.Fatalf("attribute under unread DTD: %+v", got)
	}

	// Owners and fields Lookup does not know.
	for name, tc := range map[string]struct {
		values *SourceValues
		owner  any
		field  string
		reason validation.Code
	}{
		"other document":    {written.SourceValues, beam, "Number", SourceFieldOwnerUnknown},
		"copy of the owner": {dtd.SourceValues, &Beam{}, "Number", SourceFieldOwnerUnknown},
		"string field":      {dtd.SourceValues, beam, "Value", SourceFieldNotNumeric},
		"no such field":     {dtd.SourceValues, beam, "Nope", SourceFieldNotNumeric},
		"not a model type":  {dtd.SourceValues, &struct{ Number *int }{}, "Number", SourceFieldNotNumeric},
		"nil owner":         {dtd.SourceValues, nil, "Number", SourceFieldNotNumeric},
		"nil pointer":       {dtd.SourceValues, (*Beam)(nil), "Number", SourceFieldNotNumeric},
		"nil values":        {nil, beam, "Number", SourceFieldOwnerUnknown},
	} {
		if got := tc.values.Lookup(tc.owner, tc.field); got.Presence != SourcePresenceUnknown || got.Reason != tc.reason {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// Numbers that conversion reads from text that is no XSD numeral are marked
// as substituted, not as the source's values.
func TestSourceValuesSubstitutedNumbers(t *testing.T) {
	for _, tc := range []struct{ text, model string }{{"", "0"}, {"1e3", "1000"}, {"NaN", "NaN"}, {" 2", "2"}} {
		result, err := decodeSourceValues(t, sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>`+sourceValuesNote(tc.text)+`</measure>`), true)
		if err != nil || result.Document == nil {
			t.Fatalf("%q: %v", tc.text, err)
		}
		value := sourceValueAt(t, result.SourceValues, "/score-partwise/part/measure/note/duration")
		if value.Model != ModelValueSubstituted || value.Value.State != validation.EvidenceUnknown || value.Value.Reason != SourceValueNotDecimal || value.Owner == nil {
			t.Fatalf("%q: %+v", tc.text, value)
		}
	}
	padded, err := decodeSourceValues(t, sourceValuesScore(`<measure number="1" width=" 12.5 "><attributes><divisions>1</divisions></attributes>`+sourceValuesNote("\n\t 2 \r\n")+`</measure>`), false)
	if err != nil {
		t.Fatal(err)
	}
	for path, lexical := range map[string]string{"/score-partwise/part/measure/@width": "12.5", "/score-partwise/part/measure/note/duration": "2"} {
		if value := sourceValueAt(t, padded.SourceValues, path); value.Lexical != lexical || value.Model != ModelValueExact {
			t.Fatalf("%s: %q %s", path, value.Lexical, value.Model)
		}
	}
	result, err := decodeSourceValues(t, sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions><staves></staves></attributes></measure>`), true)
	if err != nil {
		t.Fatal(err)
	}
	if value := sourceValueAt(t, result.SourceValues, "/score-partwise/part/measure/attributes/staves"); value.Model != ModelValueSubstituted || value.Value.Reason != SourceValueNotInteger {
		t.Fatalf("empty integer: %+v", value)
	}
}

// Repeated measure numbers do not confuse the link: each value has its part
// and measure places and its own model owner, in both roots.
func TestSourceValuesRepeatedMeasureNumbers(t *testing.T) {
	measure := func(number, duration string) string {
		return `<measure number="` + number + `">` + sourceValuesNote(duration) + `</measure>`
	}
	header := `<part-list><score-part id="P1"><part-name>A</part-name></score-part><score-part id="P2"><part-name>B</part-name></score-part></part-list>`
	attributes := `<attributes><divisions>1</divisions></attributes>`
	partwise := `<score-partwise version="4.0">` + header +
		`<part id="P1"><measure number="1">` + attributes + sourceValuesNote("1") + `</measure>` + measure("1", "2") + measure("1", "3") + `</part>` +
		`<part id="P2"><measure number="1">` + attributes + sourceValuesNote("4") + `</measure>` + measure("1", "5") + measure("1", "6") + `</part></score-partwise>`
	timewise := `<score-timewise version="4.0">` + header +
		`<measure number="1"><part id="P1">` + attributes + sourceValuesNote("1") + `</part><part id="P2">` + attributes + sourceValuesNote("4") + `</part></measure>` +
		`<measure number="1"><part id="P1">` + sourceValuesNote("2") + `</part><part id="P2">` + sourceValuesNote("5") + `</part></measure>` +
		`<measure number="1"><part id="P1">` + sourceValuesNote("3") + `</part><part id="P2">` + sourceValuesNote("6") + `</part></measure></score-timewise>`
	for _, document := range []string{partwise, timewise} {
		result, err := decodeSourceValues(t, document, true)
		if err != nil || result.Document == nil {
			t.Fatal(err)
		}
		seen := 0
		for i := range result.SourceValues.Values {
			value := &result.SourceValues.Values[i]
			if value.Field != "Duration" {
				continue
			}
			seen++
			want := 3*(value.Part-1) + value.Measure
			if value.Lexical != string(rune('0'+want)) {
				t.Errorf("%s: part %d measure %d has %s", value.Location.Path, value.Part, value.Measure, value.Lexical)
			}
			var note *Note
			switch root := result.Document.(type) {
			case *ScorePartwise:
				content := root.Part[value.Part-1].Measure[value.Measure-1].Content
				note = content[len(content)-1].Note
			case *ScoreTimewise:
				content := root.Measure[value.Measure-1].Part[value.Part-1].Content
				note = content[len(content)-1].Note
			}
			if value.Owner != note || float64(*note.Duration) != float64(want) {
				t.Errorf("%s: owner %p, want %p", value.Location.Path, value.Owner, note)
			}
		}
		if seen != 6 {
			t.Fatalf("%s: %d durations", result.SourceValues.Root, seen)
		}
		checkSourceValuesAgainstModel(t, result.SourceValues, result.Document)
	}
}

// checkSourceValuesAgainstModel checks every value against the model: the
// owner's field holds what Model says, Compare finds a change of that field
// at ModelPath, and every numeric field the model holds has its value.
func checkSourceValuesAgainstModel(t *testing.T, values *SourceValues, document Document) {
	t.Helper()
	checkSourceValuesAgainstModelSampled(t, values, document, -1)
}

// checkSourceValuesAgainstModelSampled checks Compare paths for at most
// perturb values (all when negative).
func checkSourceValuesAgainstModelSampled(t *testing.T, values *SourceValues, document Document, perturb int) {
	t.Helper()
	linked := 0
	for i := range values.Values {
		value := &values.Values[i]
		if value.Owner == nil {
			continue
		}
		linked++
		field := reflect.ValueOf(value.Owner).Elem().FieldByName(value.Field)
		if field.Kind() == reflect.Pointer {
			field = field.Elem()
		}
		if !field.IsValid() {
			t.Fatalf("%s: no field %s", value.Location.Path, value.Field)
		}
		if value.Model == ModelValueExact {
			held := sourceModelNumber(field)
			if value.Kind == validation.AtomicDecimal && held.Cmp(value.Value.Value.Decimal.Value()) != 0 ||
				value.Kind == validation.AtomicInteger && held.Cmp(new(big.Rat).SetInt(value.Value.Value.Integer.Value())) != 0 {
				t.Fatalf("%s: model %s, value %+v", value.Location.Path, held, value.Value)
			}
		}
		if perturb >= 0 && linked > perturb {
			continue
		}
		// Change the field in a copy: Compare names the value's model path.
		copied := cloneDocument(t, document)
		target := sourceValueOwnerIn(t, document, copied, value.Owner).FieldByName(value.Field)
		if target.Kind() == reflect.Pointer {
			target = target.Elem()
		}
		switch target.Kind() {
		case reflect.Float64, reflect.Float32:
			target.SetFloat(target.Float() + 1)
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			target.SetInt(target.Int() + 1)
		default:
			target.SetUint(target.Uint() + 1)
		}
		comparison := Compare(document, copied, CompareOptions{})
		if len(comparison.Differences) != 1 || comparison.Differences[0].PathA != value.ModelPath {
			t.Fatalf("%s: Compare %v, ModelPath %s", value.Location.Path, comparison.Differences, value.ModelPath)
		}
	}
	if held := countModelNumbers(reflect.ValueOf(document).Elem()); held != linked {
		t.Fatalf("model holds %d numbers, %d values are linked", held, linked)
	}
}

func sourceModelNumber(field reflect.Value) *big.Rat {
	switch field.Kind() {
	case reflect.Float32, reflect.Float64:
		r, _ := new(big.Rat).SetString(strconv.FormatFloat(field.Float(), 'g', -1, field.Type().Bits()))
		return r
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return new(big.Rat).SetInt64(field.Int())
	default:
		return new(big.Rat).SetInt(new(big.Int).SetUint64(field.Uint()))
	}
}

// countModelNumbers counts the non-nil numeric fields of a model value, by
// the static index.
func countModelNumbers(value reflect.Value) int {
	typ := sourceValueTypeOf(value.Type())
	if typ == nil {
		return 0
	}
	count := 0
	for _, field := range typ.fields {
		v := value.FieldByIndex(field.index)
		if v.Kind() != reflect.Pointer || !v.IsNil() {
			count++
		}
	}
	walked := map[*sourceValueType]map[int]bool{}
	for _, child := range typ.children {
		if child.child == nil {
			continue
		}
		if child.variant == nil {
			// The leaf variants of one choice share its entries.
			if walked[child.child] == nil {
				walked[child.child] = map[int]bool{}
			}
			if walked[child.child][child.position] {
				continue
			}
			walked[child.child][child.position] = true
		}
		field := value.FieldByIndex(child.index)
		items := []reflect.Value{field}
		if child.repeated {
			items = items[:0]
			for i := range field.Len() {
				items = append(items, field.Index(i))
			}
		}
		for _, item := range items {
			if child.variant != nil {
				item = item.FieldByIndex(child.variant)
			}
			if item.Kind() == reflect.Pointer {
				if item.IsNil() {
					continue
				}
				item = item.Elem()
			}
			count += countModelNumbers(item)
		}
	}
	return count
}

func cloneDocument(t *testing.T, document Document) Document {
	t.Helper()
	var encoded bytes.Buffer
	if err := Encode(&encoded, document); err != nil {
		t.Fatal(err)
	}
	copied, err := Decode(&encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !Equal(document, copied) {
		t.Fatal("copy differs")
	}
	return copied
}

// sourceValueOwnerIn finds, in copied, the struct at owner's place in
// document, by a parallel walk.
func sourceValueOwnerIn(t *testing.T, document, copied Document, owner any) reflect.Value {
	t.Helper()
	want := reflect.ValueOf(owner).Pointer()
	var found reflect.Value
	var walk func(a, b reflect.Value)
	walk = func(a, b reflect.Value) {
		if found.IsValid() {
			return
		}
		switch a.Kind() {
		case reflect.Pointer:
			if !a.IsNil() && !b.IsNil() {
				walk(a.Elem(), b.Elem())
			}
		case reflect.Struct:
			if a.CanAddr() && a.Addr().Pointer() == want && a.Type() == reflect.TypeOf(owner).Elem() {
				found = b
				return
			}
			for i := range a.NumField() {
				walk(a.Field(i), b.Field(i))
			}
		case reflect.Slice:
			for i := range min(a.Len(), b.Len()) {
				walk(a.Index(i), b.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(document), reflect.ValueOf(copied))
	if !found.IsValid() {
		t.Fatalf("owner %T not found in the document", owner)
	}
	return found
}

// The selected document of an MXL package, its rootfiles, and links that are
// classified, never fetched.
func TestSourceValuesMXLSelectedDocumentAndLinks(t *testing.T) {
	selected := sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` + sourceValuesNote("1.00000000000000000001") + `</measure>`)
	other := sourceValuesScore(`<measure number="1"><attributes><divisions>7</divisions></attributes>` + sourceValuesNote("7") + `</measure>`)
	archive := sourceValuesArchive(t, `<container><rootfiles><rootfile full-path="music/score.musicxml" media-type="application/vnd.recordare.musicxml+xml"/><rootfile full-path="other.musicxml" media-type="application/vnd.recordare.musicxml+xml"/></rootfiles></container>`,
		map[string]string{"music/score.musicxml": selected, "other.musicxml": other})
	resolver := &countingResolver{}
	result, err := DecodeMXLAssessed(context.Background(), bytes.NewReader(archive), DecodeMXLAssessmentOptions{Lenient: true, SourceValues: true, Assessment: MXLAssessmentOptions{Resolver: resolver}})
	if !onlyProjection(err, 1) || result.Package == nil || result.SourceValues == nil {
		t.Fatalf("%v", err)
	}
	values := result.SourceValues
	if values.Entry != "music/score.musicxml" || len(values.RootFiles) != 2 || values.RootFiles[0].FullPath != values.Entry || !values.Complete || values.Root != "score-partwise" {
		t.Fatalf("selection %+v", values)
	}
	duration := sourceValueAt(t, values, "/score-partwise/part/measure/note/duration")
	if duration.Model != ModelValueRounded || duration.Location.Entry != values.Entry || duration.Value.Value.Decimal.String() != "1.00000000000000000001" {
		t.Fatalf("duration %+v", duration)
	}
	if divisions := sourceValueAt(t, values, "/score-partwise/part/measure/attributes/divisions"); divisions.Lexical != "1" {
		t.Fatalf("values of another rootfile: %+v", divisions)
	}
	checkSourceValuesAgainstModel(t, values, result.Package.Document)

	opus := `<opus><title>O</title><score xlink:href="a.musicxml" xmlns:xlink="http://www.w3.org/1999/xlink"/>` +
		`<score xlink:href="b.musicxml#m2" xmlns:xlink="http://www.w3.org/1999/xlink"/>` +
		`<opus-link xlink:href="https://example.com/more.musicxml" xmlns:xlink="http://www.w3.org/1999/xlink"/>` +
		`<score xlink:href="../outside.musicxml" xmlns:xlink="http://www.w3.org/1999/xlink"/></opus>`
	opusArchive := sourceValuesArchive(t, `<container><rootfiles><rootfile full-path="opus.musicxml"/></rootfiles></container>`, map[string]string{"opus.musicxml": opus, "a.musicxml": other})
	result, err = DecodeMXLAssessed(context.Background(), bytes.NewReader(opusArchive), DecodeMXLAssessmentOptions{Lenient: true, SourceValues: true, Assessment: MXLAssessmentOptions{Resolver: resolver}})
	if err != nil || result.SourceValues == nil {
		t.Fatal(err)
	}
	links := result.SourceValues.Links
	want := []struct {
		element  string
		state    SourceLinkState
		target   string
		fragment string
	}{
		{"score", SourceLinkArchiveEntry, "a.musicxml", ""},
		{"score", SourceLinkMissing, "b.musicxml", "m2"},
		{"opus-link", SourceLinkExternal, "", ""},
		{"score", SourceLinkInvalid, "", ""},
	}
	if len(links) != len(want) {
		t.Fatalf("links %+v", links)
	}
	content := result.Package.Document.(*OpusDocument).Content
	for i, w := range want {
		link := links[i]
		if link.Element != w.element || link.State != w.state || link.Target != w.target || link.Fragment != w.fragment || link.Location.Position == nil {
			t.Errorf("link %d: %+v", i, link)
		}
		owner := any(content[i].Score)
		if w.element == "opus-link" {
			owner = content[i].OpusLink
		}
		if link.Owner != owner {
			t.Errorf("link %d owner %T", i, link.Owner)
		}
	}
	if resolver.calls != 0 {
		t.Fatalf("resolver called %d times", resolver.calls)
	}

	// The same opus as XML: relative references have no package.
	xmlResult, err := decodeSourceValues(t, opus, true)
	if err != nil {
		t.Fatal(err)
	}
	for i, state := range []SourceLinkState{SourceLinkUnresolved, SourceLinkUnresolved, SourceLinkExternal, SourceLinkUnresolved} {
		if got := xmlResult.SourceValues.Links[i]; got.State != state || got.Target != "" {
			t.Errorf("XML link %d: %+v", i, got)
		}
	}
	if xmlResult.SourceValues.Links[1].Fragment != "m2" {
		t.Errorf("fragment %+v", xmlResult.SourceValues.Links[1])
	}
}

type countingResolver struct{ calls int }

func (r *countingResolver) Resolve(context.Context, validation.ResourceRequest) (validation.ResourceResult, error) {
	r.calls++
	return validation.ResourceResult{}, errors.New("no fetching")
}

func sourceValuesArchive(t *testing.T, container string, files map[string]string) []byte {
	t.Helper()
	entries := []mxlTestEntry{{name: "META-INF/container.xml", content: []byte(container)}}
	for name, content := range files {
		entries = append(entries, mxlTestEntry{name: name, content: []byte(content)})
	}
	return makeMXLTestArchive(t, entries)
}

// The loss stays visible in every mode, after conversion and after encoding
// the model.
func TestSourceValuesLossIsNeverSilent(t *testing.T) {
	score := sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` + sourceValuesNote("1.00000000000000000001") + `</measure>`)
	const path = "/score-partwise/part/measure/note/duration"
	for _, lenient := range []bool{false, true} {
		// The rounded document comes back only with the projection error and
		// the exact value.
		xmlResult, err := decodeSourceValues(t, score, lenient)
		if !onlyProjection(err, 1) || xmlResult.Document == nil || !xmlResult.Accepted {
			t.Fatalf("XML lenient=%v: %v", lenient, err)
		}
		if value := sourceValueAt(t, xmlResult.SourceValues, path); value.Model != ModelValueRounded || value.Value.State != validation.EvidenceKnown {
			t.Fatalf("XML lenient=%v: %s", lenient, value.Model)
		}
		mxlResult, err := DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, score)), DecodeMXLAssessmentOptions{Lenient: lenient, SourceValues: true})
		if !onlyProjection(err, 1) || mxlResult.Package == nil || !mxlResult.Accepted || mxlResult.SourceValues == nil || sourceValueAt(t, mxlResult.SourceValues, path).Model != ModelValueRounded {
			t.Fatalf("MXL lenient=%v: %v", lenient, err)
		}
		if failures := mxlResult.SourceLine.Failures(); !failures.Violated || failures.Failed != 1 || !mxlResult.ModelLine.Satisfied() {
			t.Fatalf("MXL lenient=%v: line 2 should keep its model failure: %+v", lenient, failures)
		}
		// Without SourceValues strict loading rejects instead.
		if !lenient {
			if _, err := DecodeAssessed(context.Background(), strings.NewReader(score), DecodeAssessmentOptions{}); !errors.Is(err, ErrInvalidDocument) {
				t.Fatalf("XML without values: %v", err)
			}
			if plain, err := DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, score)), DecodeMXLAssessmentOptions{}); !errors.Is(err, ErrInvalidDocument) || plain.Package != nil {
				t.Fatalf("MXL without values: %v", err)
			}
		}
	}

	// Encoding writes the rounded model; reading it back is exact for what
	// was written, while the original source values keep the difference.
	result, err := decodeSourceValues(t, score, true)
	if !onlyProjection(err, 1) {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	if err := Encode(&encoded, result.Document); err != nil {
		t.Fatal(err)
	}
	again, err := decodeSourceValues(t, encoded.String(), false)
	if err != nil {
		t.Fatal(err)
	}
	before, after := sourceValueAt(t, result.SourceValues, path), sourceValueAt(t, again.SourceValues, path)
	if after.Model != ModelValueExact || after.Lexical != "1" || before.Value.Value.Decimal.Equal(after.Value.Value.Decimal) {
		t.Fatalf("after encoding: %+v, before %+v", after, before)
	}
}

// Without the option nothing changes. With it the reports, the conversion
// and the model are those of the same call without it; only a valid source
// whose numbers the model cannot hold unchanged is judged apart from that
// projection: accepted with a ProjectionError, or a bare ConversionError.
func TestSourceValuesOptionChangesOnlyTheProjectionVerdict(t *testing.T) {
	for name, document := range map[string]string{
		"exact":   sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` + sourceValuesNote("1") + `</measure>`),
		"rounded": sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` + sourceValuesNote("1.00000000000000000001") + `</measure>`),
		"beyond":  sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions><staves>18446744073709551616</staves></attributes></measure>`),
	} {
		for _, lenient := range []bool{false, true} {
			plain, plainErr := DecodeAssessed(context.Background(), strings.NewReader(document), DecodeAssessmentOptions{Lenient: lenient})
			with, withErr := DecodeAssessed(context.Background(), strings.NewReader(document), DecodeAssessmentOptions{Lenient: lenient, SourceValues: true})
			if plain.SourceValues != nil || with.SourceValues == nil {
				t.Fatal("SourceValues should come with the option only")
			}
			with.SourceValues = nil
			if !reflect.DeepEqual(plain.SourceLine, with.SourceLine) || !reflect.DeepEqual(plain.Conversion, with.Conversion) {
				t.Fatalf("%s lenient=%v: reports differ", name, lenient)
			}
			switch name {
			case "exact":
				if plainErr != nil || withErr != nil || !reflect.DeepEqual(plain, with) {
					t.Fatalf("exact lenient=%v: %v / %v", lenient, plainErr, withErr)
				}
			case "rounded":
				if !onlyProjection(withErr, 1) || with.Document == nil || !with.Accepted || !with.ModelLine.Satisfied() {
					t.Fatalf("rounded lenient=%v: %v", lenient, withErr)
				}
				if lenient {
					if plainErr != nil || plain.Accepted || !Equal(plain.Document, with.Document) || !reflect.DeepEqual(plain.ModelLine, with.ModelLine) {
						t.Fatalf("rounded lenient: %v", plainErr)
					}
				} else if !errors.Is(plainErr, ErrInvalidDocument) || errors.Is(plainErr, ErrInexactProjection) || plain.Document != nil {
					t.Fatalf("rounded strict: %v", plainErr)
				}
			case "beyond":
				for _, err := range []error{plainErr, withErr} {
					var conversion *ConversionError
					if !errors.As(err, &conversion) || !errors.Is(err, ErrInexactProjection) {
						t.Fatalf("beyond lenient=%v: %v", lenient, err)
					}
				}
				if errors.Is(withErr, ErrInvalidDocument) || errors.Is(plainErr, ErrInvalidDocument) == lenient || plain.Document != nil || with.Document != nil {
					t.Fatalf("beyond lenient=%v: %v / %v", lenient, plainErr, withErr)
				}
			}

			plainMXL, plainErr := DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, document)), DecodeMXLAssessmentOptions{Lenient: lenient})
			withMXL, withErr := DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, document)), DecodeMXLAssessmentOptions{Lenient: lenient, SourceValues: true})
			if plainMXL.SourceValues != nil || withMXL.SourceValues == nil {
				t.Fatal("MXL SourceValues should come with the option only")
			}
			if plainMXL.SourceLine.Failures().Failed != withMXL.SourceLine.Failures().Failed || plainMXL.SourceLine.Satisfied() != withMXL.SourceLine.Satisfied() {
				t.Fatalf("%s lenient=%v: MXL line 2 differs", name, lenient)
			}
			switch {
			case name == "exact":
				if plainErr != nil || withErr != nil || !reflect.DeepEqual(plainMXL.Package, withMXL.Package) || !withMXL.Accepted || !reflect.DeepEqual(plainMXL.Conversion, withMXL.Conversion) {
					t.Fatalf("MXL exact lenient=%v: %v / %v", lenient, plainErr, withErr)
				}
			case name == "rounded":
				if !onlyProjection(withErr, 1) || withMXL.Package == nil || !withMXL.Accepted {
					t.Fatalf("MXL rounded lenient=%v: %v", lenient, withErr)
				}
				if lenient {
					if plainErr != nil || plainMXL.Accepted || !reflect.DeepEqual(plainMXL.Package, withMXL.Package) {
						t.Fatalf("MXL rounded lenient: %v", plainErr)
					}
				} else if !errors.Is(plainErr, ErrInvalidDocument) || plainMXL.Package != nil {
					t.Fatalf("MXL rounded strict: %v", plainErr)
				}
			case name == "beyond":
				if !errors.Is(withErr, ErrInexactProjection) || errors.Is(withErr, ErrInvalidDocument) || withMXL.Package != nil || withMXL.Conversion.State != validation.ConversionUnrepresentable {
					t.Fatalf("MXL beyond lenient=%v: %v", lenient, withErr)
				}
				// Without the option strict MXL loading stops in line 2.
				if !lenient && (!errors.Is(plainErr, ErrInvalidDocument) || plainMXL.Conversion.State == validation.ConversionUnrepresentable) {
					t.Fatalf("MXL beyond strict: %v %q", plainErr, plainMXL.Conversion.State)
				}
			}
		}
	}
}

// The recorder's storage is charged to the call and returned afterwards.
func TestSourceValuesChargeTheCallBudget(t *testing.T) {
	var notes strings.Builder
	for range 200 {
		notes.WriteString(sourceValuesNote("1"))
	}
	document := sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` + notes.String() + `</measure>`)
	var account *validation.Account
	assessedLoadingAccountObserver = func(a *validation.Account) { account = a }
	t.Cleanup(func() { assessedLoadingAccountObserver = nil })
	peak := func(values bool, limit int64) error {
		options := DecodeAssessmentOptions{SourceValues: values}
		if limit != 0 {
			options.Assessment = &SourceOptions{Budgets: validation.Budgets{MaxBufferedBytes: limit}}
		}
		_, err := DecodeAssessed(context.Background(), strings.NewReader(document), options)
		used, usageErr := account.Usage(validation.BudgetBufferedBytes)
		if usageErr != nil || used != 0 {
			t.Fatalf("buffered bytes left charged: %d %v (err %v)", used, usageErr, err)
		}
		return err
	}
	if err := peak(true, 0); err != nil {
		t.Fatal(err)
	}
	// The smallest buffer the plain call needs is too small with the values.
	low, high := int64(1<<16), int64(64<<20)
	for low < high {
		mid := (low + high) / 2
		if peak(false, mid) == nil {
			high = mid
		} else {
			low = mid + 1
		}
	}
	err := peak(true, low)
	var resource *validation.ResourceError
	if !errors.As(err, &resource) || resource.Kind != validation.BudgetBufferedBytes {
		t.Fatalf("with values at the plain minimum %d: %v", low, err)
	}
}

// The values are caller-owned and safe to read concurrently.
func TestSourceValuesConcurrentReads(t *testing.T) {
	result, err := decodeSourceValues(t, sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>`+sourceValuesNote("3")+`</measure>`), false)
	if err != nil {
		t.Fatal(err)
	}
	note := result.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note
	done := make(chan SourceField)
	for range 8 {
		go func() { done <- result.SourceValues.Lookup(note, "Duration") }()
	}
	for range 8 {
		if got := <-done; got.Presence != SourcePresenceWritten || got.Value.Lexical != "3" {
			t.Fatalf("%+v", got)
		}
	}
}

// The static index covers the model: every numeric field of every type the
// roots reach, no numeric choice variant, and the XSD defaults table equals
// the generated Effective methods.
func TestSourceValuesIndexCoversTheModel(t *testing.T) {
	roots, err := sourceValueIndex()
	if err != nil || len(roots) != 3 {
		t.Fatalf("roots %v: %v", roots, err)
	}
	numeric, defaults, variants := 0, 0, 0
	for typ, entry := range sourceValueTypes {
		descriptor := modelDescriptors[entry.name]
		if descriptor == nil {
			continue // an entry of an ordered choice; its parent checks it
		}
		for _, field := range descriptor.Elements {
			for _, variant := range field.Variants {
				if !numericModelKind(variant.Kind) {
					continue
				}
				variants++
				entryType := sourceValueTypes[sourceValueFieldType(typ.FieldByIndex(field.Index).Type)]
				if entryType == nil || entryType.fields[variant.Name] == nil || entry.children[variant.XML.Local].leaf != entryType.fields[variant.Name] {
					t.Errorf("%s.%s: numeric variant %s is not indexed", entry.name, field.Name, variant.Name)
				}
			}
		}
		fields := append(append([]modelField{}, descriptor.Attributes...), descriptor.Elements...)
		if descriptor.Scalar != nil {
			fields = append(fields, *descriptor.Scalar)
		}
		for _, field := range fields {
			if !numericModelKind(field.Kind) || field.XML.Space != "" {
				continue
			}
			numeric++
			if entry.fields[field.Name] == nil {
				t.Errorf("%s.%s is not indexed", entry.name, field.Name)
			}
		}
		for name, field := range entry.fields {
			method, ok := reflect.PointerTo(typ).MethodByName("Effective" + name)
			if !ok || !field.attribute {
				if field.schemaDefault != "" {
					t.Errorf("%s.%s: default %s without an Effective method", entry.name, name, field.schemaDefault)
				}
				continue
			}
			defaults++
			out := method.Func.Call([]reflect.Value{reflect.New(typ)})[0]
			if got := sourceModelNumber(out).RatString(); got != field.schemaDefault {
				t.Errorf("%s.%s: Effective %s, table %q", entry.name, name, got, field.schemaDefault)
			}
		}
	}
	if numeric < 400 || variants == 0 || defaults != len(sourceValueSchemaDefaults) {
		t.Fatalf("%d numeric fields, %d defaults of %d", numeric, defaults, len(sourceValueSchemaDefaults))
	}
}

// Readers that fail stop the values where reading stopped.
func TestSourceValuesIncompleteSource(t *testing.T) {
	document := sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` + sourceValuesNote("2") + `</measure>`)
	cut := strings.Index(document, "<duration>")
	reader := io.MultiReader(strings.NewReader(document[:cut]), &failingReader{})
	result, err := DecodeAssessed(context.Background(), reader, DecodeAssessmentOptions{Lenient: true, SourceValues: true})
	if err == nil || result.SourceValues == nil || result.SourceValues.Complete || result.Document != nil {
		t.Fatalf("err=%v values=%+v", err, result.SourceValues)
	}
	values := result.SourceValues.Values
	if len(values) != 2 || values[0].Field != "Divisions" || values[1].Field != "Octave" {
		t.Fatalf("values %+v", values)
	}
	for _, value := range values {
		if value.Model != ModelValueNotConverted || value.Owner != nil || value.ModelPath != "" {
			t.Fatalf("value %+v", value)
		}
	}
}

// Input after the root element is not read as complete either.
func TestSourceValuesTrailingInput(t *testing.T) {
	document := sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes></measure>`) + `<extra/>`
	result, err := DecodeAssessed(context.Background(), strings.NewReader(document), DecodeAssessmentOptions{Lenient: true, SourceValues: true})
	if err == nil || result.SourceValues == nil || result.SourceValues.Complete || len(result.SourceValues.Values) != 1 {
		t.Fatalf("err=%v values=%+v", err, result.SourceValues)
	}
}

// A numeral's parse is admitted before it runs: the recorder needs room for
// the work on a numeral, not only for what it keeps.
func TestSourceValuesAdmitTheParse(t *testing.T) {
	numeral := "0." + strings.Repeat("7", 60000)
	record := func(limit int64) (int64, error) {
		account, err := validation.NewBudgetAccount(validation.Budgets{MaxBufferedBytes: limit})
		if err != nil {
			t.Fatal(err)
		}
		recorder, err := newSourceValueRecorder(account, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer recorder.release()
		for _, local := range []string{"score-partwise", "part"} {
			if err := recorder.observe(xml.StartElement{Name: xml.Name{Local: local}}, sourceXMLTokenMeta{}, false); err != nil {
				t.Fatal(err)
			}
		}
		before := recorder.retained
		measure := xml.StartElement{Name: xml.Name{Local: "measure"}, Attr: []xml.Attr{{Name: xml.Name{Local: "width"}, Value: numeral}}}
		err = recorder.observe(measure, sourceXMLTokenMeta{Attributes: make([]sourceXMLAttribute, 1)}, false)
		return recorder.retained - before, err
	}
	kept, err := record(1 << 40)
	if err != nil {
		t.Fatal(err)
	}
	// Room for what the value keeps, with the parent's other charges, is
	// not room for its parse.
	var resource *validation.ResourceError
	if _, err := record(kept + 4096); !errors.As(err, &resource) {
		t.Fatalf("kept %d: %v", kept, err)
	}
	if _, err := record(kept + 12*int64(len(numeral))); err != nil {
		t.Fatalf("with room for the parse: %v", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("disk failure") }

// A number in an ordered choice, key-alter, belongs to its choice entry.
func TestSourceValuesNumericChoiceEntry(t *testing.T) {
	result, err := decodeSourceValues(t, sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions><key><key-step>F</key-step><key-alter>1.00000000000000000001</key-alter><key-step>C</key-step><key-alter>-0.5</key-alter><key-accidental>sharp</key-accidental></key></attributes></measure>`), true)
	if !onlyProjection(err, 1) || result.Document == nil {
		t.Fatal(err)
	}
	key := result.Document.(*ScorePartwise).Part[0].Measure[0].Content[0].Attributes.Key[0]
	first := sourceValueAt(t, result.SourceValues, "/score-partwise/part/measure/attributes/key/key-alter")
	second := sourceValueAt(t, result.SourceValues, "/score-partwise/part/measure/attributes/key/key-alter[2]")
	if first.Owner != &key.Content[1] || first.Field != "KeyAlter" || first.Model != ModelValueRounded || second.Owner != &key.Content[3] || second.Model != ModelValueExact {
		t.Fatalf("key-alter values %+v %+v", first, second)
	}
	if got := result.SourceValues.Lookup(&key.Content[3], "KeyAlter"); got.Value != second {
		t.Fatalf("Lookup %+v", got)
	}
	if got := result.SourceValues.Lookup(&key.Content[0], "KeyAlter"); got.Presence != SourcePresenceAbsent {
		t.Fatalf("key-step entry: %+v", got)
	}
	checkSourceValuesAgainstModel(t, result.SourceValues, result.Document)

	// A text entry of a choice list takes its place: the credit-words after
	// a credit-type is the list's second entry.
	result, err = decodeSourceValues(t, `<score-partwise version="4.0"><credit page="1"><credit-type>title</credit-type><credit-words default-x="80">A</credit-words></credit><part-list><score-part id="P1"><part-name>A</part-name></score-part></part-list><part id="P1"><measure number="1"/></part></score-partwise>`, true)
	if err != nil || result.Document == nil {
		t.Fatal(err)
	}
	credit := &result.Document.(*ScorePartwise).Credit[0]
	x := sourceValueAt(t, result.SourceValues, "/score-partwise/credit/credit-words/@default-x")
	if x.Owner != credit.Content[1].CreditWords || x.Model != ModelValueExact {
		t.Fatalf("credit-words value %+v", x)
	}
	checkSourceValuesAgainstModel(t, result.SourceValues, result.Document)
}

// On the corpus: every published position points at its element or
// attribute name, every node number at the element of that ordinal, and the
// values of an accepted model are its numbers, one to one.
func TestSourceValuesCorpusInvariants(t *testing.T) {
	if raceEnabled {
		t.Skip("slow under the race detector")
	}
	var files []string
	for _, dir := range []string{"testdata/official", "testdata/corpus"} {
		if err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && (strings.HasSuffix(path, ".xml") || strings.HasSuffix(path, ".musicxml")) {
				files = append(files, path)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	stride := 1
	if testing.Short() {
		stride = 4
	}
	checked, values, positioned := 0, 0, 0
	for i := 0; i < len(files); i += stride {
		data, err := os.ReadFile(files[i])
		if err != nil {
			t.Fatal(err)
		}
		result, err := DecodeAssessed(context.Background(), bytes.NewReader(data), DecodeAssessmentOptions{Lenient: true, SourceValues: true})
		if result.SourceValues == nil {
			t.Fatalf("%s: no values: %v", files[i], err)
		}
		// Element names in document order: node n is the n-th element.
		var names []string
		decoder := xml.NewDecoder(bytes.NewReader(data))
		// Names are ASCII in every single-byte charset of the corpus.
		decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
		for {
			token, err := decoder.RawToken()
			if err != nil {
				break
			}
			if start, ok := token.(xml.StartElement); ok {
				names = append(names, start.Name.Local)
			}
		}
		plain := !bytes.HasPrefix(data, []byte{0xfe, 0xff}) && !bytes.HasPrefix(data, []byte{0xff, 0xfe})
		latin1 := bytes.Contains(bytes.ToUpper(data[:min(len(data), 100)]), []byte("ISO-8859-1"))
		for _, value := range result.SourceValues.Values {
			values++
			segments := strings.Split(value.Location.Path, "/")
			last := segments[len(segments)-1]
			element := segments[len(segments)-1]
			if value.Attribute.Local != "" {
				element = segments[len(segments)-2]
				if last != "@"+value.Attribute.Local {
					t.Fatalf("%s: path %s, attribute %s", files[i], value.Location.Path, value.Attribute.Local)
				}
			}
			element, _, _ = strings.Cut(element, "[")
			if !plain {
				continue // the plain decoder reads no UTF-16
			}
			if int(value.Node) < 1 || int(value.Node) > len(names) || names[value.Node-1] != element {
				t.Fatalf("%s: %s has node %d", files[i], value.Location.Path, value.Node)
			}
			if value.Location.Position == nil {
				if value.Origin == SourceValueWritten {
					t.Fatalf("%s: written value %s has no position", files[i], value.Location.Path)
				}
				continue
			}
			positioned++
			want := "<" + element
			if value.Attribute.Local != "" {
				want = value.Attribute.Local
			}
			position := value.Location.Position
			at := data[position.ByteOffset:]
			if !bytes.HasPrefix(at, []byte(want)) {
				t.Fatalf("%s: %s at offset %d reads %q", files[i], value.Location.Path, position.ByteOffset, at[:min(len(at), 40)])
			}
			if line, column := sourceTextCoordinates(data[:position.ByteOffset], latin1); position.Line != line || position.Column != column {
				t.Fatalf("%s: %s at %d:%d, the text has it at %d:%d", files[i], value.Location.Path, position.Line, position.Column, line, column)
			}
		}
		if err == nil && result.Document != nil {
			if !result.SourceValues.Complete {
				t.Fatalf("%s: accepted but incomplete", files[i])
			}
			checkSourceValuesAgainstModelSampled(t, result.SourceValues, result.Document, 4)
			checked++
		}
	}
	if checked < len(files)/(2*stride) || positioned == 0 {
		t.Fatalf("checked %d models of %d files, %d of %d values positioned", checked, len(files), positioned, values)
	}
}

// sourceTextCoordinates is the 1-based line and column of the character after
// prefix: CR LF, CR and LF end a line, and a column counts characters (bytes
// in a single-byte charset).
func sourceTextCoordinates(prefix []byte, singleByte bool) (int, int) {
	line, start := 1, 0
	for i := 0; i < len(prefix); i++ {
		switch prefix[i] {
		case '\r':
			if i+1 < len(prefix) && prefix[i+1] == '\n' {
				i++
			}
			line, start = line+1, i+1
		case '\n':
			line, start = line+1, i+1
		}
	}
	if singleByte {
		return line, len(prefix) - start + 1
	}
	return line, utf8.RuneCount(prefix[start:]) + 1
}

// The values the call returns occupy no more heap than the recorder charged
// for them, on hostile sizes: long decimals and integers, each with its own
// copy, and many values.
func TestSourceValuesChargeCoversTheirHeap(t *testing.T) {
	skipInShortTier(t)
	if raceEnabled {
		t.Skip("the race detector changes the heap")
	}
	long := strings.Repeat("7", 8<<10)
	huge := strings.Repeat("9", 10000) // more than 32768 bits
	var measures strings.Builder
	for i := range 40 {
		measures.WriteString(`<measure number="1" width="` + long + "." + strconv.Itoa(i) + `"><attributes><divisions>1</divisions><staves>` + huge + `</staves></attributes>`)
		measures.WriteString(strings.Repeat(`<note default-x="1.5" default-y="2.25"><rest/><duration>1</duration></note>`, 200))
		measures.WriteString(`</measure>`)
	}
	documents := map[string]string{
		"long values": sourceValuesScore(measures.String()),
		"many values": sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` + strings.Repeat(`<note default-x="1.5" default-y="2.25"><rest/><duration>1</duration></note>`, 20000) + `</measure>`),
	}
	var charged int64
	sourceValuesFinishObserver = func(c int64) { charged = c }
	t.Cleanup(func() { sourceValuesFinishObserver = nil })
	big := &SourceOptions{Budgets: validation.Budgets{MaxRuleSteps: 1 << 40, MaxBufferedBytes: 1 << 40}}
	for name, document := range documents {
		result, _ := DecodeAssessed(context.Background(), strings.NewReader(document), DecodeAssessmentOptions{Lenient: true, SourceValues: true, Assessment: big})
		if result.SourceValues == nil || len(result.SourceValues.Values) < 1000 {
			t.Fatalf("%s: values %v", name, result.SourceValues != nil)
		}
		kept, values := result.Document, result.SourceValues
		result = DecodeResult{}
		with := liveHeap()
		runtime.KeepAlive(values)
		values = nil
		without := liveHeap()
		runtime.KeepAlive(kept)
		if heap := with - without; heap > charged || heap <= 0 {
			t.Errorf("%s: the values hold %d heap bytes, %d charged", name, heap, charged)
		} else {
			t.Logf("%s: %d heap bytes, %d charged", name, heap, charged)
		}
	}
}

// An attribute of entity replacement text is written, though it has no
// position: only the DTD's defaults are DTD defaults.
func TestSourceValuesEntityAttributeIsWritten(t *testing.T) {
	document := `<!DOCTYPE score-partwise [<!ENTITY n "<note default-x='3'><rest/><duration>2</duration></note>">]>` +
		sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>&n;</measure>`)
	result, err := decodeSourceValues(t, document, true)
	if err != nil || result.Document == nil {
		t.Fatal(err)
	}
	x := sourceValueAt(t, result.SourceValues, "/score-partwise/part/measure/note/@default-x")
	if x.Origin != SourceValueWritten || x.Location.Position != nil || x.Model != ModelValueExact {
		t.Fatalf("entity attribute %+v", x)
	}
	note := result.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note
	if got := result.SourceValues.Lookup(note, "DefaultX"); got.Presence != SourcePresenceWritten || got.Value != x {
		t.Fatalf("Lookup %+v", got)
	}
}

// Elements an invalid document repeats: a later single leaf replaces the
// earlier one, and a repeated single struct merges into one struct, which
// Lookup reports as ambiguous.
func TestSourceValuesReplacedAndMergedElements(t *testing.T) {
	result, err := decodeSourceValues(t, sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>`+
		`<note><pitch><step>C</step><octave>4</octave></pitch><pitch><step>D</step><octave>5</octave></pitch><duration>1</duration><duration>3</duration></note></measure>`), true)
	if err != nil || result.Document == nil {
		t.Fatal(err)
	}
	values := result.SourceValues
	first, second := sourceValueAt(t, values, "/score-partwise/part/measure/note/duration"), sourceValueAt(t, values, "/score-partwise/part/measure/note/duration[2]")
	note := result.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note
	if first.Model != ModelValueUnlinked || first.Owner != nil || first.ModelPath != "" || second.Model != ModelValueExact || second.Owner != note || *note.Duration != 3 {
		t.Fatalf("durations %+v %+v", first, second)
	}
	if got := values.Lookup(note, "Duration"); got.Value != second {
		t.Fatalf("Lookup duration %+v", got)
	}
	for _, path := range []string{"/score-partwise/part/measure/note/pitch/octave", "/score-partwise/part/measure/note/pitch[2]/octave"} {
		if octave := sourceValueAt(t, values, path); octave.Model != ModelValueUnlinked || octave.Owner != nil {
			t.Fatalf("%s: %+v", path, octave)
		}
	}
	if got := values.Lookup(note.Pitch, "Octave"); got.Presence != SourcePresenceUnknown || got.Reason != SourceFieldAmbiguous {
		t.Fatalf("Lookup merged pitch %+v", got)
	}

	// Below a merged struct everything is merged: two sound elements make one
	// Sound whose first midi-instrument is the first sound's.
	result, err = decodeSourceValues(t, sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes><direction><direction-type><words>w</words></direction-type>`+
		`<sound><midi-instrument id="P1"><volume>10</volume></midi-instrument></sound><sound><midi-instrument id="P1"><volume>20</volume></midi-instrument></sound></direction></measure>`), true)
	if err != nil || result.Document == nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/score-partwise/part/measure/direction/sound/midi-instrument/volume", "/score-partwise/part/measure/direction/sound[2]/midi-instrument/volume"} {
		if volume := sourceValueAt(t, result.SourceValues, path); volume.Model != ModelValueUnlinked || volume.Owner != nil {
			t.Fatalf("%s: %+v", path, volume)
		}
	}
	sound := result.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Direction.Sound
	if got := result.SourceValues.Lookup(sound.Content[0].MIDIInstrument, "Volume"); got.Reason != SourceFieldAmbiguous {
		t.Fatalf("Lookup below a merged struct %+v", got)
	}
}

// A numeral longer than SourceValueMaxDigits keeps its text; its exact value
// is unknown.
func TestSourceValuesTooLong(t *testing.T) {
	numeral := "1." + strings.Repeat("1", SourceValueMaxDigits)
	big := &SourceOptions{Budgets: validation.Budgets{MaxRuleSteps: 1 << 40, MaxBufferedBytes: 1 << 40}}
	read := func(numeral string, lenient bool) (DecodeResult, error) {
		return DecodeAssessed(context.Background(), strings.NewReader(sourceValuesScore(`<measure number="1" width="`+numeral+`"><attributes><divisions>1</divisions></attributes></measure>`)), DecodeAssessmentOptions{Lenient: lenient, SourceValues: true, Assessment: big})
	}
	result, err := read(numeral, true)
	if !onlyProjection(err, 1) || result.Accepted {
		t.Fatal(err)
	}
	width := sourceValueAt(t, result.SourceValues, "/score-partwise/part/measure/@width")
	if width.Lexical != numeral || width.Value.State != validation.EvidenceUnknown || width.Value.Reason != SourceValueTooLong || width.Model != ModelValueRounded {
		t.Fatalf("width %s %+v %s", width.Value.Reason, width.Value.State, width.Model)
	}
	// Strict loading cannot return the exact value, so it rejects.
	if result, err := read(numeral, false); !errors.Is(err, ErrInvalidDocument) || result.Document != nil {
		t.Fatalf("strict: %v", err)
	}
	shorter := "1." + strings.Repeat("1", SourceValueMaxDigits-1)
	result, err = read(shorter, false)
	if !onlyProjection(err, 1) || !result.Accepted {
		t.Fatal(err)
	}
	// MXL loading likewise, after its conversion has read the values.
	readMXL := func(numeral string) (DecodeMXLResult, error) {
		archive := rawMXL(t, sourceValuesScore(`<measure number="1" width="`+numeral+`"><attributes><divisions>1</divisions></attributes></measure>`))
		return DecodeMXLAssessed(context.Background(), bytes.NewReader(archive), DecodeMXLAssessmentOptions{SourceValues: true, Assessment: MXLAssessmentOptions{Graph: MXLGraphOptions{Budgets: big.Budgets}}})
	}
	if mxl, err := readMXL(numeral); !errors.Is(err, ErrInvalidDocument) || mxl.Package != nil || mxl.Accepted || mxl.SourceValues == nil {
		t.Fatalf("MXL strict: %v", err)
	}
	if mxl, err := readMXL(shorter); !onlyProjection(err, 1) || mxl.Package == nil || !mxl.Accepted {
		t.Fatalf("MXL strict at the limit: %v", err)
	}
	if width := sourceValueAt(t, result.SourceValues, "/score-partwise/part/measure/@width"); width.Value.State != validation.EvidenceKnown {
		t.Fatalf("at the limit: %+v", width.Value)
	}
}

// MXL values after a failed conversion: links still resolve against the
// archive. The rootfiles are the values' own.
func TestSourceValuesMXLAfterFailures(t *testing.T) {
	xlink := `xmlns:xlink="http://www.w3.org/1999/xlink"`
	score := sourceValuesScore(`<measure number="1"><link xlink:href="img.png" ` + xlink + `/><link xlink:href="none.png" ` + xlink + `/><attributes><divisions>1</divisions><staves>18446744073709551616</staves></attributes></measure>`)
	archive := sourceValuesArchive(t, `<container><rootfiles><rootfile full-path="score.musicxml" media-type="application/vnd.recordare.musicxml+xml"/></rootfiles></container>`,
		map[string]string{"score.musicxml": score, "img.png": "png"})
	result, err := DecodeMXLAssessed(context.Background(), bytes.NewReader(archive), DecodeMXLAssessmentOptions{Lenient: true, SourceValues: true})
	if err == nil || result.Package != nil || result.SourceValues == nil {
		t.Fatalf("err=%v", err)
	}
	links := result.SourceValues.Links
	if len(links) != 2 || links[0].State != SourceLinkArchiveEntry || links[0].Target != "img.png" || links[1].State != SourceLinkMissing || links[1].Target != "none.png" || links[0].Owner != nil {
		t.Fatalf("links %+v", links)
	}

	ok := sourceValuesArchive(t, `<container><rootfiles><rootfile full-path="score.musicxml" media-type="application/vnd.recordare.musicxml+xml"/></rootfiles></container>`,
		map[string]string{"score.musicxml": sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes></measure>`)})
	result, err = DecodeMXLAssessed(context.Background(), bytes.NewReader(ok), DecodeMXLAssessmentOptions{SourceValues: true})
	if err != nil {
		t.Fatal(err)
	}
	*result.Package.RootFiles[0].MediaType = "edited"
	result.Package.RootFiles[0].FullPath = "edited"
	if got := result.SourceValues.RootFiles[0]; *got.MediaType != "application/vnd.recordare.musicxml+xml" || got.FullPath != "score.musicxml" {
		t.Fatalf("rootfiles shared with the package: %+v", got)
	}
}

// Lookup returns entries of Values; after the caller reorders or shortens
// them, it says so instead of returning another value.
func TestSourceValuesLookupAfterEditedValues(t *testing.T) {
	result, err := decodeSourceValues(t, sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>`+sourceValuesNote("3")+`</measure>`), false)
	if err != nil {
		t.Fatal(err)
	}
	note := result.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note
	values := result.SourceValues
	values.Values[0], values.Values[len(values.Values)-1] = values.Values[len(values.Values)-1], values.Values[0]
	if got := values.Lookup(note, "Duration"); got.Presence != SourcePresenceUnknown || got.Reason != SourceFieldValuesEdited {
		t.Fatalf("reordered: %+v", got)
	}
	values.Values = values.Values[:1]
	if got := values.Lookup(note, "Duration"); got.Reason != SourceFieldValuesEdited {
		t.Fatalf("shortened: %+v", got)
	}
}

// The names map of one parent, which grows with its distinct child names,
// is charged at least the heap it holds.
func TestSourceValuesNameMapCharge(t *testing.T) {
	skipInShortTier(t)
	if raceEnabled {
		t.Skip("the race detector changes the heap")
	}
	account, err := validation.NewBudgetAccount(validation.Budgets{MaxBufferedBytes: 1 << 40})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1000, 50000, 120000} {
		recorder, err := newSourceValueRecorder(account, "", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, local := range []string{"score-partwise", "foreign"} {
			if err := recorder.observe(xml.StartElement{Name: xml.Name{Local: local}}, sourceXMLTokenMeta{}, false); err != nil {
				t.Fatal(err)
			}
		}
		// The names are made after the baseline: the map keeps them.
		before, charged := liveHeap(), recorder.retained
		for i := range n {
			name := xml.Name{Local: "k" + strconv.Itoa(i)}
			if err := recorder.observe(xml.StartElement{Name: name}, sourceXMLTokenMeta{}, false); err != nil {
				t.Fatal(err)
			}
			if err := recorder.observe(xml.EndElement{Name: name}, sourceXMLTokenMeta{}, false); err != nil {
				t.Fatal(err)
			}
		}
		heap := liveHeap() - before
		runtime.KeepAlive(recorder)
		if charge := recorder.retained - charged; heap > charge {
			t.Errorf("%d names hold %d heap bytes, %d charged", n, heap, charge)
		}
		recorder.release()
	}
}

// Line 2 counts its representability failures once per element, however
// many of the element's values the model rounds; accepting the source needs
// SourceValues to account for each such element.
func TestSourceValuesProjectionCountsElements(t *testing.T) {
	const r1, r2 = "0.10000000000000000001", "0.20000000000000000001"
	score := sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions>` +
		`<staff-details><staff-size scaling="` + r1 + `">` + r2 + `</staff-size></staff-details></attributes>` +
		`<note default-x="` + r1 + `" default-y="1" relative-x="` + r2 + `"><rest/><duration>1</duration></note></measure>`)
	result, err := decodeSourceValues(t, score, false)
	if !onlyProjection(err, 4) || !result.Accepted || result.Document == nil {
		t.Fatalf("XML: %v", err)
	}
	if line := result.SourceLine; line.ModelFailures != 2 || line.Conformance != validation.ConformanceConformant {
		t.Fatalf("XML line 2: %d model failures", line.ModelFailures)
	}
	mxl, err := DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, score)), DecodeMXLAssessmentOptions{SourceValues: true})
	if !onlyProjection(err, 4) || !mxl.Accepted || mxl.Package == nil {
		t.Fatalf("MXL: %v", err)
	}
}

// An invalid source is rejected whatever the model rounds; the lenient mode
// returns it with the projection error.
func TestSourceValuesInvalidSourceWithRoundedValue(t *testing.T) {
	score := sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` + sourceValuesNote("1.00000000000000000001") + `<bogus/></measure>`)
	strict, err := decodeSourceValues(t, score, false)
	if !errors.Is(err, ErrInvalidDocument) || strict.Document != nil || strict.Accepted || strict.SourceLine.Conformance != validation.ConformanceViolated {
		t.Fatalf("strict: %v", err)
	}
	lenient, err := decodeSourceValues(t, score, true)
	if !onlyProjection(err, 1) || lenient.Document == nil || lenient.Accepted {
		t.Fatalf("lenient: %v", err)
	}
	mxl, err := DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, score)), DecodeMXLAssessmentOptions{SourceValues: true})
	if !errors.Is(err, ErrInvalidDocument) || mxl.Package != nil || mxl.Accepted {
		t.Fatalf("MXL strict: %v", err)
	}
	mxl, err = DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, score)), DecodeMXLAssessmentOptions{Lenient: true, SourceValues: true})
	if !onlyProjection(err, 1) || mxl.Package == nil || mxl.Accepted {
		t.Fatalf("MXL lenient: %v", err)
	}
}

// Accepting a source despite its model failures relies on line 2 having no
// model-category rule but representability, the failures SourceValues
// accounts for.
func TestSourceValuesLineTwoModelRules(t *testing.T) {
	d, err := buildSourceLineDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, rule := range d.rules {
		if rule.Category == validation.CategoryModel {
			if !strings.HasPrefix(string(rule.Key.ID), "MX40-SOURCE-REPRESENTABLE-") {
				t.Errorf("model-category rule %s in line 2", rule.Key.ID)
			}
			found++
		}
	}
	if found == 0 {
		t.Fatal("no representability rule in line 2")
	}
	rules, _, err := semanticPackageAssessmentDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range rules {
		if rule.Rule.Category == validation.CategoryModel {
			t.Errorf("model-category package rule %s", rule.Rule.Key.ID)
		}
	}
}

// A value in an element that an invalid source merges into an earlier one is
// unlinked, yet the merged struct holds it rounded: the lenient mode reports
// it with the projection error too.
func TestSourceValuesRoundedInMergedElement(t *testing.T) {
	score := sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` +
		`<direction><direction-type><words>x</words></direction-type><sound/><sound tempo="1.00000000000000000001"/></direction></measure>`)
	result, err := decodeSourceValues(t, score, true)
	if !onlyProjection(err, 1) || result.Document == nil || result.Accepted {
		t.Fatalf("XML: %v", err)
	}
	if value := sourceValueAt(t, result.SourceValues, "/score-partwise/part/measure/direction/sound[2]/@tempo"); value.Model != ModelValueUnlinked {
		t.Fatalf("tempo %s", value.Model)
	}
	mxl, err := DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, score)), DecodeMXLAssessmentOptions{Lenient: true, SourceValues: true})
	if !onlyProjection(err, 1) || mxl.Package == nil || mxl.Accepted {
		t.Fatalf("MXL: %v", err)
	}
	if _, err := decodeSourceValues(t, score, false); !errors.Is(err, ErrInvalidDocument) {
		t.Fatalf("strict: %v", err)
	}
}

// A too-long numeral beyond its Go type: no model, and the source rejection
// stays, in XML and MXL alike. Lenient MXL loading returns a too-long rounded
// value with the projection error.
func TestSourceValuesTooLongBeyondRange(t *testing.T) {
	big := validation.Budgets{MaxRuleSteps: 1 << 40, MaxBufferedBytes: 1 << 40}
	score := sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions><staves>` + strings.Repeat("9", SourceValueMaxDigits+5) + `</staves></attributes></measure>`)
	result, err := DecodeAssessed(context.Background(), strings.NewReader(score), DecodeAssessmentOptions{SourceValues: true, Assessment: &SourceOptions{Budgets: big}})
	if !errors.Is(err, ErrInvalidDocument) || !errors.Is(err, ErrInexactProjection) || result.Document != nil {
		t.Fatalf("XML: %v", err)
	}
	mxlOptions := MXLAssessmentOptions{Graph: MXLGraphOptions{Budgets: big}}
	mxl, err := DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, score)), DecodeMXLAssessmentOptions{SourceValues: true, Assessment: mxlOptions})
	if !errors.Is(err, ErrInvalidDocument) || !errors.Is(err, ErrInexactProjection) || mxl.Package != nil {
		t.Fatalf("MXL: %v", err)
	}
	width := sourceValuesScore(`<measure number="1" width="1.` + strings.Repeat("1", SourceValueMaxDigits) + `"><attributes><divisions>1</divisions></attributes></measure>`)
	mxl, err = DecodeMXLAssessed(context.Background(), bytes.NewReader(rawMXL(t, width)), DecodeMXLAssessmentOptions{Lenient: true, SourceValues: true, Assessment: mxlOptions})
	if !onlyProjection(err, 1) || mxl.Package == nil || mxl.Accepted {
		t.Fatalf("MXL lenient: %v", err)
	}
}

// accounts compares elements, not values, with the rule's failures, and
// needs every such value exact.
func TestSourceValuesAccountsForFailures(t *testing.T) {
	float := &sourceValueField{goType: reflect.TypeFor[float64]()}
	recorder := func(known bool, values ...struct {
		node    validation.NodeID
		lexical string
	}) *sourceValueRecorder {
		r := &sourceValueRecorder{out: &SourceValues{}}
		for _, v := range values {
			decimal, ok := xsd.ParseDecimal(v.lexical)
			if !ok {
				t.Fatalf("numeral %s", v.lexical)
			}
			value := SourceValue{Node: v.node, Kind: validation.AtomicDecimal, Value: validation.Evidence[validation.Atomic]{State: validation.EvidenceKnown}}
			if !known {
				value.Value = validation.Unknown[validation.Atomic](SourceValueTooLong)
			}
			r.out.Values = append(r.out.Values, value)
			r.records = append(r.records, sourceValueRecord{field: float, decimal: decimal, lexicalOK: true})
		}
		return r
	}
	type v = struct {
		node    validation.NodeID
		lexical string
	}
	const inexact = "0.10000000000000000001"
	r := recorder(true, v{3, inexact}, v{3, "1"}, v{3, inexact}, v{5, inexact}, v{6, "2"})
	for failures, want := range map[uint64]bool{0: false, 1: false, 2: true, 3: false} {
		if got := r.accounts(failures); got != want {
			t.Errorf("accounts(%d) = %v", failures, got)
		}
	}
	if recorder(false, v{3, inexact}).accounts(1) {
		t.Error("a too-long value accounts for a failure")
	}
}

// Only an unrepresentable conversion is an inexact projection.
func TestConversionErrorInexactProjection(t *testing.T) {
	for state, want := range map[validation.ConversionState]bool{
		validation.ConversionUnrepresentable: true,
		validation.ConversionFailed:          false,
		validation.ConversionIncomplete:      false,
	} {
		if got := errors.Is(&ConversionError{State: state}, ErrInexactProjection); got != want {
			t.Errorf("%s: %v", state, got)
		}
	}
	if errors.Is((*ConversionError)(nil), ErrInexactProjection) {
		t.Error("nil matches")
	}
}
