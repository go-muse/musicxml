package musicxml

import (
	"fmt"
	"reflect"

	"github.com/go-muse/musicxml/validation"
)

// SourceValueMaxDigits is the most digits, before and after the decimal point
// together, of a source numeral that SourceValues holds as an exact number.
// A longer numeral keeps its Lexical form, and its Value is unknown with the
// reason SourceValueTooLong.
const SourceValueMaxDigits = 1 << 16

// Reasons of an unknown SourceValue.Value or SourceField.Effective.
const (
	// SourceValueNotDecimal: the text is not an xs:decimal numeral.
	SourceValueNotDecimal validation.Code = "lexical-not-decimal"
	// SourceValueNotInteger: the text is not an xs:integer numeral.
	SourceValueNotInteger validation.Code = "lexical-not-integer"
	// SourceValueTooLong: the numeral has more than SourceValueMaxDigits
	// digits or exceeds validation.MaxExactValueBytes.
	SourceValueTooLong validation.Code = "exact-value-too-long"
)

// ProjectionError is returned with the document by ReadXML, ReadMXL, DecodeAssessed and
// DecodeMXLAssessed when SourceValues are requested and the returned
// document's float64 fields hold rounded values: SourceValues.Values lists
// each with Model ModelValueRounded and its exact Value, which ReadXML, ReadMXL or
// lenient assessed loading may leave unknown for a numeral longer than
// SourceValueMaxDigits digits. ProjectionError matches ErrInexactProjection.
// ReadXML and ReadMXL can join it with ErrInvalidDocument or another error.
// Check Acceptance separately. Strict assessed loading only returns
// it with an accepted document. A caller that needs the model to equal the
// source treats it as a rejection.
type ProjectionError struct {
	// Rounded counts ModelValueRounded values. ReadXML, ReadMXL and lenient assessed
	// loading also count ModelValueUnlinked values that the model cannot
	// hold unchanged when a later element merged into theirs.
	Rounded int
}

// Error describes the rounded values.
func (e *ProjectionError) Error() string {
	if e == nil {
		return "musicxml: nil projection error"
	}
	return fmt.Sprintf("musicxml: the model rounds %d source value(s); see SourceValues", e.Rounded)
}

// Is matches ErrInexactProjection.
func (e *ProjectionError) Is(target error) bool {
	return target == ErrInexactProjection
}

// SourceValueOrigin tells how a value came to be in the document.
type SourceValueOrigin string

const (
	// SourceValueWritten is a value the document contains, as text or through
	// a character or entity reference.
	SourceValueWritten SourceValueOrigin = "written"
	// SourceValueDTDDefault is an attribute the document omits and its DTD
	// supplies with a default or fixed value. XML processors add it, and
	// strict loading puts it in the model like a written value.
	SourceValueDTDDefault SourceValueOrigin = "dtd-default"
)

// ModelValueState compares a source value with what its model field holds.
type ModelValueState string

const (
	// ModelValueExact: the field holds the source value unchanged. A decimal
	// field holds it when the shortest decimal form of its float64 is the
	// same number, as in "0.1".
	ModelValueExact ModelValueState = "exact"
	// ModelValueRounded: the float64 field holds the nearest binary64 value,
	// which is a different number, as for "1.00000000000000000001" (more
	// than 17 significant digits) or a value that underflows to 0.
	ModelValueRounded ModelValueState = "rounded"
	// ModelValueOutOfRange: the value is beyond the field's Go type, such as
	// an xs:positiveInteger beyond uint64 or a decimal beyond float64.
	// Conversion fails, so there is no document.
	ModelValueOutOfRange ModelValueState = "out-of-range"
	// ModelValueSubstituted: the field holds a number the source text does
	// not denote as an XSD numeral: the 0 that conversion reads from empty
	// text, or what it reads from "1e3", "NaN" or " 1" with a non-XML space.
	ModelValueSubstituted ModelValueState = "substituted"
	// ModelValueNotConverted: there is no converted document to compare
	// with, because conversion failed or did not run.
	ModelValueNotConverted ModelValueState = "not-converted"
	// ModelValueUnlinked: the document was converted, but no model field
	// holds this occurrence alone: a later element of the same name replaced
	// or merged into it, which only an invalid document has.
	ModelValueUnlinked ModelValueState = "unlinked"
)

// SourceValue is one numeric value of the source document: a decimal or
// integer attribute or element text that a field of the generated model
// holds.
type SourceValue struct {
	// Location is where the value is in the source. Path names every
	// element with its place among the parent's children of that name
	// ([n] when n > 1, as in validation findings), and ends with /@name for
	// an attribute. Position is the start of the attribute's name, or of the
	// start tag of the element that holds the text; nil for a DTD default and
	// inside entity replacement text.
	Location validation.Location
	// Node numbers the element that holds the value: elements count from 1
	// at the root in document order, every element included. For XML it is
	// the node ID of that element in DecodeResult.SourceLine.
	Node validation.NodeID
	// Attribute is the attribute's name; zero for element text.
	Attribute validation.QName
	// Part and Measure are the 1-based places of the enclosing part and
	// measure among their siblings (in a timewise score the measure is the
	// parent of the part); 0 outside them. They do not depend on
	// measure@number, which can repeat.
	Part, Measure int
	// Kind is validation.AtomicDecimal or validation.AtomicInteger: the value
	// space of the field's schema type.
	Kind validation.AtomicKind
	// Type is the Go type of the model field, such as "Divisions", "Tenths"
	// or "PositiveInteger".
	Type   string
	Origin SourceValueOrigin
	// Lexical is the text with XML whitespace (space, tab, CR, LF) trimmed.
	Lexical string
	// Value is the exact number, of Kind. It is unknown, with a Reason, when
	// Lexical is not a numeral of that kind or is too long.
	Value validation.Evidence[validation.Atomic]
	// Model compares Value with the model field.
	Model ModelValueState
	// Owner points to the generated struct that holds the field in the
	// returned document, such as a *Note or a *Backup, and Field is the Go
	// name of the field, such as "Duration" or "DefaultX" ("Value" for the
	// text of a type with simple content). A number in a repeated choice,
	// key-alter, belongs to its entry: a *KeyContent with Field "KeyAlter". Owner is nil when no document is
	// returned or Model is ModelValueOutOfRange, ModelValueNotConverted or
	// ModelValueUnlinked.
	Owner any
	Field string
	// ModelPath is the path of the field in the converted model, in the
	// syntax of Compare; empty when no model field holds the value.
	ModelPath string
}

// SourceLinkState is what an XLink reference of the source resolves to.
// Nothing is ever fetched.
type SourceLinkState string

const (
	// SourceLinkArchiveEntry: the reference names a file of the MXL package,
	// Target.
	SourceLinkArchiveEntry SourceLinkState = "archive-entry"
	// SourceLinkMissing: a relative reference names a package path, Target,
	// that holds no file.
	SourceLinkMissing SourceLinkState = "missing"
	// SourceLinkExternal: an absolute URI or one with a host. It is left
	// unfetched.
	SourceLinkExternal SourceLinkState = "external"
	// SourceLinkInvalid: the reference is not a URI, has a query, or leaves
	// the package.
	SourceLinkInvalid SourceLinkState = "invalid"
	// SourceLinkUnresolved: a relative reference of an XML document, which
	// has no package to resolve it in.
	SourceLinkUnresolved SourceLinkState = "unresolved"
)

// SourceLink is the xlink:href of a link, part-link, opus, opus-link or
// score element.
type SourceLink struct {
	// Location is the href attribute in the source, as for SourceValue.
	Location validation.Location
	Node     validation.NodeID
	// Element is the local name of the linking element.
	Element string
	// Href is the attribute value as the model holds it.
	Href  string
	State SourceLinkState
	// Target is the package path the reference names, for
	// SourceLinkArchiveEntry and SourceLinkMissing; Fragment is its fragment
	// identifier.
	Target, Fragment string
	// Owner points to the generated struct of the linking element in the
	// returned document, such as an *OpusScore; nil when no document is
	// returned.
	Owner any
}

// SourcePresence is what SourceValues.Lookup says about one field.
type SourcePresence string

const (
	// SourcePresenceWritten: the document contains the value.
	SourcePresenceWritten SourcePresence = "written"
	// SourcePresenceDTDDefault: the document omits the attribute, and its
	// DTD's default is in the model.
	SourcePresenceDTDDefault SourcePresence = "dtd-default"
	// SourcePresenceSchemaDefault: the document omits the attribute, the
	// model field is nil, and the XSD default is in effect: the value the
	// field's Effective method returns.
	SourcePresenceSchemaDefault SourcePresence = "schema-default"
	// SourcePresenceAbsent: the document omits the value, and no default
	// applies.
	SourcePresenceAbsent SourcePresence = "absent"
	// SourcePresenceUnknown: it cannot be established; Reason says why.
	SourcePresenceUnknown SourcePresence = "unknown"
)

// Reasons of SourcePresenceUnknown.
const (
	// SourceFieldNotNumeric: the owner is not a generated model struct, or
	// field is not one of its numeric fields.
	SourceFieldNotNumeric validation.Code = "not-a-numeric-field"
	// SourceFieldOwnerUnknown: the owner is not a struct of the document
	// these values were read with, or no returned document holds it.
	SourceFieldOwnerUnknown validation.Code = "owner-not-in-document"
	// SourceFieldDTDUnread: the document's DTD names an external subset that
	// was not read, so an omitted attribute may have a default.
	SourceFieldDTDUnread validation.Code = "dtd-defaults-unread"
	// SourceFieldAmbiguous: the owner merges several source elements, as
	// the one Pitch of a note with two pitch elements does.
	SourceFieldAmbiguous validation.Code = "owner-ambiguous"
	// SourceFieldValuesEdited: SourceValues.Values was reordered or
	// shortened, so the value Lookup would return is not where it was.
	SourceFieldValuesEdited validation.Code = "values-edited"
)

// SourceField is the source state of one numeric field of one model struct.
type SourceField struct {
	Presence SourcePresence
	// Value is the source value for SourcePresenceWritten and
	// SourcePresenceDTDDefault.
	Value *SourceValue
	// Effective is the exact value in effect: Value.Value, or the XSD
	// default for SourcePresenceSchemaDefault. It is absent for
	// SourcePresenceAbsent and unknown for SourcePresenceUnknown.
	Effective validation.Evidence[validation.Atomic]
	Reason    validation.Code
}

// SourceValues holds the exact numeric values of one source document, read
// from the same parse that builds the model, with their
// places in the source and in the model. ReadXML, ReadMXL, DecodeAssessed and
// DecodeMXLAssessed fill it on request.
//
// The caller owns it. Nothing changes it after the call returns, so it may
// be read from several goroutines. Owner fields point into the returned
// document and keep it alive; editing the document does not update these
// values, which describe the document as converted.
type SourceValues struct {
	// Root is the local name of the source's root element.
	Root string
	// Entry is the archive path of the document in an MXL package, and
	// RootFiles are the package's rootfile entries in container order:
	// RootFiles[0] names the primary. Entry identifies this document, which
	// can also be an additional selection of ReadMXL. Both are empty for
	// standalone XML and when the archive could not be opened.
	Entry     string
	RootFiles []MXLRootFile
	// Values lists every numeric value in document order: the attributes of
	// an element in source order, then its text. Lookup returns its entries:
	// sort or filter a copy, not Values itself.
	Values []SourceValue
	// Links lists the XLink references in document order.
	Links []SourceLink
	// Complete reports that the whole source was read. Otherwise Values and
	// Links stop where reading stopped.
	Complete bool
	// DTDDefaultsKnown reports that every DTD attribute default of the
	// document was read: false when its DOCTYPE names an external subset
	// that was not read.
	DTDDefaultsKnown bool

	owners map[any]int32
	fields map[sourceFieldKey]int32
	tree   []sourceValueElement
	// document keeps the owners' memory, and so the owners map's keys, alive.
	document Document
}

type sourceFieldKey struct {
	element int32
	field   *sourceValueField
}

// Lookup reports the source state of field, a Go field name such as
// "Number", of owner, a pointer to a generated struct of the returned
// document such as a *Beam. It tells a value the document contains from a
// DTD default, an XSD default and an absent value. A nil SourceValues, an
// owner of another document or a field that is not numeric give
// SourcePresenceUnknown.
func (v *SourceValues) Lookup(owner any, field string) SourceField {
	unknown := func(reason validation.Code) SourceField {
		return SourceField{Presence: SourcePresenceUnknown, Effective: validation.Unknown[validation.Atomic](reason), Reason: reason}
	}
	value := reflect.ValueOf(owner)
	if value.Kind() != reflect.Pointer || value.IsNil() {
		return unknown(SourceFieldNotNumeric)
	}
	typ := sourceValueTypeOf(value.Type().Elem())
	if typ == nil {
		return unknown(SourceFieldNotNumeric)
	}
	target := typ.fields[field]
	if target == nil {
		return unknown(SourceFieldNotNumeric)
	}
	if v == nil {
		return unknown(SourceFieldOwnerUnknown)
	}
	element, ok := v.owners[owner]
	if !ok {
		return unknown(SourceFieldOwnerUnknown)
	}
	if v.tree[element].ambiguous {
		return unknown(SourceFieldAmbiguous)
	}
	if index, ok := v.fields[sourceFieldKey{element, target}]; ok {
		if int(index) >= len(v.Values) || v.Values[index].Owner != owner || v.Values[index].Field != field {
			return unknown(SourceFieldValuesEdited)
		}
		found := &v.Values[index]
		presence := SourcePresenceWritten
		if found.Origin == SourceValueDTDDefault {
			presence = SourcePresenceDTDDefault
		}
		return SourceField{Presence: presence, Value: found, Effective: found.Value}
	}
	if target.attribute && !v.DTDDefaultsKnown {
		return unknown(SourceFieldDTDUnread)
	}
	if target.schemaDefault != "" {
		exact, _ := sourceExactValue(target.kind, target.schemaDefault)
		return SourceField{Presence: SourcePresenceSchemaDefault, Effective: exact}
	}
	return SourceField{Presence: SourcePresenceAbsent, Effective: validation.Evidence[validation.Atomic]{State: validation.EvidenceAbsent}}
}
