package musicxml

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/go-muse/musicxml/validation"
)

// convert keeps all model and recorder reservations live across conversions.
// It reuses the retained resource bytes, without reopening selected entries.
func (r *MXLReadResult) convert(ctx context.Context, data []byte, limits mxlLimits, opts MXLReadOptions) (*sourceValueRecorder, *MXLPackage, error) {
	archive, err := openMXLData(ctx, data, limits)
	if err != nil {
		return nil, nil, err
	}
	roots, err := decodeMXLPackageRootFiles(archive.container.RootFiles.Files, archive.entries)
	if err != nil {
		return nil, nil, err
	}
	primary := roots[0].FullPath
	selected := make(map[string][]byte, len(opts.XMLResources))
	for _, entry := range opts.XMLResources {
		if entry == primary {
			return nil, nil, fmt.Errorf("%w: primary %q", ErrMXLDuplicateEntry, entry)
		}
		if archive.entries[entry] == nil {
			return nil, nil, fmt.Errorf("%w: %q", ErrMXLLinkedDocumentNotFound, entry)
		}
		selected[entry] = nil
	}
	body, err := readMXLFile(ctx, archive.documentFile, limits.documentSize)
	if err != nil {
		return nil, nil, err
	}
	first := MXLXMLResource{Entry: primary}
	values, tokens, err := archive.convertEntry(&first, body, roots, *limits.containerXML, opts.SourceValues)
	defer values.release()
	if tokens != nil {
		defer tokens.close()
	}
	r.Conversion, r.SourceValues, r.Projection = first.Conversion, first.SourceValues, first.Projection
	if err != nil {
		return nil, nil, fmt.Errorf("musicxml: primary %q: %w", primary, err)
	}
	resources, err := archive.decodeResources(ctx, limits)
	if err != nil {
		return nil, nil, err
	}
	for _, resource := range resources {
		if _, ok := selected[resource.Path]; ok {
			selected[resource.Path] = resource.Data
		}
	}
	for _, entry := range opts.XMLResources {
		extra := MXLXMLResource{Entry: entry, Conversion: validation.ConversionResult{State: validation.ConversionIncomplete}}
		body := selected[entry]
		if int64(len(body)) > limits.documentSize {
			r.Resources = append(r.Resources, extra)
			return nil, nil, fmt.Errorf("%w: XML resource %q", ErrMXLTooLarge, entry)
		}
		recorder, tokens, err := archive.convertEntry(&extra, body, roots, *limits.containerXML, opts.SourceValues)
		defer recorder.release()
		if tokens != nil {
			defer tokens.close()
		}
		r.Resources = append(r.Resources, extra)
		if err != nil {
			return nil, nil, fmt.Errorf("musicxml: entry %q: %w", entry, err)
		}
	}
	return values, &MXLPackage{Document: first.Document, RootFiles: roots, Resources: resources}, nil
}

func (a *openedMXL) convertEntry(out *MXLXMLResource, data []byte, roots []MXLRootFile, settings sourceXMLConfig, capture bool) (*sourceValueRecorder, *assessedModelTokenReader, error) {
	out.Conversion.State = validation.ConversionIncomplete
	stream, err := newXMLSource(bytes.NewReader(data), settings)
	if err != nil {
		return nil, nil, err
	}
	defer stream.lexical.Close()
	stream.countInput = true
	if capture {
		stream.values, err = newSourceValueRecorder(settings.Account, out.Entry, out.Entry)
		if err != nil {
			return stream.values, nil, err
		}
		if err = stream.values.setPackage(out.Entry, roots, a.entries); err != nil {
			return stream.values, nil, err
		}
	}
	tokens := &assessedModelTokenReader{source: stream.musicXMLTokens(), account: settings.Account, ctx: settings.Context}
	out.Document, out.Conversion.State, err = convertXMLSource(stream, tokens)
	tokens.source = nil
	values := stream.values
	if values != nil {
		var finishErr error
		out.SourceValues, finishErr = values.finish(out.Document, out.Document != nil, stream.eof && stream.failure == nil)
		if finishErr != nil {
			out.SourceValues, _ = values.finish(nil, false, false)
			err = errors.Join(err, finishErr)
		}
		values.resolveLinks()
		values.entries = nil
		if n := values.rounded(); err == nil && n > 0 {
			out.Projection = &ProjectionError{Rounded: n}
		}
	}
	return values, tokens, err
}

// An earlier selection may have been fully converted before a later entry
// failed. Keep its lexical evidence, but drop every way to reach the model.
func (r *MXLReadResult) unbind() {
	r.Projection = nil
	r.SourceValues.unbind()
	for i := range r.Resources {
		entry := &r.Resources[i]
		entry.Document, entry.Projection = nil, nil
		entry.SourceValues.unbind()
	}
}

func (v *SourceValues) unbind() {
	if v == nil {
		return
	}
	v.document, v.owners, v.fields, v.tree = nil, nil, nil, nil
	for i := range v.Values {
		v.Values[i].Owner = nil
	}
	for i := range v.Links {
		v.Links[i].Owner = nil
	}
}
