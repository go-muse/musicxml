package musicxml_test

import (
	"bytes"
	"context"
	"fmt"

	"github.com/go-muse/musicxml"
)

func ExampleReadMXL() {
	var archive bytes.Buffer
	score := musicxml.NewScorePartwise(musicxml.PartDefinition{ID: "P1", Name: "Piano"})
	measure := musicxml.NewScorePartwiseMeasure("1")
	measure.AddNote(musicxml.NewRestNote(1))
	score.Part[0].Measure = append(score.Part[0].Measure, measure)
	if err := musicxml.EncodeMXL(&archive, score); err != nil {
		panic(err)
	}
	result, err := musicxml.ReadMXL(context.Background(), &archive, musicxml.MXLReadOptions{SourceValues: true})
	if result.Package == nil {
		fmt.Println(err)
		return
	}
	loaded, _ := musicxml.AsScorePartwise(result.Package.Document)
	note := loaded.Part[0].Measure[0].Content[0].Note
	value := result.SourceValues.Lookup(note, "Duration").Value
	fmt.Println(value.Location.Entry, value.Lexical, value.Owner == note)
	fmt.Println(result.Source == nil, result.Model == nil, err)
	// Output:
	// score.musicxml 1 true
	// true true <nil>
}
