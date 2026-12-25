package musicxml

import (
	"context"
	"encoding/xml"
	"io"

	"github.com/go-muse/musicxml/validation"
)

// sourceXMLConfig describes one effective XML stream, independent of whether
// it will be inspected, converted or both. InternalDTD selects replacement
// text, attribute defaults and normalization, and requires a finite account.
// With InternalDTD off, a resolver supplies only external character entities
// and namespace defaults. Capture flags preserve additional scanner evidence.
type sourceXMLConfig struct {
	Context                 context.Context
	Account                 *validation.Account
	MaxDepth                int
	ByteOwner               sourceByteOwner
	InternalDTD             bool
	CaptureAttributeLexical bool
	CaptureDTDIDs           bool
	// DTD resolves a DOCTYPE external subset from bundled or caller DTDs.
	// Nil leaves every external subset unread.
	DTD *sourceDTDResolver
}

// newXMLSource owns the only parse and namespace expansion. Callers can attach
// an observer or value recorder before the first token. Both see the expanded
// names and the scanner's matching positions and origins before projection.
// The caller owns the input and releases the scanner with lexical.Close.
func newXMLSource(reader io.Reader, settings sourceXMLConfig) (*observingXMLSource, error) {
	lexical, err := newSourceXMLTokenReader(reader, settings)
	if err != nil {
		return nil, err
	}
	return &observingXMLSource{ctx: settings.Context, lexical: lexical, decoder: xml.NewTokenDecoder(lexical)}, nil
}

// Conversion always projects the same unqualified elements and allowed
// xml and xlink attributes. Skipped subtrees still pass through the source.
func (s *observingXMLSource) musicXMLTokens() *namespaceXMLTokenReader {
	return &namespaceXMLTokenReader{source: s, allowQualifiedAttribute: musicXMLQualifiedAttribute}
}

// sourceObservation specifies which evidence to publish to a validation
// session. It never configures the parser after the stream has been opened.
type sourceObservation struct {
	origins, declarations, lexical, dtdIDs bool
}

// legacySourceXML translates the historical InspectXML and DecodeAssessed
// choices at the boundary. New callers can pass sourceXMLConfig directly to
// newXMLSource without consulting a catalog or selecting a validation profile.
func legacySourceXML(ctx context.Context, c *sourceAssessmentConfig, depth int, dtd *DTDOptions, converting bool) (sourceXMLConfig, sourceObservation) {
	// Inspection has no conversion depth cap. A package can impose a separate
	// representation cap in either mode. The scanner also enforces the account.
	if !converting || c.XMLDepth > 0 && c.XMLDepth < depth {
		depth = c.XMLDepth
	}
	settings := sourceXMLConfig{Context: ctx, MaxDepth: depth, Account: c.Account, ByteOwner: c.ByteOwner}
	observe := observationForProfile(c.assessmentRunConfig)
	if !observe.origins {
		return settings, observe
	}
	if dtd == nil {
		dtd = c.DTD
	}
	settings.InternalDTD = true
	settings.DTD = newSourceDTDResolver(dtd)
	settings.CaptureAttributeLexical = observe.lexical
	settings.CaptureDTDIDs = observe.dtdIDs
	return settings, observe
}

// observationForProfile selects validation ingress only. ReadXML fixes its
// scanner settings independently, before attaching this consumer.
func observationForProfile(c assessmentRunConfig) sourceObservation {
	var observe sourceObservation
	switch c.Profile {
	case profileSourceInternalDTD:
		observe.origins = true
	case profileSourceInternalDTDLocal:
		observe.origins, observe.declarations = true, true
	case profileSourceInternalDTDLinks, profileSourceInternalDTDDictionaries,
		profileSourceInternalDTDContainer, profileSourceInternalDTDSoundsDictionaries,
		profileSourceSemantics, profileSourceLine:
		observe.origins, observe.declarations, observe.lexical = true, true, true
	default:
		// These validators consume no DTD-specific evidence.
		return observe
	}
	observe.dtdIDs = validationEngineSourceDTDIDsSelected(c.Engine, c.Profile)
	return observe
}
