package musicxml

import (
	"context"
	"math"
	"strings"
	"unsafe"

	"github.com/go-muse/musicxml/validation"
)

// This separate synchronous capability leaves legacy source fact sinks
// unchanged. The selected session admits and owns every retained declaration.
type sourceEntityDeclarationSink interface {
	SourceEntityDeclarations(context.Context, validation.SourceEntityDeclarations) error
}

func (o *sourceFactObserver) ownsScanner(reader *sourceXMLTokenReader) bool {
	if o.borrowedScanner != nil {
		return reader == o.borrowedScanner
	}
	return reader.account == o.account
}

func (o *sourceFactObserver) publishSourceEntityDeclarations(reader *sourceXMLTokenReader) error {
	sink, ok := o.sink.(sourceEntityDeclarationSink)
	if !ok || reader == nil {
		return &validation.ConfigurationError{Field: "source entity declarations", Reason: "selected scanner and declaration ingress required"}
	}
	if !o.ownsScanner(reader) {
		return &validation.ConfigurationError{Field: "source entity declarations", Reason: "scanner and observer must share the same account"}
	}
	return reader.exportEntityDeclarationsOn(o.ctx, o.documentID, o.entry, sink, o.account)
}

// exportEntityDeclarations projects only effective first general bindings. It
// runs after root admission, while the scanner still owns its declaration store.
// The snapshot owns all strings and positions during the synchronous sink call;
// the session's independently admitted copies overlap this temporary charge.
// Neither scanner pointers nor resolver/reader callbacks enter the fact stream.
func (r *sourceXMLTokenReader) exportEntityDeclarations(ctx context.Context, documentID, entry string, sink sourceEntityDeclarationSink) error {
	var account *validation.Account
	if r != nil {
		account = r.account
	}
	return r.exportEntityDeclarationsOn(ctx, documentID, entry, sink, account)
}

// The DTD store remains charged to the scanner. The consumer pays for the
// traversal, temporary snapshot and its own retained copies.
func (r *sourceXMLTokenReader) exportEntityDeclarationsOn(ctx context.Context, documentID, entry string, sink sourceEntityDeclarationSink, account *validation.Account) error {
	if ctx == nil {
		return &validation.ConfigurationError{Field: "Context", Reason: "declaration export requires a nonnil context"}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil || r.closed || !r.internalDTD || r.account == nil || !r.seenRoot || sink == nil {
		return &validation.ConfigurationError{Field: "source entity declarations", Reason: "open selected scanner after first root and synchronous ingress required"}
	}
	complete := validation.Evidence[bool]{State: validation.EvidenceUnknown, Reason: "source-entity-declarations-unavailable"}
	var declarations []*sourceDTDDeclaration
	if r.dtdStore != nil {
		if err := r.dtdStore.check(); err != nil {
			return err
		}
		declarations = r.dtdStore.Declarations()
		complete = validation.Evidence[bool]{State: validation.EvidenceKnown, Value: r.dtdStore.State().UnparsedEntitiesComplete}
		if !complete.Value {
			complete.Reason = "source-entity-declarations-incomplete"
		}
	} else if !r.doctype {
		// The elected scanner has actually completed the prolog. A missing store
		// by itself, or an unelected scanner, cannot prove the empty domain.
		complete = validation.Evidence[bool]{State: validation.EvidenceKnown, Value: true}
	}
	temporary := int64(unsafe.Sizeof(validation.SourceEntityDeclarations{}))
	add := func(n int64) error {
		if n < 0 || n > math.MaxInt64-temporary {
			return &validation.ResourceError{Kind: validation.BudgetBufferedBytes, Requested: math.MaxInt64}
		}
		temporary += n
		return nil
	}
	if err := add(int64(len(documentID))); err != nil {
		return err
	}
	if err := add(int64(len(entry))); err != nil {
		return err
	}
	count := 0
	for _, d := range declarations {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := account.Charge(validation.BudgetRuleSteps, 1); err != nil {
			return err
		}
		if !sourceEffectiveGeneralDeclaration(d) {
			continue
		}
		count++
		if err := add(int64(unsafe.Sizeof(validation.SourceEntityDeclaration{}))); err != nil {
			return err
		}
		if err := add(int64(len(d.Name))); err != nil {
			return err
		}
		if d.Origin.SpanAvailable {
			if err := add(int64(unsafe.Sizeof(validation.SourcePosition{})) + int64(len(d.Origin.Entity))); err != nil {
				return err
			}
		}
	}
	if _, err := validationAllocationSize(temporary); err != nil {
		return err
	}
	if err := account.Charge(validation.BudgetBufferedBytes, temporary); err != nil {
		return err
	}
	defer account.Release(validation.BudgetBufferedBytes, temporary)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := account.Charge(validation.BudgetRuleSteps, int64(len(documentID))+int64(len(entry))+1); err != nil {
		return err
	}
	ownedID, ownedEntry := strings.Clone(documentID), strings.Clone(entry)
	facts := validation.SourceEntityDeclarations{DocumentID: ownedID, Declarations: make([]validation.SourceEntityDeclaration, 0, count), Complete: complete}
	for _, d := range declarations {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := account.Charge(validation.BudgetRuleSteps, 1); err != nil {
			return err
		}
		if !sourceEffectiveGeneralDeclaration(d) {
			continue
		}
		if err := account.Charge(validation.BudgetRuleSteps, int64(len(d.Name))+1); err != nil {
			return err
		}
		fact := validation.SourceEntityDeclaration{Name: strings.Clone(d.Name), Unparsed: d.Notation != "", Sequence: uint64(d.Origin.Sequence), Origin: validation.Evidence[validation.Location]{State: validation.EvidenceUnknown, Reason: "source-entity-declaration-origin-unavailable"}}
		switch {
		case !d.Origin.SpanAvailable:
		case d.Origin.Entity == "":
			p := d.Origin.Span.Start
			fact.Origin = validation.Evidence[validation.Location]{State: validation.EvidenceKnown, Value: validation.Location{Target: validation.TargetSource, DocumentID: ownedID, Entry: ownedEntry, Position: &validation.SourcePosition{ByteOffset: p.ByteOffset, Line: p.Line, Column: p.Column, CoordinateSpace: validation.CoordinateSpaceOriginalBytes}}}
		case len(d.Origin.Entity) <= sourceDTDMaxEntityIdentifierBytes:
			fact.Origin = validation.Evidence[validation.Location]{State: validation.EvidenceKnown, Value: sourceExternalDTDLocation(ownedID, strings.Clone(d.Origin.Entity), d.Origin.Span.Start)}
		}
		facts.Declarations = append(facts.Declarations, fact)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return sink.SourceEntityDeclarations(ctx, facts)
}

func sourceEffectiveGeneralDeclaration(d *sourceDTDDeclaration) bool {
	return d != nil && d.Kind == sourceDTDGeneralEntityDeclaration && !d.Parameter && d.ActuallyRead && d.Binding
}
