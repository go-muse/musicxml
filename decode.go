package musicxml

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
)

// Decode is scenario 1, loading without validation: only the XML decoder
// (validation line 1) checks the input. The typed decoders and the Context
// and WithOptions variants belong to the same scenario.
//
// Decode reads one uncompressed MusicXML root document.
//
// Supported roots are score-partwise, score-timewise, and opus from the
// no-namespace MusicXML 4.0 schemas. Decode does not call Validate.
func Decode(reader io.Reader) (Document, error) {
	return DecodeWithOptions(reader, DecodeOptions{})
}

// DecodeWithOptions reads one uncompressed MusicXML root document using
// explicit resource limits. Zero option fields use the package defaults.
func DecodeWithOptions(
	reader io.Reader,
	options DecodeOptions,
) (Document, error) {
	return DecodeContext(context.Background(), reader, options)
}

// DecodeContext reads one uncompressed MusicXML root document like
// DecodeWithOptions and stops reading when ctx is canceled or its deadline
// passes.
//
// Cancellation is cooperative. DecodeContext checks ctx before each read from
// reader and while it parses input that is already buffered, and stops at the
// next such check after ctx is done; the returned error then matches ctx.Err()
// with errors.Is. It cannot interrupt a Read call that blocks. When reader can
// block, give it its own deadline, use context-aware I/O, or close it to make
// the pending Read return. A nil ctx is rejected with a
// *validation.ConfigurationError. Use AsScorePartwise, AsScoreTimewise or
// AsOpusDocument to narrow the result. DecodeContext does not call Validate.
func DecodeContext(
	ctx context.Context,
	reader io.Reader,
	options DecodeOptions,
) (Document, error) {
	decoder, start, err := newDocumentDecoder(ctx, reader, options)
	if err != nil {
		return nil, err
	}

	var document Document
	switch start.Name.Local {
	case "opus":
		document = &OpusDocument{}
	case "score-partwise":
		document = &ScorePartwise{}
	case "score-timewise":
		document = &ScoreTimewise{}
	default:
		return nil, &UnsupportedRootError{Name: start.Name}
	}

	if err := decodeRootElement(decoder, start, document); err != nil {
		return nil, err
	}

	return document, nil
}

// DecodeScorePartwise reads one uncompressed score-partwise document.
//
// It returns ErrUnsupportedRoot when the input contains another root type and
// does not call Validate.
func DecodeScorePartwise(reader io.Reader) (*ScorePartwise, error) {
	return DecodeScorePartwiseWithOptions(reader, DecodeOptions{})
}

// DecodeScorePartwiseWithOptions reads one uncompressed score-partwise
// document using explicit resource limits.
func DecodeScorePartwiseWithOptions(
	reader io.Reader,
	options DecodeOptions,
) (*ScorePartwise, error) {
	document := &ScorePartwise{}
	if err := decodeExpectedDocument(
		reader,
		"score-partwise",
		document,
		options,
	); err != nil {
		return nil, err
	}

	return document, nil
}

// DecodeScoreTimewise reads one uncompressed score-timewise document.
//
// It returns ErrUnsupportedRoot when the input contains another root type and
// does not call Validate.
func DecodeScoreTimewise(reader io.Reader) (*ScoreTimewise, error) {
	return DecodeScoreTimewiseWithOptions(reader, DecodeOptions{})
}

// DecodeScoreTimewiseWithOptions reads one uncompressed score-timewise
// document using explicit resource limits.
func DecodeScoreTimewiseWithOptions(
	reader io.Reader,
	options DecodeOptions,
) (*ScoreTimewise, error) {
	document := &ScoreTimewise{}
	if err := decodeExpectedDocument(
		reader,
		"score-timewise",
		document,
		options,
	); err != nil {
		return nil, err
	}

	return document, nil
}

// DecodeOpusDocument reads one uncompressed opus document.
//
// It returns ErrUnsupportedRoot when the input contains another root type and
// does not call Validate.
func DecodeOpusDocument(reader io.Reader) (*OpusDocument, error) {
	return DecodeOpusDocumentWithOptions(reader, DecodeOptions{})
}

// DecodeOpusDocumentWithOptions reads one uncompressed opus document using
// explicit resource limits.
func DecodeOpusDocumentWithOptions(
	reader io.Reader,
	options DecodeOptions,
) (*OpusDocument, error) {
	document := &OpusDocument{}
	if err := decodeExpectedDocument(
		reader,
		"opus",
		document,
		options,
	); err != nil {
		return nil, err
	}

	return document, nil
}

func decodeExpectedDocument(
	reader io.Reader,
	expectedRoot string,
	document Document,
	options DecodeOptions,
) error {
	decoder, start, err := newDocumentDecoder(
		context.Background(),
		reader,
		options,
	)
	if err != nil {
		return err
	}
	if start.Name.Local != expectedRoot {
		return &UnsupportedRootError{Name: start.Name}
	}

	return decodeRootElement(decoder, start, document)
}

func newDocumentDecoder(
	ctx context.Context,
	reader io.Reader,
	options DecodeOptions,
) (*xml.Decoder, xml.StartElement, error) {
	if nilValue(reader) {
		return nil, xml.StartElement{}, ErrNilReader
	}
	maxDepth, err := options.xmlDepth()
	if err != nil {
		return nil, xml.StartElement{}, err
	}

	// Ordinary decoding uses the grammar-only stream with a restricted
	// external subset. It owns no assessment account or DTD store.
	source, err := newXMLSource(reader, sourceXMLConfig{
		Context: ctx, MaxDepth: maxDepth, DTD: newSourceDTDResolver(options.DTD),
	})
	if err != nil {
		return nil, xml.StartElement{}, fmt.Errorf(
			"musicxml: initialize XML decoder: %w",
			err,
		)
	}

	decoder := xml.NewTokenDecoder(source.musicXMLTokens())

	start, err := readRoot(decoder)
	if err != nil {
		return nil, xml.StartElement{}, err
	}
	if start.Name.Space != "" {
		return nil, xml.StartElement{}, &UnsupportedRootError{
			Name: start.Name,
		}
	}

	return decoder, start, nil
}

func decodeRootElement(
	decoder *xml.Decoder,
	start xml.StartElement,
	document Document,
) error {
	if err := decoder.DecodeElement(document, &start); err != nil {
		return fmt.Errorf("musicxml: decode document: %w", err)
	}
	if err := readDocumentTail(decoder); err != nil {
		return err
	}

	return nil
}

func readRoot(decoder *xml.Decoder) (xml.StartElement, error) {
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return xml.StartElement{}, ErrEmptyDocument
		}
		if err != nil {
			return xml.StartElement{}, fmt.Errorf(
				"musicxml: read document root: %w",
				err,
			)
		}

		switch value := token.(type) {
		case xml.StartElement:
			return value, nil
		case xml.CharData:
			if len(bytes.Trim(value, xmlWhitespace)) == 0 {
				continue
			}
		case xml.Comment, xml.ProcInst, xml.Directive:
			continue
		}

		return xml.StartElement{}, fmt.Errorf(
			"musicxml: unexpected %T before root element",
			token,
		)
	}
}

func readDocumentTail(decoder *xml.Decoder) error {
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf(
				"musicxml: read document tail: %w",
				err,
			)
		}

		switch value := token.(type) {
		case xml.CharData:
			if len(bytes.Trim(value, xmlWhitespace)) == 0 {
				continue
			}

		case xml.Comment, xml.ProcInst:
			continue
		}

		return fmt.Errorf(
			"musicxml: unexpected %T after root element",
			token,
		)
	}
}
