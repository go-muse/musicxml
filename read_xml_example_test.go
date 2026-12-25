package musicxml_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/go-muse/musicxml"
)

func ExampleReadXML() {
	input := `<score-partwise version="4.0"><part-list><score-part id="P1"><part-name>A</part-name></score-part></part-list>
<part id="P1"><measure number="1"><attributes><divisions>1</divisions></attributes>
<note><rest/><duration>1.00000000000000000001</duration></note></measure></part></score-partwise>`
	r, err := musicxml.ReadXML(context.Background(), strings.NewReader(input), musicxml.XMLReadOptions{SourceValues: true})
	if r.Document == nil {
		fmt.Println(err)
		return
	}
	score, _ := musicxml.AsScorePartwise(r.Document)
	note := score.Part[0].Measure[0].Content[1].Note
	field := r.SourceValues.Lookup(note, "Duration")
	fmt.Println(field.Value.Lexical, *note.Duration, r.Projection.Rounded)
	fmt.Println(r.Source.Requested, r.Model.Requested)
	// Output:
	// 1.00000000000000000001 1 1
	// false false
}
