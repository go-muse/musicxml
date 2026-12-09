package musicxml_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/go-muse/musicxml"
)

// Reading the exact numbers of the source next to the model, which holds
// decimals as float64. The source is valid, so strict loading accepts it,
// and returns the model with a ProjectionError because one value is
// rounded; the source values say which, and what was written. A caller that
// needs the model to equal the source treats that error as a rejection.
func ExampleDecodeAssessed_sourceValues() {
	source := `<score-partwise version="4.0">` +
		`<part-list><score-part id="P1"><part-name>Piano</part-name></score-part></part-list>` +
		`<part id="P1"><measure number="1">` +
		`<attributes><divisions>1</divisions></attributes>` +
		`<note><pitch><step>C</step><octave>4</octave></pitch>` +
		`<duration>1.00000000000000000001</duration><type>quarter</type>` +
		`<beam>begin</beam></note>` +
		`</measure></part></score-partwise>`
	result, err := musicxml.DecodeAssessed(context.Background(), strings.NewReader(source),
		musicxml.DecodeAssessmentOptions{SourceValues: true})
	var projection *musicxml.ProjectionError
	if errors.As(err, &projection) {
		fmt.Println("accepted:", result.Accepted, "rounded values:", projection.Rounded)
	} else if err != nil {
		log.Fatal(err)
	}
	values := result.SourceValues
	for _, value := range values.Values {
		if value.Model != musicxml.ModelValueExact {
			fmt.Printf("%s: %s, model %s\n", value.Location.Path, value.Lexical, value.Model)
		}
	}

	// The same answers by model occurrence: no measure number needed.
	score := result.Document.(*musicxml.ScorePartwise)
	note := score.Part[0].Measure[0].Content[1].Note
	duration := values.Lookup(note, "Duration")
	fmt.Println("duration:", duration.Presence, duration.Value.Value.Value.Decimal, "model", *note.Duration)
	number := values.Lookup(&note.Beam[0], "Number")
	fmt.Println("beam number:", number.Presence, number.Effective.Value.Integer)
	// Output:
	// accepted: true rounded values: 1
	// /score-partwise/part/measure/note/duration: 1.00000000000000000001, model rounded
	// duration: written 1.00000000000000000001 model 1
	// beam number: schema-default 1
}
