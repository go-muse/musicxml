package musicxml

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"

	"github.com/go-muse/musicxml/validation"
)

// MXLPackage is a compressed MusicXML document and its related files.
//
// The first RootFiles entry identifies Document. Resources contains every
// other regular archive file except mimetype and META-INF/container.xml.
// Resource paths and bytes are preserved; ZIP compression metadata is not.
type MXLPackage struct {
	Document  Document
	RootFiles []MXLRootFile
	Resources []MXLResource
}

// MXLRootFile describes one rootfile entry from META-INF/container.xml.
//
// The first entry must identify the package's MusicXML document. Later entries
// may identify alternate renditions such as PDF or audio files.
//
// MediaType is nil when the media-type attribute is absent, which means the
// MusicXML media type. A non-nil value is the attribute as written, after
// whitespace normalization, and is encoded even when it is empty, so a
// decoded package keeps an empty attribute distinct from an absent one and
// encodes back unchanged; assessment treats an empty value as an unresolved
// media type. As
// for other optional fields, == compares the pointers; compare values with
// reflect.DeepEqual.
type MXLRootFile struct {
	FullPath  string
	MediaType *string
}

// mediaTypeText returns a rootfile media type, or "" when it is absent.
func mediaTypeText(mediaType *string) string {
	if mediaType == nil {
		return ""
	}
	return *mediaType
}

// collapsedMediaType normalizes a present media type and keeps an absent one
// absent.
func collapsedMediaType(mediaType *string) *string {
	if mediaType == nil {
		return nil
	}
	value := collapseValidationWhitespace(*mediaType)
	return &value
}

// MXLResource is a non-primary file stored in an MXL package.
type MXLResource struct {
	Path string
	Data []byte
}

// DecodeMXLPackage is scenario 1 for a whole MXL package: loading without
// MusicXML validation.
//
// DecodeMXLPackage reads a compressed MusicXML document together with all
// related files stored in its ZIP archive.
func DecodeMXLPackage(reader io.Reader) (*MXLPackage, error) {
	return decodeMXLPackage(reader, defaultMXLLimits())
}

// DecodeMXLPackageWithOptions reads a compressed MusicXML package using
// explicit resource limits. Zero option fields use the package defaults.
func DecodeMXLPackageWithOptions(
	reader io.Reader,
	options MXLOptions,
) (*MXLPackage, error) {
	limits, err := options.limits()
	if err != nil {
		return nil, err
	}

	return decodeMXLPackage(reader, limits)
}

// DecodeMXLPackageContext reads a compressed MusicXML package like
// DecodeMXLPackageWithOptions and stops when ctx is canceled or its deadline
// passes.
//
// Cancellation is cooperative, as for DecodeContext: ctx is checked before
// each read of the archive, while each entry is expanded, while the primary
// document is decoded and before the package is returned. The returned error
// then matches ctx.Err() with errors.Is, not ErrInvalidMXL. A Read call that
// blocks cannot be interrupted; give a blocking reader its own deadline or
// close it. A nil ctx is rejected with a *validation.ConfigurationError.
func DecodeMXLPackageContext(
	ctx context.Context,
	reader io.Reader,
	options MXLOptions,
) (*MXLPackage, error) {
	limits, err := options.limits()
	if err != nil {
		return nil, err
	}

	return decodeMXLPackageContext(ctx, reader, limits)
}

// EncodeMXLPackage writes a compressed MusicXML document together with its
// related files.
//
// If RootFiles is empty, score.musicxml is used as the primary root file.
func EncodeMXLPackage(
	writer io.Writer,
	value *MXLPackage,
) error {
	if nilValue(writer) {
		return ErrNilWriter
	}
	if value == nil {
		return ErrNilMXLPackage
	}

	rootFiles, err := prepareMXLPackage(value)
	if err != nil {
		return err
	}

	documentXML, err := encodeMXLDocument(value.Document)
	if err != nil {
		return err
	}

	containerXML, err := encodeMXLContainerRootFiles(rootFiles)
	if err != nil {
		return err
	}

	archive := zip.NewWriter(writer)
	if err := writeMXLFile(
		archive,
		mxlMIMETypePath,
		zip.Store,
		[]byte(mxlMIMEType),
	); err != nil {
		return err
	}
	if err := writeMXLFile(
		archive,
		mxlContainerPath,
		zip.Deflate,
		containerXML,
	); err != nil {
		return err
	}
	if err := writeMXLFile(
		archive,
		rootFiles[0].FullPath,
		zip.Deflate,
		documentXML,
	); err != nil {
		return err
	}

	for _, resource := range value.Resources {
		if err := writeMXLFile(
			archive,
			resource.Path,
			zip.Deflate,
			resource.Data,
		); err != nil {
			return err
		}
	}

	if err := archive.Close(); err != nil {
		return fmt.Errorf("musicxml: close MXL archive: %w", err)
	}

	return nil
}

type openedMXL struct {
	archive      *zip.Reader
	entries      map[string]*zip.File
	container    mxlContainer
	rootFile     mxlRootFile
	documentFile *zip.File
}

func defaultMXLLimits() mxlLimits {
	return mxlLimits{
		archiveSize:   maxMXLArchiveSize,
		metadataSize:  maxMXLMetadataSize,
		documentSize:  maxMXLDocumentSize,
		resourceSize:  maxMXLResourceSize,
		resourcesSize: maxMXLResourcesSize,
		xmlDepth:      defaultMaxXMLDepth,
	}
}

func openMXL(
	ctx context.Context,
	reader io.Reader,
	limits mxlLimits,
) (*openedMXL, error) {
	if nilValue(reader) {
		return nil, ErrNilReader
	}
	if err := mxlContextErr(ctx); err != nil {
		return nil, err
	}

	data, err := readMXLStream(
		mxlContextReader(ctx, reader),
		limits.archiveSize,
		"archive",
	)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("musicxml: read MXL archive: %w", ctxErr)
		}
		return nil, err
	}
	if err := mxlContextErr(ctx); err != nil {
		return nil, err
	}

	return openMXLData(ctx, data, limits)
}

func openMXLData(ctx context.Context, data []byte, limits mxlLimits) (*openedMXL, error) {
	archive, err := zip.NewReader(
		bytes.NewReader(data),
		int64(len(data)),
	)
	if err != nil {
		return nil, fmt.Errorf(
			"%w: open ZIP archive: %w",
			ErrInvalidMXL,
			err,
		)
	}

	entries, err := indexMXLEntries(archive.File)
	if err != nil {
		return nil, err
	}
	if err := validateMXLMIMEType(
		ctx,
		entries[mxlMIMETypePath],
		limits.metadataSize,
	); err != nil {
		return nil, err
	}

	containerFile := entries[mxlContainerPath]
	if containerFile == nil {
		return nil, ErrMXLContainerNotFound
	}

	containerData, err := readMXLFile(
		ctx,
		containerFile,
		limits.metadataSize,
	)
	if err != nil {
		return nil, err
	}

	container, err := decodeMXLContainerContext(ctx, containerData, limits)
	if err != nil {
		return nil, err
	}
	if len(container.RootFiles.Files) == 0 {
		return nil, ErrMXLRootFileNotFound
	}

	rootFile := container.RootFiles.Files[0]
	if err := validateMXLRootFile(rootFile); err != nil {
		return nil, err
	}

	documentFile := entries[rootFile.FullPath]
	if documentFile == nil {
		return nil, fmt.Errorf(
			"%w: %q",
			ErrMXLRootFileNotFound,
			rootFile.FullPath,
		)
	}

	return &openedMXL{
		archive:      archive,
		entries:      entries,
		container:    container,
		rootFile:     rootFile,
		documentFile: documentFile,
	}, nil
}

func (a *openedMXL) decodeDocument(
	ctx context.Context,
	limits mxlLimits,
) (Document, error) {
	if err := mxlContextErr(ctx); err != nil {
		return nil, err
	}
	documentData, err := readMXLFile(
		ctx,
		a.documentFile,
		limits.documentSize,
	)
	if err != nil {
		return nil, err
	}

	var document Document
	if limits.infoset != nil {
		document, err = decodeInfosetDocument(ctx, bytes.NewReader(documentData), limits)
	} else {
		document, err = DecodeContext(
			ctx,
			bytes.NewReader(documentData),
			DecodeOptions{MaxXMLDepth: limits.xmlDepth, DTD: limits.dtd},
		)
	}
	if err != nil {
		return nil, fmt.Errorf(
			"musicxml: decode MXL root file %q: %w",
			a.rootFile.FullPath,
			err,
		)
	}

	return document, nil
}

func decodeMXLPackage(
	reader io.Reader,
	limits mxlLimits,
) (*MXLPackage, error) {
	return decodeMXLPackageContext(context.Background(), reader, limits)
}

func decodeMXLPackageContext(
	ctx context.Context,
	reader io.Reader,
	limits mxlLimits,
) (*MXLPackage, error) {
	archive, err := openMXL(ctx, reader, limits)
	if err != nil {
		return nil, err
	}
	return archive.decodePackage(ctx, limits)
}

// decodeAdmittedMXLPackage borrows the size-checked archive until conversion
// returns. Reopen the ZIP for conversion's own entry and container checks.
func decodeAdmittedMXLPackage(ctx context.Context, data []byte, limits mxlLimits) (*MXLPackage, error) {
	if err := mxlContextErr(ctx); err != nil {
		return nil, err
	}
	archive, err := openMXLData(ctx, data, limits)
	if err != nil {
		return nil, err
	}
	return archive.decodePackage(ctx, limits)
}

func (archive *openedMXL) decodePackage(ctx context.Context, limits mxlLimits) (*MXLPackage, error) {
	rootFiles, err := decodeMXLPackageRootFiles(
		archive.container.RootFiles.Files,
		archive.entries,
	)
	if err != nil {
		return nil, err
	}

	if limits.values != nil {
		if err := limits.values.setPackage(archive.rootFile.FullPath, rootFiles, archive.entries); err != nil {
			return nil, err
		}
	}
	document, err := archive.decodeDocument(ctx, limits)
	if err != nil {
		return nil, err
	}

	resources, err := archive.decodeResources(ctx, limits)
	if err != nil {
		return nil, err
	}
	// A cancellation that arrives after the last entry was expanded must not
	// turn into a successful result.
	if err := mxlContextErr(ctx); err != nil {
		return nil, err
	}

	return &MXLPackage{
		Document:  document,
		RootFiles: rootFiles,
		Resources: resources,
	}, nil
}

func decodeMXLPackageRootFiles(
	values []mxlRootFile,
	entries map[string]*zip.File,
) ([]MXLRootFile, error) {
	result := make([]MXLRootFile, len(values))
	seen := make(map[string]struct{}, len(values))

	for index, value := range values {
		if !validMXLRootFilePath(value.FullPath) {
			return nil, fmt.Errorf(
				"%w: %q",
				ErrMXLInvalidPath,
				value.FullPath,
			)
		}
		if index == 0 {
			if err := validateMXLRootFile(value); err != nil {
				return nil, err
			}
		}
		if _, ok := seen[value.FullPath]; ok {
			return nil, fmt.Errorf(
				"%w: rootfile %q",
				ErrMXLDuplicateEntry,
				value.FullPath,
			)
		}
		seen[value.FullPath] = struct{}{}

		if entries[value.FullPath] == nil {
			return nil, fmt.Errorf(
				"%w: %q",
				ErrMXLRootFileNotFound,
				value.FullPath,
			)
		}

		result[index] = MXLRootFile{
			FullPath:  value.FullPath,
			MediaType: value.MediaType,
		}
	}

	return result, nil
}

func (a *openedMXL) decodeResources(
	ctx context.Context,
	limits mxlLimits,
) ([]MXLResource, error) {
	var result []MXLResource
	var total int64

	for _, file := range a.archive.File {
		if err := mxlContextErr(ctx); err != nil {
			return nil, err
		}
		if file.FileInfo().IsDir() ||
			file.Name == mxlMIMETypePath ||
			file.Name == mxlContainerPath ||
			file.Name == a.rootFile.FullPath {
			continue
		}

		remaining := limits.resourcesSize - total
		if remaining < 0 ||
			file.UncompressedSize64 > uint64(remaining) {
			return nil, fmt.Errorf(
				"%w: resources exceed %d bytes",
				ErrMXLTooLarge,
				limits.resourcesSize,
			)
		}

		data, err := readMXLFile(ctx, file, limits.resourceSize)
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > remaining {
			return nil, fmt.Errorf(
				"%w: resources exceed %d bytes",
				ErrMXLTooLarge,
				limits.resourcesSize,
			)
		}
		total += int64(len(data))

		result = append(result, MXLResource{
			Path: file.Name,
			Data: data,
		})
	}

	return result, nil
}

func prepareMXLPackage(
	value *MXLPackage,
) ([]mxlRootFile, error) {
	rootFiles := make([]mxlRootFile, len(value.RootFiles))
	if len(rootFiles) == 0 {
		rootFiles = []mxlRootFile{
			{
				FullPath:  mxlRootFilePath,
				MediaType: Ptr(musicXMLMIMEType),
			},
		}
	} else {
		for index, rootFile := range value.RootFiles {
			// Check before whitespace normalization, which replaces invalid
			// UTF-8 while iterating runes.
			if !validXMLText(rootFile.FullPath) {
				return nil, fmt.Errorf("%w: %q", ErrMXLInvalidPath, rootFile.FullPath)
			}
			if !validXMLText(mediaTypeText(rootFile.MediaType)) {
				return nil, fmt.Errorf(
					"%w: rootfile %q media type cannot be represented as XML 1.0 text",
					ErrMXLInvalidContainer,
					rootFile.FullPath,
				)
			}
			rootFiles[index] = mxlRootFile{
				FullPath:  collapseValidationWhitespace(rootFile.FullPath),
				MediaType: collapsedMediaType(rootFile.MediaType),
			}
		}
	}

	available := map[string]struct{}{
		rootFiles[0].FullPath: {},
	}
	seenEntries := map[string]struct{}{
		mxlMIMETypePath:       {},
		mxlContainerPath:      {},
		rootFiles[0].FullPath: {},
	}

	for _, resource := range value.Resources {
		if !validMXLContentPath(resource.Path) {
			return nil, fmt.Errorf(
				"%w: %q",
				ErrMXLInvalidPath,
				resource.Path,
			)
		}
		if _, ok := seenEntries[resource.Path]; ok {
			return nil, fmt.Errorf(
				"%w: %q",
				ErrMXLDuplicateEntry,
				resource.Path,
			)
		}

		seenEntries[resource.Path] = struct{}{}
		available[resource.Path] = struct{}{}
	}

	seenRootFiles := make(map[string]struct{}, len(rootFiles))
	for index, rootFile := range rootFiles {
		if !validMXLRootFilePath(rootFile.FullPath) {
			return nil, fmt.Errorf(
				"%w: %q",
				ErrMXLInvalidPath,
				rootFile.FullPath,
			)
		}
		if index == 0 {
			if err := validateMXLRootFile(rootFile); err != nil {
				return nil, err
			}
		}
		if _, ok := seenRootFiles[rootFile.FullPath]; ok {
			return nil, fmt.Errorf(
				"%w: rootfile %q",
				ErrMXLDuplicateEntry,
				rootFile.FullPath,
			)
		}
		seenRootFiles[rootFile.FullPath] = struct{}{}

		if _, ok := available[rootFile.FullPath]; !ok {
			return nil, fmt.Errorf(
				"%w: %q",
				ErrMXLRootFileNotFound,
				rootFile.FullPath,
			)
		}
	}

	return rootFiles, nil
}

func validMXLContentPath(value string) bool {
	return value != mxlMIMETypePath &&
		value != mxlContainerPath &&
		validMXLPath(value, false)
}

// Root-file paths are also stored as XML attributes. encoding/xml replaces
// forbidden XML characters with U+FFFD, which would break the reference to the
// literal ZIP entry name. Ordinary resource names are not XML metadata.
func validMXLRootFilePath(value string) bool {
	return validMXLContentPath(value) && validXMLText(value)
}

// mxlContextErr reports a nil or finished decode context. Context-free
// decoders pass context.Background, which never reports an error here.
func mxlContextErr(ctx context.Context) error {
	if ctx == nil {
		return &validation.ConfigurationError{
			Field:  "context",
			Reason: "must not be nil",
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("musicxml: decode MXL: %w", err)
	}

	return nil
}

// mxlContextReader stops an archive read once ctx is done. Contexts that can
// never be canceled keep the original reader.
func mxlContextReader(ctx context.Context, reader io.Reader) io.Reader {
	if ctx.Done() == nil {
		return reader
	}

	return contextReader{ctx: ctx, reader: reader}
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}

	return r.reader.Read(p)
}

// decodeInfosetDocument decodes a root document from its full DTD infoset,
// with the token reader that strict loading assesses: DTD default and fixed
// attributes are supplied, internal-subset entities expand and the external
// subset comes from the bundled or caller DTDs. Its work is charged to
// limits.infoset.
func decodeInfosetDocument(ctx context.Context, reader io.Reader, limits mxlLimits) (document Document, err error) {
	maxDepth, err := DecodeOptions{MaxXMLDepth: limits.xmlDepth}.xmlDepth()
	if err != nil {
		return nil, err
	}
	// The archive bytes are already charged as input, as for the source stage.
	lexical, err := newSourceXMLTokenReader(reader, sourceXMLConfig{Context: ctx, Account: limits.infoset, MaxDepth: maxDepth, ByteOwner: sourceBytesAccounted, InternalDTD: true, DTD: newSourceDTDResolver(limits.dtd)})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, lexical.Close()) }()
	var source xmlTokenSource = xml.NewTokenDecoder(lexical)
	if limits.values != nil {
		source = &sourceValueTap{source: xml.NewTokenDecoder(lexical), lexical: lexical, values: limits.values}
	}
	projected := &namespaceXMLTokenReader{source: source, allowQualifiedAttribute: musicXMLQualifiedAttribute}
	decoder := xml.NewTokenDecoder(projected)
	if document, err = decodeProjectedDocument(decoder); err != nil {
		return document, err
	}
	// Like DecodeContext, reject content after the document element.
	return document, readDocumentTail(decoder)
}
