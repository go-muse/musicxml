package musicxml

import (
	"context"
	"encoding/xml"
	"strings"
	"testing"

	"github.com/go-muse/musicxml/validation"
	"github.com/stretchr/testify/require"
)

const (
	processingDefault  = `<!DOCTYPE score-partwise [<!ATTLIST note attack CDATA "0.25">]>`
	processingNote     = `<note><rest/><duration>1</duration></note>`
	processingExplicit = `<note attack="0.25"><rest/><duration>1</duration></note>`
)

func processingScore(notes string) string {
	return sourceValuesScore(`<measure number="1"><attributes><divisions>1</divisions></attributes>` + notes + `</measure>`)
}

// Record what the model decoder actually reads, including repeated tokens.
type processingTokens struct {
	xml.TokenReader
	tokens []xml.Token
}

func (p *processingTokens) Token() (xml.Token, error) {
	token, err := p.TokenReader.Token()
	if err == nil {
		p.tokens = append(p.tokens, xml.CopyToken(token))
	}
	return token, err
}

type processingResult struct {
	tokens []xml.Token
	doc    Document
	values []SourceValue
}

// Fix the XML settings before choosing a validator. Both test profiles use
// grammar-only XML in InspectXML, even on inputs we process with a full DTD.
func readProcessingStream(t *testing.T, input string, full bool, profile SourceProfile) processingResult {
	t.Helper()
	ctx := t.Context()
	account := adapterAccount(t, validation.Budgets{})
	settings := sourceXMLConfig{Context: ctx, Account: account, InternalDTD: full, DTD: newSourceDTDResolver(nil), MaxDepth: defaultMaxXMLDepth}
	reader := &assessmentCountingReader{source: strings.NewReader(input)}
	var source *observingXMLSource
	var run *sourceAssessmentRun
	var err error
	if profile == "" {
		source, err = newXMLSource(reader, settings)
		require.NoError(t, err)
	} else {
		cfg := adapterSourceConfig(t, account, sourceDocumentID, "", profile.ID(), sourceBytesPrimary)
		run, err = startObservedXML(reader, settings, cfg.assessmentRunConfig, sourceObservation{})
		require.NoError(t, err)
		source = run.source
	}
	values, err := newSourceValueRecorder(account, sourceDocumentID, "")
	require.NoError(t, err)
	source.values = values
	tokens := &processingTokens{TokenReader: source.musicXMLTokens()}
	decoder := xml.NewTokenDecoder(tokens)
	doc, err := decodeProjectedDocument(decoder)
	require.NoError(t, err)
	require.NoError(t, readDocumentTail(decoder))
	require.True(t, source.eof)
	require.Equal(t, len(input), reader.bytes)
	require.False(t, reader.closed)
	if run != nil {
		report, err := run.finish(nil)
		require.NoError(t, err)
		require.True(t, report.InputComplete)
		require.Equal(t, profile.ID(), report.Profile.ID)
	} else {
		require.NoError(t, source.lexical.Close())
	}
	values.release()
	adapterClean(t, account)
	return processingResult{tokens.tokens, doc, values.out.Values}
}

func TestXMLProcessingObserverIndependence(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		full        bool
		attacks     []SourceValueOrigin
	}{
		{"omitted", processingScore(processingNote), true, nil},
		{"default", processingDefault + processingScore(processingNote), true, []SourceValueOrigin{SourceValueDTDDefault}},
		{"ignored-default", processingDefault + processingScore(processingNote), false, nil},
		{"explicit", processingDefault + processingScore(processingExplicit), false, []SourceValueOrigin{SourceValueWritten}},
		{"default-and-explicit", processingDefault + processingScore(processingNote+processingExplicit), true, []SourceValueOrigin{SourceValueDTDDefault, SourceValueWritten}},
		{"entity", `<!DOCTYPE score-partwise [<!ENTITY length "1">]>` + processingScore(strings.Replace(processingNote, ">1<", ">&length;<", 1)), true, nil},
		{"foreign", processingScore(`<x:note xmlns:x="urn:other"><duration>9</duration></x:note>` + processingNote), false, nil},
		{"unavailable", `<!DOCTYPE score-partwise SYSTEM "https://example.invalid/missing.dtd">` + processingScore(processingNote), true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := readProcessingStream(t, tc.input, tc.full, "")
			for _, profile := range []SourceProfile{ProfileSourceXSDPreview, ProfileSourceLocal} {
				require.Equal(t, want, readProcessingStream(t, tc.input, tc.full, profile))
			}
			var attacks []SourceValueOrigin
			for _, v := range want.values {
				if v.Attribute.Local != "attack" {
					continue
				}
				require.Equal(t, "0.25", v.Lexical)
				attacks = append(attacks, v.Origin)
				if v.Origin == SourceValueDTDDefault {
					require.Nil(t, v.Location.Position)
				} else {
					require.NotNil(t, v.Location.Position)
					require.Equal(t, int64(strings.Index(tc.input, `attack="`)), v.Location.Position.ByteOffset)
				}
			}
			require.Equal(t, tc.attacks, attacks)
			score := want.doc.(*ScorePartwise)
			content := score.Part[0].Measure[0].Content
			require.Len(t, content, 1+strings.Count(tc.input, "<note"))
			require.Equal(t, PositiveDivisions(1), *content[1].Note.Duration)
		})
	}
}

func TestLegacyXMLProcessing(t *testing.T) {
	for _, tc := range []struct {
		name, notes string
		explicit    bool
	}{
		{"omitted", processingNote, false},
		{"explicit", processingExplicit, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := processingDefault + processingScore(tc.notes)
			plain, err := Decode(strings.NewReader(input))
			require.NoError(t, err)
			strict, err := DecodeAssessed(t.Context(), strings.NewReader(input), DecodeAssessmentOptions{})
			require.NoError(t, err)
			require.True(t, strict.Accepted)
			attack := plain.(*ScorePartwise).Part[0].Measure[0].Content[1].Note.Attack
			if tc.explicit {
				require.NotNil(t, attack)
				require.Equal(t, Divisions(0.25), *attack)
			} else {
				require.Nil(t, attack)
			}
			attack = strict.Document.(*ScorePartwise).Part[0].Measure[0].Content[1].Note.Attack
			require.NotNil(t, attack)
			require.Equal(t, Divisions(0.25), *attack)
		})
	}
	entity := `<!DOCTYPE score-partwise [<!ENTITY length "1">]>` + processingScore(strings.Replace(processingNote, ">1<", ">&length;<", 1))
	_, err := Decode(strings.NewReader(entity))
	require.ErrorIs(t, err, ErrUnsupportedXMLFeature)
	for _, profile := range []SourceProfile{"", ProfileSourceLine, ProfileSourceInternalDTD, ProfileSourceInternalDTDLocal, ProfileSourceXSDPreview, ProfileSourceLocal} {
		r, err := InspectXML(t.Context(), strings.NewReader(entity), SourceOptions{Profile: profile})
		if profile == ProfileSourceXSDPreview || profile == ProfileSourceLocal {
			require.ErrorIs(t, err, ErrIncompleteAssessment)
			require.False(t, r.Satisfied())
		} else {
			require.NoError(t, err)
			require.True(t, r.Satisfied(), "%s: %s", profile, localFindings(r))
		}
	}
	for _, tc := range []struct {
		name, input string
		cause       error
	}{
		{"violation", processingScore(`<note bogus="x"><rest/><duration>1</duration></note>`), ErrInvalidDocument},
		{"malformed", `<score-partwise>`, ErrIncompleteAssessment},
		{"unavailable", `<!DOCTYPE score-partwise SYSTEM "missing.dtd">` + processingScore(processingNote), ErrIncompleteAssessment},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := DecodeAssessed(t.Context(), strings.NewReader(tc.input), DecodeAssessmentOptions{})
			require.ErrorIs(t, err, tc.cause)
			require.Nil(t, r.Document)
			require.False(t, r.Accepted)
			require.False(t, r.ModelLine.Requested)
			if tc.name == "malformed" {
				var syntax *xml.SyntaxError
				require.ErrorAs(t, err, &syntax)
				require.Equal(t, validation.SyntaxMalformed, r.SourceLine.Syntax)
			}
		})
	}
}

func TestXMLProcessingDetachedLimits(t *testing.T) {
	input := `<!DOCTYPE r [<!ENTITY a "1234567890">]><r><n>&a;&a;</n></r>`
	for _, tc := range []struct {
		name    string
		budgets validation.Budgets
		kind    validation.BudgetKind
	}{
		{"bytes", validation.Budgets{MaxInputBytes: 12}, validation.BudgetInputBytes},
		{"depth", validation.Budgets{MaxDepth: 1}, validation.BudgetDepth},
		{"expansion", validation.Budgets{MaxEvents: 5}, validation.BudgetEvents},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := adapterAccount(t, tc.budgets)
			s, err := newXMLSource(strings.NewReader(input), sourceXMLConfig{Context: t.Context(), Account: a, InternalDTD: true})
			require.NoError(t, err)
			for err == nil {
				_, err = s.Token()
			}
			var resource *validation.ResourceError
			require.ErrorAs(t, err, &resource)
			require.Equal(t, tc.kind, resource.Kind)
			require.NoError(t, s.lexical.Close())
			adapterClean(t, a)
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := adapterAccount(t, validation.Budgets{})
	s, err := newXMLSource(strings.NewReader(input), sourceXMLConfig{Context: ctx, Account: a, InternalDTD: true})
	require.NoError(t, err)
	_, err = s.Token()
	require.NoError(t, err)
	cancel()
	_, err = s.Token()
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, s.lexical.Close())
	adapterClean(t, a)
}
