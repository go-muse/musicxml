package musicxml

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"math"
	"math/big"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/go-muse/musicxml/internal/xsd"
	"github.com/go-muse/musicxml/validation"
)

// The static index of numeric fields. It is built once from the generated
// model descriptors and read-only thereafter, so it needs no account.

const sourceXLinkNamespace = "http://www.w3.org/1999/xlink"

// sourceValueType is one generated struct type of the model.
type sourceValueType struct {
	typ  reflect.Type
	name string
	// attributes are its numeric unqualified attributes by name.
	attributes map[string]*sourceValueField
	// children are its child elements by name: complex ones and numeric
	// leaves. Other leaves and unknown names leave the model.
	children map[string]*sourceValueChild
	// scalar is its numeric simple content.
	scalar *sourceValueField
	// fields are the numeric fields by Go name, for Lookup.
	fields map[string]*sourceValueField
	// href is the Go index of its xlink:href field.
	href []int
}

// sourceValueField is a numeric field: an attribute, a leaf element or
// simple content.
type sourceValueField struct {
	name          string
	index         []int
	optional      bool
	attribute     bool
	kind          modelScalarKind
	goType        reflect.Type
	schemaDefault string
}

// sourceValueChild is a child element of a struct type.
type sourceValueChild struct {
	// position is the field's place in the descriptor; children of one
	// field share it.
	position int
	index    []int
	// variant is the Go index of the element's variant in an entry of an
	// ordered choice; nil for a plain field.
	variant  []int
	repeated bool
	optional bool
	name     string
	child    *sourceValueType
	leaf     *sourceValueField
}

// sourceValueSchemaDefaults are the XSD defaults of numeric attributes, the
// values of the generated Effective methods. A table rather than a method
// lookup keeps reflection away from method sets, which would keep every
// exported method in a caller's binary.
var sourceValueSchemaDefaults = map[[2]string]string{
	{"Beam", "Number"}:            "1",
	{"Glissando", "Number"}:       "1",
	{"HammerOnPullOff", "Number"}: "1",
	{"MetronomeBeam", "Number"}:   "1",
	{"OctaveShift", "Size"}:       "8",
	{"OtherNotation", "Number"}:   "1",
	{"Slide", "Number"}:           "1",
	{"Slur", "Number"}:            "1",
}

var (
	sourceValueIndexOnce sync.Once
	sourceValueRoots     map[string]*sourceValueType
	sourceValueTypes     map[reflect.Type]*sourceValueType
	sourceValueIndexErr  error
)

func sourceValueIndex() (map[string]*sourceValueType, error) {
	sourceValueIndexOnce.Do(func() {
		sourceValueTypes = make(map[reflect.Type]*sourceValueType)
		sourceValueRoots = make(map[string]*sourceValueType)
		for name, typ := range map[string]reflect.Type{"ScorePartwise": reflect.TypeFor[ScorePartwise](), "ScoreTimewise": reflect.TypeFor[ScoreTimewise](), "OpusDocument": reflect.TypeFor[OpusDocument]()} {
			descriptor := modelDescriptors[name]
			if descriptor == nil {
				sourceValueIndexErr = modelMetadataError("missing root descriptor")
				return
			}
			root, err := buildSourceValueType(typ, descriptor)
			if err != nil {
				sourceValueIndexErr = err
				return
			}
			sourceValueRoots[descriptor.Root.Local] = root
		}
	})
	return sourceValueRoots, sourceValueIndexErr
}

// sourceValueTypeOf returns the index entry of a generated struct type.
func sourceValueTypeOf(typ reflect.Type) *sourceValueType {
	if _, err := sourceValueIndex(); err != nil {
		return nil
	}
	return sourceValueTypes[typ]
}

func numericModelKind(kind modelScalarKind) bool {
	return kind == modelDecimal || kind == modelSigned || kind == modelUnsigned
}

func sourceValueFieldType(typ reflect.Type) reflect.Type {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
		typ = typ.Elem()
	}
	return typ
}

func buildSourceValueType(typ reflect.Type, descriptor *modelDescriptor) (*sourceValueType, error) {
	if known := sourceValueTypes[typ]; known != nil {
		return known, nil
	}
	if typ.Kind() != reflect.Struct {
		return nil, modelMetadataError("complex representation is not a struct")
	}
	out := &sourceValueType{typ: typ, name: descriptor.Name, attributes: map[string]*sourceValueField{}, children: map[string]*sourceValueChild{}, fields: map[string]*sourceValueField{}}
	sourceValueTypes[typ] = out
	numeric := func(field modelField, attribute bool) *sourceValueField {
		f := &sourceValueField{name: field.Name, index: field.Index, optional: field.Optional, attribute: attribute, kind: field.Kind, goType: sourceValueFieldType(typ.FieldByIndex(field.Index).Type)}
		if attribute {
			f.schemaDefault = sourceValueSchemaDefaults[[2]string{descriptor.Name, field.Name}]
		}
		out.fields[field.Name] = f
		return f
	}
	for _, field := range descriptor.Attributes {
		switch {
		case field.XML == modelName{Space: sourceXLinkNamespace, Local: "href"}:
			out.href = field.Index
		case field.XML.Space == "" && numericModelKind(field.Kind):
			out.attributes[field.XML.Local] = numeric(field, true)
		}
	}
	if descriptor.Scalar != nil && numericModelKind(descriptor.Scalar.Kind) {
		out.scalar = numeric(*descriptor.Scalar, false)
	}
	for position, field := range descriptor.Elements {
		fieldType := typ.FieldByIndex(field.Index).Type
		if len(field.Variants) == 0 {
			child := &sourceValueChild{position: position, index: field.Index, repeated: field.Repeated, optional: field.Optional, name: field.XML.Local}
			switch {
			case field.Child != "":
				nested := modelDescriptors[field.Child]
				if nested == nil {
					return nil, modelMetadataError("missing child descriptor")
				}
				var err error
				if child.child, err = buildSourceValueType(sourceValueFieldType(fieldType), nested); err != nil {
					return nil, err
				}
			case numericModelKind(field.Kind):
				child.leaf = numeric(field, false)
			default:
				continue
			}
			if out.children[field.XML.Local] == nil {
				out.children[field.XML.Local] = child
			}
			continue
		}
		entry := sourceValueFieldType(fieldType)
		// An entry of an ordered choice that can hold a number, such as
		// key-alter, owns that number: each of its leaf variants opens the
		// entry, numeric or not, so Lookup knows the entries without one.
		var entryType *sourceValueType
		for _, variant := range field.Variants {
			if variant.Child == "" && numericModelKind(variant.Kind) {
				if entryType = sourceValueTypes[entry]; entryType == nil {
					entryType = &sourceValueType{typ: entry, name: entry.Name(), attributes: map[string]*sourceValueField{}, children: map[string]*sourceValueChild{}, fields: map[string]*sourceValueField{}}
					sourceValueTypes[entry] = entryType
				}
				entryType.fields[variant.Name] = &sourceValueField{name: variant.Name, index: variant.Index, optional: true, kind: variant.Kind, goType: sourceValueFieldType(entry.FieldByIndex(variant.Index).Type)}
			}
		}
		for _, variant := range field.Variants {
			if variant.Child == "" {
				switch {
				case out.children[variant.XML.Local] != nil:
				case entryType != nil:
					out.children[variant.XML.Local] = &sourceValueChild{position: position, index: field.Index, repeated: field.Repeated, name: variant.XML.Local, child: entryType, leaf: entryType.fields[variant.Name]}
				case field.Repeated:
					// A text entry holds no number but takes its place in
					// the list.
					out.children[variant.XML.Local] = &sourceValueChild{position: position, index: field.Index, repeated: true, name: variant.XML.Local}
				}
				continue
			}
			nested := modelDescriptors[variant.Child]
			if nested == nil {
				return nil, modelMetadataError("missing child descriptor")
			}
			childType, err := buildSourceValueType(sourceValueFieldType(entry.FieldByIndex(variant.Index).Type), nested)
			if err != nil {
				return nil, err
			}
			if out.children[variant.XML.Local] == nil {
				out.children[variant.XML.Local] = &sourceValueChild{position: position, index: field.Index, variant: variant.Index, repeated: field.Repeated, name: variant.XML.Local, child: childType}
			}
		}
	}
	return out, nil
}

// sourceValueElement is one source element that a model struct holds.
type sourceValueElement struct {
	parent    int32
	typ       *sourceValueType
	child     *sourceValueChild
	slot      int
	ambiguous bool
}

// sourceValueRecord is the private side of one SourceValue.
type sourceValueRecord struct {
	element    int32
	field      *sourceValueField
	superseded bool
	decimal    xsd.Decimal
	integer    xsd.Integer
	lexicalOK  bool
}

type sourceLinkRecord struct {
	element int32
}

type sourceValueFrame struct {
	name      xml.Name
	path      string
	modelPath string
	node      validation.NodeID
	position  *validation.SourcePosition
	element   int32
	// collect is the numeric text this element holds; owner is the element
	// that holds its field.
	collect   *sourceValueField
	owner     int32
	text      []byte
	names     map[validation.QName]int
	fields    map[int]int
	modelName map[string]int
	single    map[int]int32
	leaves    map[*sourceValueField]int
	part      int
	measure   int
	retained  int64
}

// sourceValueRecorder builds SourceValues from the source token stream that
// the model decoder reads: the tokens of the source scanner with its
// metadata, before namespace projection. It types values with the model
// descriptors, the way the decoder maps them. Its storage is charged to the
// call's account until release.
type sourceValueRecorder struct {
	account    *validation.Account
	retained   int64
	documentID string
	// entries are the files of the MXL package; nil for XML.
	entries map[string]bool
	out     *SourceValues
	tree    []sourceValueElement
	records []sourceValueRecord
	links   []sourceLinkRecord
	stack   []*sourceValueFrame
	next    validation.NodeID
	ended   bool
}

func newSourceValueRecorder(account *validation.Account, documentID, entry string) (*sourceValueRecorder, error) {
	if _, err := sourceValueIndex(); err != nil {
		return nil, err
	}
	r := &sourceValueRecorder{account: account, documentID: documentID, out: &SourceValues{Entry: entry, DTDDefaultsKnown: true}}
	return r, r.charge(1024)
}

func (r *sourceValueRecorder) charge(size int64) error {
	if err := r.account.Charge(validation.BudgetBufferedBytes, size); err != nil {
		return err
	}
	r.retained += size
	return nil
}

func (r *sourceValueRecorder) uncharge(size int64) {
	_ = r.account.Release(validation.BudgetBufferedBytes, size)
	r.retained -= size
}

// sourceValuesGrow makes room for one more entry of s. Its array is charged
// by capacity: a new array before it is made, the old one after the copy.
func sourceValuesGrow[T any](r *sourceValueRecorder, s []T) ([]T, error) {
	if len(s) < cap(s) {
		return s, nil
	}
	size := int64(reflect.TypeFor[T]().Size())
	capacity := max(2*cap(s), 16)
	if err := r.charge(int64(capacity) * size); err != nil {
		// Keep the admitted prefix and its parallel binding records aligned
		// when growth is refused. The caller still finalizes partial evidence.
		return s, err
	}
	next := make([]T, len(s), capacity)
	copy(next, s)
	r.uncharge(int64(cap(s)) * size)
	return next, nil
}

// setPackage records the MXL package the selected document comes from: its
// path, the rootfiles, copied, and the archive's files, which links resolve
// against.
func (r *sourceValueRecorder) setPackage(entry string, rootFiles []MXLRootFile, files map[string]*zip.File) error {
	size := int64(128 + len(entry) + 96*len(files))
	for _, rootFile := range rootFiles {
		size += int64(96 + len(rootFile.FullPath))
	}
	if err := r.charge(size); err != nil {
		return err
	}
	r.out.Entry = entry
	r.out.RootFiles = make([]MXLRootFile, len(rootFiles))
	for i, rootFile := range rootFiles {
		r.out.RootFiles[i].FullPath = rootFile.FullPath
		if rootFile.MediaType != nil {
			mediaType := *rootFile.MediaType
			r.out.RootFiles[i].MediaType = &mediaType
		}
	}
	// A directory entry never matches: a reference to a directory is
	// invalid before entries are consulted.
	r.entries = make(map[string]bool, len(files))
	for name := range files {
		r.entries[name] = true
	}
	return nil
}

// release returns every charge. The caller keeps the values.
func (r *sourceValueRecorder) release() {
	if r == nil {
		return
	}
	_ = r.account.Release(validation.BudgetBufferedBytes, r.retained)
	r.retained = 0
	r.stack = nil
}

func (r *sourceValueRecorder) location(path string, position *validation.SourcePosition) validation.Location {
	return validation.Location{Target: validation.TargetSource, DocumentID: r.documentID, Entry: r.out.Entry, Path: path, Position: position}
}

func sourceValuePosition(position sourceXMLPosition, origin *sourceXMLOrigin) *validation.SourcePosition {
	if origin != nil && (!origin.PhysicalAvailable || !origin.Specified) {
		return nil
	}
	return &validation.SourcePosition{ByteOffset: position.ByteOffset, Line: position.Line, Column: position.Column, CoordinateSpace: validation.CoordinateSpaceOriginalBytes}
}

// observe records one token. meta is the scanner's metadata of that token.
func (r *sourceValueRecorder) observe(token xml.Token, meta sourceXMLTokenMeta, dtdUnsupported bool) error {
	if r == nil {
		return nil
	}
	switch value := token.(type) {
	case xml.StartElement:
		if r.next == 0 && dtdUnsupported {
			r.out.DTDDefaultsKnown = false
		}
		return r.open(value, meta)
	case xml.CharData:
		if len(r.stack) == 0 {
			return nil
		}
		frame := r.stack[len(r.stack)-1]
		if frame.collect == nil {
			return nil
		}
		size := int64(len(frame.text) + len(value))
		if err := r.account.Check(validation.BudgetScalarBytes, size); err != nil {
			return err
		}
		if len(frame.text)+len(value) > cap(frame.text) {
			capacity := max(2*cap(frame.text), len(frame.text)+len(value), 32)
			if err := r.chargeFrame(frame, int64(capacity)); err != nil {
				return err
			}
			next := make([]byte, len(frame.text), capacity)
			copy(next, frame.text)
			old := int64(cap(frame.text))
			frame.text = next
			r.uncharge(old)
			frame.retained -= old
		}
		frame.text = append(frame.text, value...)
	case xml.EndElement:
		if len(r.stack) == 0 {
			return nil
		}
		frame := r.stack[len(r.stack)-1]
		if frame.collect != nil {
			if err := r.value(frame.owner, frame.collect, "", frame.text, SourceValueWritten, frame.path, frame.position, frame.node, validation.QName{}, frame.modelPath); err != nil {
				return err
			}
			if len(r.stack) > 1 && frame.element < 0 {
				parent := r.stack[len(r.stack)-2]
				if parent.leaves == nil {
					if err := r.chargeFrame(parent, 128); err != nil {
						return err
					}
					parent.leaves = map[*sourceValueField]int{}
				}
				parent.leaves[frame.collect] = len(r.records) - 1
			}
		}
		r.stack = r.stack[:len(r.stack)-1]
		r.uncharge(frame.retained)
		if len(r.stack) == 0 {
			r.ended = true
		}
	}
	return nil
}

func (r *sourceValueRecorder) open(value xml.StartElement, meta sourceXMLTokenMeta) error {
	r.next++
	name := validation.QName{Space: value.Name.Space, Local: value.Name.Local}
	frame := &sourceValueFrame{name: value.Name, node: r.next, element: -1, owner: -1, position: sourceValuePosition(meta.Span.Start, meta.Origin)}
	if len(r.stack) == 0 {
		r.out.Root = value.Name.Local
		frame.path = "/" + sourceDisplayName(name)
		roots, _ := sourceValueIndex()
		if typ := roots[name.Local]; typ != nil && name.Space == "" {
			var err error
			if r.tree, err = sourceValuesGrow(r, r.tree); err != nil {
				return err
			}
			r.tree = append(r.tree, sourceValueElement{parent: -1, typ: typ, slot: -1})
			frame.element = int32(len(r.tree) - 1)
			frame.modelPath = "/" + name.Local
		}
	} else {
		parent := r.stack[len(r.stack)-1]
		if parent.names == nil {
			if err := r.chargeFrame(parent, 128); err != nil {
				return err
			}
			parent.names = map[validation.QName]int{}
		}
		if _, seen := parent.names[name]; !seen {
			// A map slot of a QName key, with growth, and the token's name
			// strings, which the key keeps.
			if err := r.chargeFrame(parent, int64(160+2*(len(name.Space)+len(name.Local)))); err != nil {
				return err
			}
		}
		parent.names[name]++
		count := parent.names[name]
		frame.path = parent.path + "/" + sourceDisplayName(name)
		if count > 1 {
			frame.path += "[" + strconv.Itoa(count) + "]"
		}
		frame.part, frame.measure = parent.part, parent.measure
		if name.Space == "" {
			depth := len(r.stack)
			switch {
			case name.Local == "part" && (r.out.Root == "score-partwise" && depth == 1 || r.out.Root == "score-timewise" && depth == 2):
				frame.part = count
			case name.Local == "measure" && (r.out.Root == "score-partwise" && depth == 2 || r.out.Root == "score-timewise" && depth == 1):
				frame.measure = count
			}
		}
		if parent.element >= 0 && name.Space == "" {
			if child := r.tree[parent.element].typ.children[name.Local]; child != nil {
				if err := r.openChild(parent, frame, child, name.Local); err != nil {
					return err
				}
			}
		}
	}
	if err := r.chargeFrame(frame, int64(256+len(frame.path)+len(frame.modelPath))); err != nil {
		return err
	}
	r.stack = append(r.stack, frame)
	if frame.element < 0 {
		return nil
	}
	element := r.tree[frame.element].typ
	if element.scalar != nil {
		frame.collect, frame.owner = element.scalar, frame.element
	}
	for i, attr := range value.Attr {
		if i >= len(meta.Attributes) {
			return &validation.SessionError{Operation: "source values", Reason: "attribute metadata does not match source token"}
		}
		attrMeta := meta.Attributes[i]
		if attrMeta.NamespaceDeclaration {
			continue
		}
		origin := SourceValueWritten
		if attrMeta.Origin != nil && attrMeta.Origin.Kind == sourceOriginDefault {
			// Not an attribute of entity replacement text, which is
			// written but has no position either.
			origin = SourceValueDTDDefault
		}
		position := sourceValuePosition(attrMeta.NameSpan.Start, attrMeta.Origin)
		switch {
		case attr.Name.Space == "":
			if field := element.attributes[attr.Name.Local]; field != nil {
				attrName := validation.QName{Local: attr.Name.Local}
				if err := r.value(frame.element, field, attr.Value, nil, origin, frame.path+"/@"+attr.Name.Local, position, frame.node, attrName, frame.modelPath+"/@"+attr.Name.Local); err != nil {
					return err
				}
			}
		case attr.Name.Space == sourceXLinkNamespace && attr.Name.Local == "href" && element.href != nil:
			if err := r.link(frame, attr.Value, position); err != nil {
				return err
			}
		}
	}
	return nil
}

// chargeFrame charges storage that lives as long as frame.
func (r *sourceValueRecorder) chargeFrame(frame *sourceValueFrame, size int64) error {
	if err := r.charge(size); err != nil {
		return err
	}
	frame.retained += size
	return nil
}

// openChild types a child element of a model struct: a complex child gets a
// tree element, a numeric leaf collects its text.
func (r *sourceValueRecorder) openChild(parent, frame *sourceValueFrame, child *sourceValueChild, local string) error {
	// Map storage lives as long as the parent: a header when a map is made,
	// an entry for each new key.
	if parent.fields == nil {
		if err := r.chargeFrame(parent, 3*128); err != nil {
			return err
		}
		parent.fields, parent.modelName, parent.single = map[int]int{}, map[string]int{}, map[int]int32{}
	}
	slot, seen := parent.fields[child.position]
	if !seen {
		if err := r.chargeFrame(parent, 64); err != nil {
			return err
		}
	}
	parent.fields[child.position]++
	frame.modelPath = parent.modelPath + "/" + local
	if child.repeated {
		key := strconv.Itoa(child.position) + " " + local
		if _, seen := parent.modelName[key]; !seen {
			if err := r.chargeFrame(parent, int64(64+len(key))); err != nil {
				return err
			}
		}
		parent.modelName[key]++
		frame.modelPath += "[" + strconv.Itoa(parent.modelName[key]) + "]"
	}
	if child.leaf == nil && child.child == nil {
		return nil
	}
	if child.leaf != nil && child.child == nil {
		// encoding/xml decodes a repeated single element into the same
		// field: the last scalar replaces the earlier ones.
		if previous, ok := parent.leaves[child.leaf]; ok && !child.repeated {
			r.records[previous].superseded = true
		}
		frame.collect, frame.owner = child.leaf, parent.element
		return nil
	}
	if !child.repeated {
		slot = -1
	}
	var err error
	if r.tree, err = sourceValuesGrow(r, r.tree); err != nil {
		return err
	}
	r.tree = append(r.tree, sourceValueElement{parent: parent.element, typ: child.child, child: child, slot: slot})
	frame.element = int32(len(r.tree) - 1)
	if !child.repeated {
		// A repeated single struct element merges into one struct, so none
		// of its occurrences is linked alone.
		if first, ok := parent.single[child.position]; ok {
			r.tree[frame.element].ambiguous = true
			r.tree[first].ambiguous = true
		} else {
			if err := r.chargeFrame(parent, 64); err != nil {
				return err
			}
			parent.single[child.position] = frame.element
		}
	}
	if child.leaf != nil {
		// A numeric variant: its entry owns the field.
		frame.collect, frame.owner = child.leaf, frame.element
	}
	return nil
}

func (r *sourceValueRecorder) value(element int32, field *sourceValueField, text string, textBytes []byte, origin SourceValueOrigin, path string, position *validation.SourcePosition, node validation.NodeID, attribute validation.QName, modelPath string) error {
	// Element text comes as bytes, an attribute as a string; either is
	// trimmed in place and copied once, after its bound is admitted: the
	// copies of path, model path and lexical form, and the exact number with
	// the big-number work that makes it. The record's digit views share the
	// lexical copy.
	trimmedBytes := bytes.Trim(textBytes, xmlWhitespace)
	trimmed := strings.Trim(text, xmlWhitespace)
	length := len(trimmed) + len(trimmedBytes)
	bound := int64(384 + 2*(len(path)+len(modelPath)) + 10*length)
	if err := r.charge(bound); err != nil {
		return err
	}
	lexical := strings.Clone(trimmed)
	if textBytes != nil {
		lexical = string(trimmedBytes)
	}
	exact, record := sourceExactValue(field.kind, lexical)
	record.element, record.field = element, field
	// The struct is in the charged array; its strings, position and exact
	// number are not. Twice their lengths covers allocation size classes.
	size := int64(128+2*(len(path)+len(lexical)+len(modelPath))) + exact.Value.Decimal.ByteSize() + exact.Value.Integer.ByteSize()
	if size > bound {
		if err := r.charge(size - bound); err != nil {
			return err
		}
	} else {
		r.uncharge(bound - size)
	}
	var err error
	if r.out.Values, err = sourceValuesGrow(r, r.out.Values); err != nil {
		return err
	}
	if r.records, err = sourceValuesGrow(r, r.records); err != nil {
		return err
	}
	kind := validation.AtomicInteger
	if field.kind == modelDecimal {
		kind = validation.AtomicDecimal
	}
	out := SourceValue{Location: r.location(strings.Clone(path), position), Node: node, Attribute: attribute, Kind: kind, Type: field.goType.Name(), Origin: origin, Lexical: lexical, Value: exact, Field: field.name, ModelPath: strings.Clone(modelPath)}
	if out.Type == "" {
		out.Type = field.goType.String()
	}
	if len(r.stack) > 0 {
		top := r.stack[len(r.stack)-1]
		out.Part, out.Measure = top.part, top.measure
	}
	r.out.Values = append(r.out.Values, out)
	r.records = append(r.records, record)
	return nil
}

func (r *sourceValueRecorder) link(frame *sourceValueFrame, href string, position *validation.SourcePosition) error {
	path := frame.path + "/@xlink:href"
	if err := r.charge(int64(128 + 2*(len(path)+len(href)))); err != nil {
		return err
	}
	var err error
	if r.out.Links, err = sourceValuesGrow(r, r.out.Links); err != nil {
		return err
	}
	if r.links, err = sourceValuesGrow(r, r.links); err != nil {
		return err
	}
	r.out.Links = append(r.out.Links, SourceLink{Location: r.location(path, position), Node: frame.node, Element: frame.name.Local, Href: strings.Clone(href)})
	r.links = append(r.links, sourceLinkRecord{element: frame.element})
	return nil
}

// sourceExactValue parses a trimmed numeral as an XSD decimal or integer.
// The record keeps the digit views for comparing with the model.
func sourceExactValue(kind modelScalarKind, lexical string) (validation.Evidence[validation.Atomic], sourceValueRecord) {
	var record sourceValueRecord
	var digits string
	var negative bool
	scale := 0
	if kind == modelDecimal {
		decimal, ok := xsd.ParseDecimal(lexical)
		if !ok {
			return validation.Unknown[validation.Atomic](SourceValueNotDecimal), record
		}
		record.decimal, record.lexicalOK = decimal, true
		digits, negative, scale = decimal.Whole+decimal.Fraction, decimal.Negative, len(decimal.Fraction)
	} else {
		integer, ok := xsd.ParseInteger(lexical)
		if !ok {
			return validation.Unknown[validation.Atomic](SourceValueNotInteger), record
		}
		record.integer, record.lexicalOK = integer, true
		digits, negative = integer.Digits, integer.Negative
	}
	if len(digits) > SourceValueMaxDigits {
		return validation.Unknown[validation.Atomic](SourceValueTooLong), record
	}
	magnitude := new(big.Int)
	if digits != "" {
		magnitude.SetString(digits, 10)
	}
	if negative {
		magnitude.Neg(magnitude)
	}
	if kind != modelDecimal {
		value, err := validation.NewInteger(magnitude)
		if err != nil {
			return validation.Unknown[validation.Atomic](SourceValueTooLong), record
		}
		return validation.Known(validation.Atomic{Kind: validation.AtomicInteger, Integer: value}), record
	}
	denominator := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)
	value, err := validation.NewDecimal(new(big.Rat).SetFrac(magnitude, denominator))
	if err != nil {
		return validation.Unknown[validation.Atomic](SourceValueTooLong), record
	}
	return validation.Known(validation.Atomic{Kind: validation.AtomicDecimal, Decimal: value}), record
}

// finish resolves the recorded elements in document, the converted model,
// sets each value's model state and, when returned, its Owner. document is
// nil when conversion failed or did not run. complete reports that the
// source was read to its end. Its charges stay until release.
func (r *sourceValueRecorder) finish(document Document, returned, complete bool) (*SourceValues, error) {
	out := r.out
	out.Complete = complete && r.ended
	var resolved []reflect.Value
	if document != nil {
		var err error
		if resolved, err = r.resolve(document); err != nil {
			return nil, err
		}
	}
	if returned && resolved != nil {
		if err := r.charge(int64(96 * (len(r.tree) + len(r.records)))); err != nil {
			return nil, err
		}
		out.owners = make(map[any]int32, len(r.tree))
		out.fields = make(map[sourceFieldKey]int32, len(r.records))
		out.tree, out.document = r.tree, document
		for i, element := range resolved {
			if element.IsValid() {
				out.owners[element.Addr().Interface()] = int32(i)
			}
		}
	}
	for i := range out.Values {
		value, record := &out.Values[i], r.records[i]
		value.Model = r.modelState(value, record, resolved)
		switch value.Model {
		case ModelValueExact, ModelValueRounded, ModelValueSubstituted:
			if returned {
				value.Owner = resolved[record.element].Addr().Interface()
				out.fields[sourceFieldKey{record.element, record.field}] = int32(i)
			}
		default:
			value.ModelPath = ""
		}
	}
	for i := range out.Links {
		if element := r.links[i].element; returned && resolved != nil && element >= 0 && resolved[element].IsValid() {
			out.Links[i].Owner = resolved[element].Addr().Interface()
		}
	}
	if sourceValuesFinishObserver != nil {
		sourceValuesFinishObserver(r.retained)
	}
	return out, nil
}

// sourceValuesFinishObserver, set only by tests, sees the recorder's charge
// when the values are complete.
var sourceValuesFinishObserver func(charged int64)

// resolve finds every recorded element in the converted document, by the
// same descriptor indexes the decoder filled. An element it cannot find, or
// an ambiguous one, stays invalid.
func (r *sourceValueRecorder) resolve(document Document) ([]reflect.Value, error) {
	root := reflect.ValueOf(document)
	if root.Kind() != reflect.Pointer || root.IsNil() || len(r.tree) == 0 {
		return nil, nil
	}
	if err := r.charge(int64(32 * len(r.tree))); err != nil {
		return nil, err
	}
	resolved := make([]reflect.Value, len(r.tree))
	for i, element := range r.tree {
		var value reflect.Value
		if element.parent < 0 {
			value = root.Elem()
		} else if parent := resolved[element.parent]; parent.IsValid() {
			// Below a merged struct everything is merged too.
			if r.tree[element.parent].ambiguous {
				r.tree[i].ambiguous = true
			}
			value = sourceValueChildValue(parent, element)
		}
		if value.IsValid() && value.Type() == element.typ.typ {
			resolved[i] = value
		}
	}
	return resolved, nil
}

func sourceValueChildValue(parent reflect.Value, element sourceValueElement) reflect.Value {
	value := parent.FieldByIndex(element.child.index)
	if element.child.repeated {
		if value.Kind() != reflect.Slice || element.slot < 0 || element.slot >= value.Len() {
			return reflect.Value{}
		}
		value = value.Index(element.slot)
	}
	if element.child.variant != nil {
		value = value.FieldByIndex(element.child.variant)
	}
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return reflect.Value{}
		}
		value = value.Elem()
	}
	return value
}

func (r *sourceValueRecorder) modelState(value *SourceValue, record sourceValueRecord, resolved []reflect.Value) ModelValueState {
	outOfRange := record.lexicalOK && !sourceValueFits(record, value.Kind, record.field.goType)
	if resolved == nil {
		if outOfRange {
			return ModelValueOutOfRange
		}
		return ModelValueNotConverted
	}
	if record.superseded || record.element < 0 || !resolved[record.element].IsValid() || r.tree[record.element].ambiguous {
		return ModelValueUnlinked
	}
	field := resolved[record.element].FieldByIndex(record.field.index)
	if field.Kind() == reflect.Pointer {
		if field.IsNil() {
			return ModelValueUnlinked
		}
		field = field.Elem()
	}
	if !record.lexicalOK {
		return ModelValueSubstituted
	}
	switch field.Kind() {
	case reflect.Float32, reflect.Float64:
		// A numeral the decoder reads as NaN or an infinity is no XSD
		// decimal, or fails conversion: f is finite here.
		f := field.Float()
		held, _ := xsd.ParseDecimal(strconv.FormatFloat(f, 'f', -1, field.Type().Bits()))
		if held.Compare(record.decimal) == 0 {
			return ModelValueExact
		}
		return ModelValueRounded
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		held, _ := xsd.ParseInteger(strconv.FormatInt(field.Int(), 10))
		if held.Compare(record.integer) == 0 {
			return ModelValueExact
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		held, _ := xsd.ParseInteger(strconv.FormatUint(field.Uint(), 10))
		if held.Compare(record.integer) == 0 {
			return ModelValueExact
		}
	}
	return ModelValueSubstituted
}

// projectionLoss counts the elements holding a value that the model cannot
// hold unchanged, as the line-2 representability rule counts its failures:
// once per element. tooLong reports that such a value has no exact Value
// here. An element's values are adjacent in r.out.Values: its attributes,
// then the text of an element with simple content, which has no children.
func (r *sourceValueRecorder) projectionLoss() (nodes uint64, tooLong bool) {
	var last validation.NodeID
	for i := range r.out.Values {
		value, record := &r.out.Values[i], r.records[i]
		if !record.lexicalOK || sourceValueHeld(record, value.Kind) {
			continue
		}
		if value.Value.State != validation.EvidenceKnown {
			tooLong = true
		}
		if value.Node != last {
			nodes++
			last = value.Node
		}
	}
	return nodes, tooLong
}

// accounts reports that the values account for failures, the line-2
// representability failures of their document: as many elements hold a value
// the model cannot hold unchanged, and each such value is exact here.
func (r *sourceValueRecorder) accounts(failures uint64) bool {
	nodes, tooLong := r.projectionLoss()
	return nodes == failures && !tooLong
}

// rounded counts the values a returned document holds rounded: those that
// compare rounded with their field, and the unlinked ones, in an element that
// an invalid source merges, which the model cannot hold unchanged.
func (r *sourceValueRecorder) rounded() int {
	n := 0
	for i := range r.out.Values {
		value, record := &r.out.Values[i], r.records[i]
		switch {
		case value.Model == ModelValueRounded:
			n++
		case value.Model == ModelValueUnlinked && record.lexicalOK && !sourceValueHeld(record, value.Kind):
			n++
		}
	}
	return n
}

// sourceValueHeld reports whether the field's Go type holds a valid numeral
// unchanged, whatever the document's field holds.
func sourceValueHeld(record sourceValueRecord, kind validation.AtomicKind) bool {
	switch record.field.goType.Kind() {
	case reflect.Float32, reflect.Float64:
		if kind == validation.AtomicDecimal {
			return xsd.ModelRepresentation{Binary64: true}.Represents(record.decimal)
		}
	}
	return sourceValueFits(record, kind, record.field.goType)
}

// sourceValueFits reports whether a valid numeral fits the Go type of its
// field, the range check of conversion.
func sourceValueFits(record sourceValueRecord, kind validation.AtomicKind, goType reflect.Type) bool {
	switch goType.Kind() {
	case reflect.Float32, reflect.Float64:
		_, err := strconv.ParseFloat(sourceDecimalText(record.decimal), goType.Bits())
		return !errors.Is(err, strconv.ErrRange)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		bound := xsd.Integer{Digits: strconv.FormatInt(math.MaxInt64>>(64-goType.Bits()), 10)}
		low := xsd.Integer{Digits: strings.TrimPrefix(strconv.FormatInt(math.MinInt64>>(64-goType.Bits()), 10), "-"), Negative: true}
		return record.integer.Compare(bound) <= 0 && record.integer.Compare(low) >= 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		bound := xsd.Integer{Digits: strconv.FormatUint(math.MaxUint64>>(64-goType.Bits()), 10)}
		return !record.integer.Negative && record.integer.Compare(bound) <= 0
	}
	return kind == validation.AtomicDecimal
}

func sourceDecimalText(decimal xsd.Decimal) string {
	text := decimal.Whole
	if text == "" {
		text = "0"
	}
	if decimal.Fraction != "" {
		text += "." + decimal.Fraction
	}
	if decimal.Negative {
		text = "-" + text
	}
	return text
}

// resolveLinks sets each link's state. entries holds the package's files;
// nil for XML, which has no package.
func (r *sourceValueRecorder) resolveLinks() {
	entries := r.entries
	for i := range r.out.Links {
		link := &r.out.Links[i]
		if entries == nil {
			reference, err := url.Parse(collapseValidationWhitespace(link.Href))
			switch {
			case err != nil:
				link.State = SourceLinkInvalid
			case reference.IsAbs() || reference.Host != "" || reference.User != nil || reference.Opaque != "":
				link.State = SourceLinkExternal
			default:
				link.State = SourceLinkUnresolved
				link.Fragment = reference.Fragment
			}
			continue
		}
		target, fragment, err := resolveMXLLinkPath(r.out.Entry, link.Href)
		switch {
		case errors.Is(err, ErrMXLExternalLink):
			link.State = SourceLinkExternal
		case err != nil:
			link.State = SourceLinkInvalid
		case entries[target]:
			link.State, link.Target, link.Fragment = SourceLinkArchiveEntry, target, fragment
		default:
			link.State, link.Target, link.Fragment = SourceLinkMissing, target, fragment
		}
	}
}

// sourceValueTap passes the scanner's tokens through, recording them for
// SourceValues. Skip reads through Token, so that skipped subtrees are
// recorded too and element numbers stay those of the source.
type sourceValueTap struct {
	source  xml.TokenReader
	lexical *sourceXMLTokenReader
	values  *sourceValueRecorder
}

func (t *sourceValueTap) Token() (xml.Token, error) {
	token, err := t.source.Token()
	if err != nil {
		return token, err
	}
	if err = t.values.observe(token, t.lexical.Metadata(), t.lexical.Summary().DTD.Unsupported); err != nil {
		return nil, err
	}
	return token, nil
}

func (t *sourceValueTap) Skip() error {
	for depth := 1; depth > 0; {
		token, err := t.Token()
		if err != nil {
			return err
		}
		switch token.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return nil
}
