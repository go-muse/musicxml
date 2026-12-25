package validation

import (
	"context"
	"errors"
	"iter"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/go-muse/musicxml/internal/xsd"
)

type schemaSession struct {
	schemas       map[Assembly]*CompiledSchema
	active        *CompiledSchema
	run           *xsd.Run
	bound         bool
	nodes         schemaNodeTable
	identity      xsd.IdentityResults
	identityReady bool
	recorded      map[decisionID]schemaRecord
	proofRules    map[Assembly]map[XSDCheck][]RuleKey
	dtdSummaries  map[RuleKey]schemaDTDSummary
	dtdOrder      []RuleKey
	dtdOmitted    bool
	// Under the windowed strategy (session_window.go): the open window
	// ancestors, the uses their children got as they opened, the open
	// segments with their first sequence index, and the windows and segments
	// bound before the root closed.
	opened   map[NodeID]*xsd.OpenElement
	uses     map[NodeID]xsd.Use
	segments map[NodeID]int
	windows  map[NodeID]boundWindow
	// keepTyped keeps the typed results of completed subjects for the
	// readers that finish the document; typedReleased records a read of
	// typed results that were released, which Finish reports as a contract
	// error instead of reporting what an empty result would give.
	keepTyped     bool
	typedReleased bool
}

// bound reports a subject the run bound: read through its binding until it
// completes, then through what Settle kept.
func (b schemaNode) bound() bool {
	return b.settled.Valid() || b.binding != (xsd.Binding{})
}

// The XSD results of a subject, read through its run while it is bound and
// from what Settle kept once it is complete.
func (st *schemaSession) results(b schemaNode) xsd.NodeResults {
	if b.settled.Valid() {
		return b.settled.Results()
	}
	return st.run.Results(b.binding)
}

func (st *schemaSession) typedSettled(b schemaNode) bool {
	if !b.settled.Valid() {
		return false
	}
	if !b.settled.Typed() {
		st.typedReleased = true
	}
	return true
}

func (st *schemaSession) scalar(b schemaNode) xsd.ScalarResult {
	if st.typedSettled(b) {
		return b.settled.Scalar()
	}
	return st.run.Scalar(b.binding)
}

func (st *schemaSession) actualType(b schemaNode) (xsd.TypeID, bool) {
	if st.typedSettled(b) {
		return b.settled.ActualType()
	}
	return st.run.ActualType(b.binding)
}

func (st *schemaSession) attributes(b schemaNode) iter.Seq[xsd.AttributeResult] {
	if st.typedSettled(b) {
		return b.settled.Attributes()
	}
	return st.run.Attributes(b.binding)
}

// A session has one document. Only the fixed, cause-free DTD capability reason
// is eligible for this bounded representative-location summary.
type schemaDTDSummary struct {
	first NodeID
	count uint64
}

const schemaDTDSummaryBytes int64 = 320 // map, order capacity, record and bounded count text

type schemaRecord struct {
	details  int
	complete bool
}
type schemaNode struct {
	// set marks a stored state in the dense node table.
	set bool
	// binding reads a subject bound and not yet complete; settled reads it
	// once complete, when its run no longer holds it.
	binding   xsd.Binding
	settled   xsd.Settled
	available bool
	skipped   bool
	reason    Code
	cause     *DecisionRef
	// representable is set once the completed node's numeric values have been
	// checked against the model representation; unrepresentable lists the
	// values that fail.
	representable   bool
	unrepresentable []xsd.Detail
}
type schemaMeter struct{ session *Session }

func (m schemaMeter) Step(ctx context.Context, n int64) error { return m.session.step(ctx, n) }
func (m schemaMeter) Reserve(n int64) error                   { return m.session.account.Charge(BudgetBufferedBytes, n) }
func (m schemaMeter) Release(n int64) error                   { return m.session.account.Release(BudgetBufferedBytes, n) }
func (m schemaMeter) Scalar(n int64) error                    { return m.session.account.Check(BudgetScalarBytes, n) }
func (m schemaMeter) Identity(n int64) error                  { return m.session.account.Charge(BudgetIDs, n) }

// schemaSubjectBytes is the charge of the subject schemaSubject builds. The
// run keeps the subject only until the subject completes, when the bind loop
// releases it.
func schemaSubjectBytes(n *factNode) int64 {
	return int64(256) + int64(len(n.bindings()))*64 + int64(len(n.attributes))*256 + int64(len(n.children))*64
}

func (s *Session) schemaSubject(ctx context.Context, n *factNode) (xsd.Subject, error) {
	if err := s.retain(schemaSubjectBytes(n)); err != nil {
		return xsd.Subject{}, err
	}
	out := xsd.Subject{ID: xsd.SubjectID(n.header.ID), Parent: xsd.SubjectID(n.header.Parent), Name: xsd.QName{Space: n.header.Name.Space, Local: n.header.Name.Local}, Path: n.path(), Text: n.end.Scalar.Lexeme.Value, TextKnown: n.closed && n.end.Scalar.Lexeme.State == EvidenceKnown, AttributesComplete: n.closed && n.end.AttributesComplete.State == EvidenceKnown && n.end.AttributesComplete.Value, ChildrenComplete: n.closed && n.end.ChildrenComplete.State == EvidenceKnown && n.end.ChildrenComplete.Value && n.end.Order.State == EvidenceKnown && n.end.Order.Value == OrderSource}
	if s.profile.Target == TargetModel {
		out.CurrentModel = true
		out.ChildrenOrderKnown = n.closed && n.end.Order.State == EvidenceKnown && (n.end.Order.Value == OrderModelFields || n.end.Order.Value == OrderModelContent)
		out.ChildrenComplete = n.closed && n.end.ChildrenComplete.State == EvidenceKnown && n.end.ChildrenComplete.Value && out.ChildrenOrderKnown
		out.Text, out.TextKnown = "", false
		var err error
		out.Current, err = s.schemaCurrent(ctx, *n.end.Scalar.Value)
		if err != nil {
			return out, err
		}
	}
	if !n.closed && n.attributeSeal != nil {
		out.AttributesComplete = n.attributeSeal.State == EvidenceKnown && n.attributeSeal.Value
	}
	bindings := n.bindings()
	out.Namespaces = make(map[string]string, len(bindings))
	for _, b := range bindings {
		if err := s.step(ctx, 1); err != nil {
			return out, err
		}
		out.Namespaces[b.Prefix] = b.URI
	}
	out.Attributes = make([]xsd.Attribute, 0, len(n.attributes))
	for _, a := range n.attributes {
		if err := s.step(ctx, 1); err != nil {
			return out, err
		}
		if a.Presence.State == EvidenceAbsent {
			continue
		}
		if a.Presence.State != EvidenceKnown || !a.Presence.Value {
			out.AttributesComplete = false
			if a.Name.Space != xsd.XSINamespace || (a.Name.Local != "type" && a.Name.Local != "nil") {
				continue
			}
		}
		attribute := xsd.Attribute{Attr: xsd.Attr{Name: xsd.QName{Space: a.Name.Space, Local: a.Name.Local}, Value: a.Scalar.Lexeme.Value}, ValueKnown: a.Presence.State == EvidenceKnown && a.Presence.Value && a.Scalar.Lexeme.State == EvidenceKnown, NamespaceDeclaration: a.Name.Space == "http://www.w3.org/2000/xmlns/"}
		if out.CurrentModel {
			attribute.Value, attribute.ValueKnown = "", false
			var err error
			attribute.Current, err = s.schemaCurrent(ctx, *a.Scalar.Value)
			if err != nil {
				return out, err
			}
		}
		out.Attributes = append(out.Attributes, attribute)
	}
	out.Children = make([]xsd.Child, len(n.children))
	for i, ch := range n.children {
		if err := s.step(ctx, 1); err != nil {
			return out, err
		}
		out.Children[i] = xsd.Child{ID: xsd.SubjectID(ch.header.ID), Name: xsd.QName{Space: ch.header.Name.Space, Local: ch.header.Name.Local}, Path: ch.path()}
	}
	return out, nil
}

// schemaBindFrame borrows witnesses from Run until Run.Close. Only children
// owns additional backing storage; Run.Complete consumes it synchronously and
// keeps a by-value Completion, never the caller's slice.
type schemaBindFrame struct {
	node      *factNode
	use       xsd.Use
	binding   xsd.Binding
	witnesses []xsd.Witness
	next      int
	children  []xsd.Completion
	entered   bool
	// pre and depth place the node in document order for identity order
	// (windowed strategy only); offsets[i] is the number of nodes before
	// child i's subtree within the node's subtree.
	pre, depth int
	offsets    []int
}

// Fixed conservative slot envelopes (size-guarded in tests). Charge allocated
// capacity, not the number of all document nodes.
const schemaBindFrameBytes int64 = 256
const schemaBindCompletionBytes int64 = 64

type schemaBindScratch struct {
	account *Account
	frames  []schemaBindFrame
	bytes   int64
}

func (w *schemaBindScratch) reserve(count, slot int64) error {
	n, err := rationalCheckedMul(BudgetBufferedBytes, count, slot)
	if err != nil {
		return err
	}
	if _, err := allocationSize(n); err != nil {
		return err
	}
	if err := w.account.Charge(BudgetBufferedBytes, n); err != nil {
		return err
	}
	w.bytes += n
	return nil
}

func (w *schemaBindScratch) releaseBytes(n int64) {
	_ = w.account.Release(BudgetBufferedBytes, n)
	w.bytes -= n
}

func (w *schemaBindScratch) push(ctx context.Context, frame schemaBindFrame) error {
	if ctx == nil {
		return contract("context", "must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(w.frames) == cap(w.frames) {
		// The byte-size check also bounds capacity and its host-int conversion.
		capacity, err := rationalCheckedMul(BudgetBufferedBytes, int64(cap(w.frames)), 2)
		if err != nil {
			return err
		}
		capacity = max(1, capacity)
		if err := w.reserve(capacity, schemaBindFrameBytes); err != nil {
			return err
		}
		grown := make([]schemaBindFrame, len(w.frames), int(capacity))
		copy(grown, w.frames)
		oldBytes := int64(cap(w.frames)) * schemaBindFrameBytes
		clear(w.frames)
		w.frames = grown
		// Reserve the complete new allocation before dropping the old one:
		// old and new backing arrays coexist while copying.
		w.releaseBytes(oldBytes)
	}
	w.frames = append(w.frames, frame)
	return nil
}

func (w *schemaBindScratch) pop() {
	last := len(w.frames) - 1
	n := int64(cap(w.frames[last].children))*schemaBindCompletionBytes + int64(cap(w.frames[last].offsets))*8
	w.frames[last] = schemaBindFrame{}
	w.frames = w.frames[:last]
	w.releaseBytes(n)
}

func (w *schemaBindScratch) release() {
	clear(w.frames)
	w.frames = nil
	w.releaseBytes(w.bytes)
}

// schemaRootUnsupported reports a source root whose declaration or type the
// selected schema cannot establish: then no node is bound.
func (s *Session) schemaRootUnsupported() bool {
	return s.profile.Target == TargetSource && (s.root.header.Declaration.State == EvidenceUnsupported || s.root.header.Type.State == EvidenceUnsupported)
}

// ensureSchemaRun creates the session's XSD run on first use.
func (s *Session) ensureSchemaRun() error {
	state := s.schema
	if state.run != nil {
		return nil
	}
	var err error
	if s.catalog.sourceDeclarations[s.profile.ID][state.active.assembly] == xsdSourceDeclarationsV1 {
		var domain *xsd.EntityDeclarations
		if s.sourceEntities != nil {
			domain = &s.sourceEntities.domain
		}
		state.run, err = xsd.NewRunWithSourceDeclarations(state.active.kernel, schemaMeter{s}, domain)
	} else {
		state.run, err = xsd.NewRun(state.active.kernel, schemaMeter{s})
	}
	return err
}

// ensureSchemaNodes admits nodes entries for every node seen so far.
func (s *Session) ensureSchemaNodes() error {
	return s.schema.nodes.grow(s, s.totalNodes())
}

// bindSourceSchema owns the pending source-fact transition. Exact child uses
// come only from the shared grammar witness; a path or QName never guesses one.
func (s *Session) bindSourceSchema(ctx context.Context) error {
	s.accumulator.at = findingKey{stage: stageSchema}
	state := s.schema
	if state == nil || state.bound || s.root == nil {
		return nil
	}
	state.bound = true
	// The windows bound so far are now confirmed: binding the document
	// would have bound them. A rule-step or buffered-byte limit can still
	// stop binding below the root before it reaches a window that the
	// buffered engine binds later; such limits stop the two strategies at
	// different points anyway, so what a stopped run assessed may differ.
	if err := s.accumulator.commitHeld(); err != nil {
		return err
	}
	if err := s.ensureSchemaNodes(); err != nil {
		return err
	}
	if s.schemaRootUnsupported() {
		reason := s.root.header.Declaration.Reason
		if reason == "" {
			reason = s.root.header.Type.Reason
		}
		for _, id := range s.sequence {
			if err := state.nodes.put(s, id, schemaNode{reason: reason}); err != nil {
				return err
			}
		}
		return nil
	}
	if err := s.ensureSchemaRun(); err != nil {
		return err
	}
	rootUse, ok := state.active.kernel.Root(xsd.QName{Space: s.root.header.Name.Space, Local: s.root.header.Name.Local})
	if !ok {
		return contract("source schema root", "no compiled root use")
	}
	consumed := 0
	if _, err := s.bindSubtree(ctx, s.root, rootUse, 0, 0, &consumed); err != nil {
		return err
	}
	// A window is bound before its ancestors only on the evidence that their
	// witnesses will reach it. Binding that disagrees, such as a current
	// model whose ancestor ends without a known child order, cannot be
	// undone; refuse it rather than report what the buffered engine would not.
	if consumed != len(state.windows) {
		return contract("schema window", "window bound although no witness reaches it")
	}
	// An unmatched subtree remains unavailable. Preserve its exact containing
	// content failure as the causal identity when that rule was selected.
	for _, id := range s.sequence {
		if _, ok := state.nodes.get(id); ok {
			continue
		}
		n := s.node(id)
		item := schemaNode{reason: "exact-declaration-use-unavailable"}
		ancestor := s.node(n.header.Parent)
		for ancestor != nil {
			if bound, ok := state.nodes.get(ancestor.header.ID); ok {
				if bound.skipped {
					item.skipped = true
					item.reason = "wildcard-skip"
					break
				}
				if ancestor.end.Order.State == EvidenceInvalid && ancestor.end.Order.Cause != nil {
					item.cause = ancestor.end.Order.Cause
					break
				}
				if bound.cause != nil {
					item.cause = bound.cause
					break
				}
				for _, key := range s.catalog.orders[s.profile.ID] {
					p := s.catalog.plans[s.catalog.rules[key].Predicate]
					if p.kind == planXSD && p.xsdCheck == XSDCheckContent && p.schema.assembly == state.active.assembly {
						if d, found := s.lookupDecision(decisionID{key, ancestor.header.ID}); found && d.Outcome == OutcomeFail {
							item.cause = &DecisionRef{Rule: key, Subject: NodeRef{s.documentID, ancestor.header.ID}}
							break
						}
					}
				}
				break
			}
			ancestor = s.node(ancestor.header.Parent)
		}
		if err := state.nodes.put(s, id, item); err != nil {
			return err
		}
		typ := Evidence[ComponentID]{State: EvidenceUnsupported, Reason: item.reason}
		decl := Evidence[DeclarationID]{State: EvidenceUnsupported, Reason: item.reason}
		if item.cause != nil {
			typ.State, typ.Cause = EvidenceInvalid, item.cause
			decl.State, decl.Cause = EvidenceInvalid, item.cause
		}
		ownedType, err := s.retainType(typ)
		if err != nil {
			return err
		}
		ownedDeclaration, err := s.retainDeclaration(decl)
		if err != nil {
			return err
		}
		n.header.Type, n.header.Declaration = ownedType, ownedDeclaration
	}
	// Identity findings, and the findings of the rules evaluated once the
	// root closed, follow every node's binding findings whatever order the
	// nodes were bound in.
	s.accumulator.at = findingKey{stage: stageSchema, trigger: math.MaxInt64}
	identity, identityErr := state.run.IdentityPreview(ctx)
	state.identity = identity
	if err := s.recordXSDIdentityFailure(ctx); err != nil {
		return err
	}
	return identityErr
}

// bindSubtree binds top with use and every descendant its witnesses reach,
// top-down, and returns top's completion. A child that a window already
// bound contributes its kept completion, once its witness is the use the
// window bound it with, and counts in consumed. Under the windowed strategy,
// pre and depth place top in document order, and each operation's identity
// registrations take the position the operation has when the whole document
// is bound top-down.
func (s *Session) bindSubtree(ctx context.Context, top *factNode, use xsd.Use, pre, depth int, consumed *int) (xsd.Completion, error) {
	state := s.schema
	windowed := s.strategy == strategyWindowed
	scratch := schemaBindScratch{account: s.account}
	defer scratch.release()
	if err := scratch.push(ctx, schemaBindFrame{node: top, use: use, pre: pre, depth: depth}); err != nil {
		return xsd.Completion{}, err
	}
	var result xsd.Completion
	for len(scratch.frames) > 0 {
		if err := s.step(ctx, 1); err != nil {
			return result, err
		}
		f := &scratch.frames[len(scratch.frames)-1]
		if !f.entered {
			if windowed {
				offsets, err := s.subtreeOffsets(ctx, f.node, &scratch)
				if err != nil {
					return result, err
				}
				f = &scratch.frames[len(scratch.frames)-1]
				f.offsets = offsets
				state.run.SetIdentityOrder(eulerEnter(f.pre, f.depth))
			}
			subject, subjectErr := s.schemaSubject(ctx, f.node)
			if subjectErr != nil {
				return result, subjectErr
			}
			binding, bindErr := state.run.Bind(ctx, f.use, subject)
			f.binding = binding
			f.entered = true
			available := state.run.Results(binding).Binding.Applicable
			if err := state.nodes.put(s, f.node.header.ID, schemaNode{binding: binding, available: available, reason: "schema-binding-unavailable"}); err != nil {
				return result, err
			}
			// Persist proved failures before later binding, exact-value or buffer work.
			if err := s.recordXSDProvedFailures(ctx, f.node); err != nil {
				return result, err
			}
			if bindErr != nil {
				return result, bindErr
			}
			if err := s.publishSchemaFacts(ctx, f.node, f.use, binding); err != nil {
				return result, err
			}
			f.witnesses = state.run.Witnesses(binding)
			if err := scratch.reserve(int64(len(f.witnesses)), schemaBindCompletionBytes); err != nil {
				return result, err
			}
			f.children = make([]xsd.Completion, 0, len(f.witnesses))
		}
		if f.next < len(f.witnesses) {
			witness := f.witnesses[f.next]
			f.next++
			child := s.node(NodeID(witness.Child))
			if child == nil {
				return result, contract("schema witness", "unknown child occurrence")
			}
			if witness.Mode != xsd.WitnessDeclared {
				if err := state.nodes.put(s, child.header.ID, schemaNode{skipped: witness.Mode == xsd.WitnessSkip, reason: Code(witness.Mode)}); err != nil {
					return result, err
				}
				continue
			}
			if window, ok := state.windows[child.header.ID]; ok {
				if window.use != witness.Use {
					return result, contract("schema window", "window bound with another declaration than its witness")
				}
				f.children = append(f.children, window.completion)
				*consumed++
				continue
			}
			childPre, childDepth := 0, 0
			if windowed {
				childPre, childDepth = f.pre+1+f.offsets[witness.Index], f.depth+1
			}
			// No pointer into the old backing array survives a possible resize.
			f = nil
			if err := scratch.push(ctx, schemaBindFrame{node: child, use: witness.Use, pre: childPre, depth: childDepth}); err != nil {
				return result, err
			}
			continue
		}
		if windowed {
			state.run.SetIdentityOrder(eulerExit(f.pre, f.depth, f.offsets[len(f.offsets)-1]))
		}
		// A finding recorded here numbers after the node's binding findings
		// when no child finding came in between, which differs from the
		// buffered order only for a window ancestor whose completion proves
		// a failure; MusicXML's score roots and parts prove none there.
		completion, completeErr := state.run.Complete(ctx, f.binding, f.children)
		if err := s.checkRepresentable(ctx, f.node); err != nil {
			return result, err
		}
		if err := s.recordXSDProvedFailures(ctx, f.node); err != nil {
			return result, err
		}
		if completeErr != nil {
			return result, completeErr
		}
		bound := state.nodes.at(f.node.header.ID)
		settled, settleErr := state.run.Settle(ctx, f.binding, state.keepTyped)
		if settleErr != nil {
			return result, settleErr
		}
		bound.binding, bound.settled = xsd.Binding{}, settled
		if err := state.nodes.put(s, f.node.header.ID, bound); err != nil {
			return result, err
		}
		// The completed run no longer holds the subject.
		released := schemaSubjectBytes(f.node)
		_ = s.account.Release(BudgetBufferedBytes, released)
		s.retained -= released
		s.releaseSettledNodeFacts(f.node)
		f = nil
		scratch.pop()
		if len(scratch.frames) > 0 {
			parent := &scratch.frames[len(scratch.frames)-1]
			parent.children = append(parent.children, completion)
		} else {
			result = completion
		}
	}
	// The remaining causal/identity work does not need traversal storage.
	scratch.release()
	return result, nil
}

// The local QName-to-slot map needs a header and an entire first group even
// for one attribute. Larger Go maps round hints up for load factor and table
// capacity: reserve three key/value/control slots per entry, plus fixed
// header/first-group space. Payload-size guards and independent measured heap
// tests cover allocator rounding and table/directory overhead as well.
const (
	schemaAttributeIndexHeaderBytes int64 = 512
	schemaAttributeIndexSlotBytes   int64 = 128
)

func schemaAttributeIndexBytes(count int64) (int64, error) {
	slots, err := rationalCheckedMul(BudgetBufferedBytes, count, schemaAttributeIndexSlotBytes)
	if err != nil {
		return 0, err
	}
	return retainedFactSize(schemaAttributeIndexHeaderBytes, slots)
}

func (s *Session) releaseSettledNodeFacts(n *factNode) {
	if s.facts == nil || n == s.root || s.nodeCount == 0 || (s.schema != nil && s.schema.active != nil && s.schema.active.assembly != AssemblyMusicXML) {
		return
	}
	directScalarFree := s.catalog != nil && s.directScalarFree
	releaseAttrLexemes := s.schema != nil && !s.schema.keepTyped
	if n.lexemeRetainedBytes > 0 {
		s.releaseFactBytes(int64(n.lexemeRetainedBytes))
		n.lexemeRetainedBytes = 0
		n.end.Scalar.Lexeme = &s.facts.releasedLexeme
	}
	if directScalarFree && n.atomicRetainedBytes > 0 && n.end.Scalar.Value.State == EvidenceKnown && n.end.Scalar.Value.Reason == "" && n.end.Scalar.Value.Cause == nil {
		s.releaseFactBytes(int64(n.atomicRetainedBytes))
		n.atomicRetainedBytes = 0
		n.end.Scalar.Value = &s.facts.releasedAtomic
	}
	for i := range n.attributes {
		a := &n.attributes[i]
		if releaseAttrLexemes && a.Name.Space != xsd.XSINamespace && a.lexemeRetainedBytes > 0 {
			s.releaseFactBytes(int64(a.lexemeRetainedBytes))
			a.lexemeRetainedBytes = 0
			a.Scalar.Lexeme = &s.facts.releasedLexeme
		}
		if directScalarFree && a.atomicRetainedBytes > 0 && a.Scalar.Value.State == EvidenceKnown && a.Scalar.Value.Reason == "" && a.Scalar.Value.Cause == nil {
			s.releaseFactBytes(int64(a.atomicRetainedBytes))
			a.atomicRetainedBytes = 0
			a.Scalar.Value = &s.facts.releasedAtomic
		}
	}
}

func (s *Session) checkSchemaAtomic(ctx context.Context, value xsd.ScalarResult) (*Evidence[Atomic], error) {
	if !value.Known || !value.Complete {
		return s.facts.unavailableAtomic, nil
	}
	switch value.Value.Domain {
	case xsd.StringDomain, xsd.BooleanDomain:
		return &s.facts.releasedAtomic, nil
	case xsd.NumberDomain:
		number := value.Value.Number
		size := int64(max(1, len(number.Whole)))
		if len(number.Fraction) > 0 {
			size += 1 + int64(len(number.Fraction))
		}
		if number.Negative {
			size++
		}
		if err := checkExactSize(size); err != nil {
			return s.facts.unavailableAtomic, err
		}
		if err := s.account.Check(BudgetScalarBytes, size); err != nil {
			return s.facts.unavailableAtomic, err
		}
		if err := s.step(ctx, 1+size+size*(size/64)); err != nil {
			return s.facts.unavailableAtomic, err
		}
		return &s.facts.releasedAtomic, nil
	default:
		return s.facts.unavailableAtomic, nil
	}
}

func (s *Session) publishSchemaFacts(ctx context.Context, n *factNode, use xsd.Use, binding xsd.Binding) error {
	if err := s.ensureFactPool(); err != nil {
		return err
	}
	state := s.schema
	declaration := state.active.declaration(use)
	decl := Evidence[DeclarationID]{State: EvidenceUnsupported, Reason: "declaration-identity-unavailable"}
	if validDeclaration(declaration) {
		decl = Evidence[DeclarationID]{State: EvidenceKnown, Value: declaration}
	}
	typ := Evidence[ComponentID]{State: EvidenceUnsupported, Reason: "actual-type-unavailable"}
	var typeKey xsd.CacheIdentity
	if kind, known := state.run.ActualType(binding); known {
		component := state.active.component(kind)
		if validComponent(component) {
			typ = Evidence[ComponentID]{State: EvidenceKnown, Value: component}
			typeKey = kind.CacheIdentity()
		} else {
			typ = Evidence[ComponentID]{State: EvidenceUnsupported, Reason: "type-identity-unavailable"}
		}
	}
	ownedDeclaration, err := s.retainSchemaDeclaration(ctx, use.CacheIdentity(), decl)
	if err != nil {
		return err
	}
	ownedType, err := s.retainSchemaType(ctx, typeKey, typ)
	if err != nil {
		return err
	}
	n.header.Declaration, n.header.Type = ownedDeclaration, ownedType
	fullScalar := n == s.root || state.active.assembly != AssemblyMusicXML || s.nodeCount == 0 || s.catalog == nil || !s.directScalarFree
	if s.profile.Target != TargetModel {
		if fullScalar {
			scalar, err := s.schemaAtomic(ctx, state.run.Scalar(binding))
			if err != nil {
				return err
			}
			owned, err := s.retainSchemaAtomic(scalar)
			if err != nil {
				return err
			}
			n.end.Scalar.Value = owned
		} else {
			settled, err := s.checkSchemaAtomic(ctx, state.run.Scalar(binding))
			if err != nil {
				return err
			}
			n.end.Scalar.Value = settled
		}
	}
	indexBytes, err := schemaAttributeIndexBytes(int64(len(n.attributes)))
	if err != nil {
		return err
	}
	if err := s.account.Charge(BudgetBufferedBytes, indexBytes); err != nil {
		return err
	}
	// The name-to-slot index is local to publication. Only the independently
	// retained declaration/scalar facts escape; drop the map on every exit.
	var attributes map[QName]int
	defer func() {
		attributes = nil
		_ = s.account.Release(BudgetBufferedBytes, indexBytes)
	}()
	attributes = make(map[QName]int, len(n.attributes))
	for i := range n.attributes {
		if n.attributes[i].Presence.State == EvidenceAbsent {
			continue
		}
		n.attributes[i].Declaration = &s.facts.unavailableAttrDeclaration
		if s.profile.Target != TargetModel {
			n.attributes[i].Scalar.Value = s.facts.unavailableAtomic
		}
	}
	for i, a := range n.attributes {
		if err := s.step(ctx, 1); err != nil {
			return err
		}
		attributes[a.Name] = i
	}
	for result := range state.run.Attributes(binding) {
		if err := s.step(ctx, 1); err != nil {
			return err
		}
		if !result.Present {
			continue
		}
		index, exists := attributes[QName{Space: result.Name.Space, Local: result.Name.Local}]
		if !exists {
			continue
		}
		a := &n.attributes[index]
		declaration := state.active.declaration(result.Use)
		if validDeclaration(declaration) {
			key := result.Use.CacheIdentity()
			if cached := s.facts.attrDeclarations[key]; cached != nil {
				a.Declaration = cached
			} else {
				owned := Evidence[DeclarationID]{State: EvidenceKnown, Value: declaration}
				if n != s.root && s.nodeCount > 0 && key.BelongsTo(state.active.kernel) && len(s.facts.attrDeclarations) < 256 {
					charge := retainedSchemaDeclarationSlotBytes + retainedDeclarationBytes
					if s.facts.attrDeclarations == nil {
						charge += retainedSchemaCacheHeaderBytes
					}
					if s.retain(charge) == nil {
						s.internRetained += charge
						if s.facts.attrDeclarations == nil {
							s.facts.attrDeclarations = make(map[xsd.CacheIdentity]*Evidence[DeclarationID])
						}
						s.facts.attrDeclarations[key] = &owned
					}
				}
				a.Declaration = &owned
			}
		} else {
			a.Declaration = &s.facts.unavailableAttrDeclaration
		}
		if s.profile.Target != TargetModel {
			if fullScalar {
				value, err := s.schemaAtomic(ctx, result.Scalar)
				if err != nil {
					return err
				}
				if s.facts != nil && s.facts.unavailableAtomic != nil && atomicEvidenceIdentical(value, *s.facts.unavailableAtomic) {
					a.Scalar.Value = s.facts.unavailableAtomic
				} else {
					a.Scalar.Value = &value
				}
			} else {
				settled, err := s.checkSchemaAtomic(ctx, result.Scalar)
				if err != nil {
					return err
				}
				a.Scalar.Value = settled
			}
		}
	}

	return nil
}

// schemaAtomic bridges already assessed digit views, never reparses XML and
// never routes an exact source number through a host integer or float.
func (s *Session) schemaAtomic(ctx context.Context, value xsd.ScalarResult) (Evidence[Atomic], error) {
	unavailable := Evidence[Atomic]{State: EvidenceUnsupported, Reason: "typed-scalar-unavailable"}
	if !value.Known || !value.Complete {
		return unavailable, nil
	}
	atomic := Atomic{}
	switch value.Value.Domain {
	case xsd.StringDomain:
		atomic = Atomic{Kind: AtomicString, Text: value.Value.Text}
	case xsd.BooleanDomain:
		atomic = Atomic{Kind: AtomicBoolean, Text: "false"}
		if value.Value.Boolean {
			atomic.Text = "true"
		}
	case xsd.NumberDomain:
		number := value.Value.Number
		size := int64(max(1, len(number.Whole)))
		if len(number.Fraction) > 0 {
			size += 1 + int64(len(number.Fraction))
		}
		if number.Negative {
			size++
		}
		if err := checkExactSize(size); err != nil {
			return unavailable, err
		}
		if err := s.account.Check(BudgetScalarBytes, size); err != nil {
			return unavailable, err
		}
		if err := s.step(ctx, 1+size+size*(size/64)); err != nil {
			return unavailable, err
		}
		// Includes bounded big-number temporaries and their independently owned copy.
		if err := s.retain(512 + size*12); err != nil {
			return unavailable, err
		}
		whole := number.Whole
		if whole == "" {
			whole = "0"
		}
		text := whole
		if len(number.Fraction) > 0 {
			text += "." + number.Fraction
		}
		if number.Negative {
			text = "-" + text
		}
		if _, _, integer := xsd.IntegerLimits(value.Builtin); integer {
			exact, ok := new(big.Int).SetString(text, 10)
			if !ok {
				return unavailable, contract("schema integer", "invalid assessed digit view")
			}
			out, err := NewInteger(exact)
			if err != nil {
				return unavailable, err
			}
			atomic = Atomic{Kind: AtomicInteger, Integer: out}
		} else {
			exact, ok := new(big.Rat).SetString(text)
			if !ok {
				return unavailable, contract("schema decimal", "invalid assessed digit view")
			}
			out, err := NewDecimal(exact)
			if err != nil {
				return unavailable, err
			}
			atomic = Atomic{Kind: AtomicDecimal, Decimal: out}
		}
	default:
		return unavailable, nil
	}
	if err := s.retain(128 + atomicLogicalBytes(atomic)); err != nil {
		return unavailable, err
	}
	if atomic.Kind == AtomicString {
		atomic.Text = strings.Clone(atomic.Text)
	}
	return Evidence[Atomic]{State: EvidenceKnown, Value: atomic}, nil
}

func (s *Session) schemaResult(n *factNode, check XSDCheck) xsd.Result {
	state := s.schema
	bound := state.nodes.at(n.header.ID)
	if bound.skipped {
		return xsd.Result{Applicable: false, Valid: true, Complete: true}
	}
	if !bound.available {
		return xsd.Result{Applicable: true, Valid: true, Complete: false, Limitations: []xsd.Limitation{{Reason: string(bound.reason)}}}
	}
	results := state.results(bound)
	switch check {
	case XSDCheckBinding:
		return results.Binding
	case XSDCheckDeclaration:
		return results.Declaration
	case XSDCheckAttributes:
		return results.Attributes
	case XSDCheckScalar:
		return results.Scalar
	case xsdCheckRepresentable:
		if !bound.representable {
			return xsd.Result{Applicable: true, Valid: true, Complete: false, Limitations: []xsd.Limitation{{Reason: "representability-pending"}}}
		}
		return xsd.Result{Applicable: true, Valid: len(bound.unrepresentable) == 0, Complete: true, Issues: bound.unrepresentable}
	case XSDCheckContent:
		if s.profile.Target == TargetSource && n.closed && (n.end.Order.State != EvidenceKnown || n.end.Order.Value != OrderSource) {
			results.Content.Complete = false
			results.Content.Limitations = append(results.Content.Limitations, xsd.Limitation{Reason: "original-order-unavailable"})
		}
		return results.Content
	}
	return xsd.Result{}
}
func (s *Session) recordXSDProvedFailures(ctx context.Context, n *factNode) error {
	s.accumulator.at = findingKey{stage: stageSchema, trigger: int64(n.header.ID)}
	// These bounded, dependency-free rule lists were admitted and charged at
	// Begin. Looking up an already proved result must precede a new cancellation
	// or exhausted-work check; diagnostic/cache work remains checked afterwards.
	for _, check := range []XSDCheck{XSDCheckBinding, XSDCheckDeclaration, XSDCheckAttributes, XSDCheckScalar, XSDCheckContent, xsdCheckRepresentable} {
		result := s.schemaResult(n, check)
		if !result.Applicable || result.Valid {
			continue
		}
		for _, key := range s.schema.proofRules[s.schema.active.assembly][check] {
			if err := s.recordXSDResult(ctx, n, s.catalog.rules[key], result); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Session) evaluateXSD(ctx context.Context, n *factNode, r RuleDefinition, p Plan, final bool) error {
	if p.xsdCheck == XSDCheckIdentity {
		if !final {
			return nil
		}
		result := xsd.Result{Applicable: true, Valid: s.schema.identity.Valid, Complete: s.schema.identityReady && s.schema.identity.Complete, Issues: s.schema.identity.Issues}
		if s.schema.run == nil {
			result.Valid = true
		}
		if !result.Complete {
			result.Limitations = []xsd.Limitation{{Reason: "identity-scope-incomplete"}}
		}
		if !s.schema.identityReady && !result.Valid {
			result.Complete = true
		}

		return s.recordXSDResult(ctx, n, r, result)
	}
	return s.recordXSDResult(ctx, n, r, s.schemaResult(n, p.xsdCheck))
}
func (s *Session) recordXSDResult(ctx context.Context, n *factNode, r RuleDefinition, result xsd.Result) error {
	id := decisionID{r.Key, n.header.ID}
	existing, done := s.lookupDecision(id)
	previous := s.schema.recorded[id]
	d := Decision{Rule: r.Key, Subject: NodeRef{s.documentID, n.header.ID}, Outcome: OutcomePass}
	if !result.Applicable {
		d.Outcome = OutcomeNotApplicable
		d.Reason = "schema-operation-not-applicable"
	} else if !result.Valid {
		d.Outcome = OutcomeFail
		d.Reason = "xsd-constraint-violation"
	} else if !result.Complete {
		d.Outcome = OutcomeUnsupported
		d.Reason = "xsd-assessment-unavailable"
		if len(result.Limitations) > 0 {
			d.Reason = Code(result.Limitations[0].Reason)
		}
		// Missing document evidence remains Unknown even when an earlier
		// attribute contributed an unrelated unsupported operation. Select the
		// first Unknown limitation without weakening normative failure or cause
		// precedence, and meter the scan before publishing its outcome.
		for _, limitation := range result.Limitations {
			if err := s.step(ctx, 1); err != nil {
				return err
			}
			if limitation.Unknown {
				d.Outcome = OutcomeUnknown
				d.Reason = Code(limitation.Reason)
				break
			}
		}
		cause, err := s.schemaResultCause(ctx, n, s.catalog.plans[r.Predicate].xsdCheck)
		if err != nil {
			return err
		}
		if cause != nil {
			d.Outcome = OutcomeBlocked
			d.Cause = cause
		}
	}
	if done {
		// A previously proved failure can acquire further details and a permanent
		// incompleteness blocker, without counting the predicate a second time.
		if existing.Outcome != OutcomeFail || d.Outcome != OutcomeFail {
			return nil
		}
		if previous.complete && !result.Complete {
			if err := s.accumulator.blockingIncomplete(); err != nil {
				return err
			}
		}
	} else if err := s.accumulator.recordCompositeOutcome(r, d, result.Complete); err != nil {
		return err
	}
	// The verdict above precedes any diagnostic work, allocation, cancellation or
	// cache retention. Display quotas cannot erase a proved normative violation.
	for i := previous.details; i < len(result.Issues); i++ {
		if s.accumulator.diagnosticsTruncated() {
			break
		}
		if err := s.step(ctx, 1); err != nil {
			return err
		}
		issue := result.Issues[i]
		location := n.location()
		owner := s.node(NodeID(issue.Subject))
		if owner != nil {
			location = owner.location()
			if issue.Attribute != (xsd.QName{}) {
				for _, a := range owner.attributes {
					if err := s.step(ctx, 1); err != nil {
						return err
					}
					if a.Name == (QName{Space: issue.Attribute.Space, Local: issue.Attribute.Local}) {
						location = a.location()
						break
					}
				}
			}
		}
		detail := d
		detail.Reason = Code(issue.Constraint)
		detail.Actual = issue.Message
		if err := s.retain(int64(len(issue.RelatedSubjects)) * 128); err != nil {
			return err
		}
		for _, relatedID := range issue.RelatedSubjects {
			if err := s.step(ctx, 1); err != nil {
				return err
			}
			if related := s.node(NodeID(relatedID)); related != nil {
				detail.Related = append(detail.Related, related.location())
			}
		}
		if issue.EntitySequence != 0 && s.sourceEntities != nil {
			if err := s.step(ctx, 1); err != nil {
				return err
			}
			if origin := s.sourceEntities.origins[issue.EntitySequence]; origin.State == EvidenceKnown {
				if err := s.retain(128); err != nil {
					return err
				}
				detail.Related = append(detail.Related, origin.Value)
			}
		}
		if err := s.accumulator.storeDiagnostic(r, detail, location); err != nil {
			return err
		}
	}
	deferDTD := !done && len(result.Issues) == 0 && d.Outcome == OutcomeUnsupported && d.Cause == nil && d.Reason == "dtd-infoset-unavailable"
	if !done && len(result.Issues) == 0 && !deferDTD && d.Outcome != OutcomePass && d.Outcome != OutcomeNotApplicable {
		if err := s.accumulator.storeDiagnostic(r, d, n.location()); err != nil {
			return err
		}
	}
	if err := s.retain(64); err != nil {
		if deferDTD {
			s.schema.dtdOmitted = true
		}
		return err
	}
	// Only a cached failure is ever revisited (see the done branch above), so
	// other outcomes need no record; the logical charge above is unchanged.
	if d.Outcome == OutcomeFail {
		if s.schema.recorded == nil {
			s.schema.recorded = make(map[decisionID]schemaRecord)
		}
		s.schema.recorded[id] = schemaRecord{details: len(result.Issues), complete: result.Complete && (!done || previous.complete)}
	}
	if done {
		return nil
	}
	if err := s.cacheDecision(r, n, d); err != nil {
		if deferDTD {
			s.schema.dtdOmitted = true
		}
		return err
	}
	if deferDTD {
		return s.deferSourceDTDSummary(r.Key, n.header.ID)
	}
	return nil
}

func (s *Session) deferSourceDTDSummary(key RuleKey, subject NodeID) error {
	state := s.schema
	if summary, ok := state.dtdSummaries[key]; ok {
		summary.count++
		state.dtdSummaries[key] = summary
		return nil
	}
	// This is optional diagnostic storage. Do not spend a diagnostic slot yet,
	// or turn failed summary admission into a semantic assessment interruption.
	if err := s.retain(schemaDTDSummaryBytes); err != nil {
		if errors.Is(err, ErrResourceLimit) {
			state.dtdOmitted = true
			return nil
		}
		return err
	}
	if state.dtdSummaries == nil {
		state.dtdSummaries = make(map[RuleKey]schemaDTDSummary)
	}
	state.dtdSummaries[key] = schemaDTDSummary{first: subject, count: 1}
	state.dtdOrder = append(state.dtdOrder, key)
	return nil
}

func (s *Session) flushSourceDTDSummaries() error {
	state := s.schema
	if state == nil {
		return nil
	}
	// Flush after ordinary findings, even on an interrupted Finish. No healthy
	// context is needed for this already bounded diagnostic-only operation.
	for _, key := range state.dtdOrder {
		if s.accumulator.diagnosticsTruncated() {
			break
		}
		summary := state.dtdSummaries[key]
		n := s.node(summary.first)
		if n == nil {
			state.dtdOmitted = true
			continue
		}
		d := Decision{Rule: key, Subject: NodeRef{s.documentID, summary.first}, Outcome: OutcomeUnsupported, Reason: "dtd-infoset-unavailable",
			Actual: "Document-wide limitation summary covers " + strconv.FormatUint(summary.count, 10) + " selected rule evaluations; location is the first summarized occurrence."}
		if err := s.accumulator.storeDiagnostic(s.catalog.rules[key], d, n.location()); err != nil {
			return err
		}
	}
	// Setting this earlier would suppress later ordinary failure storage.
	if state.dtdOmitted {
		s.accumulator.truncateDiagnostics()
	}
	return nil
}

func (s *Session) recordXSDIdentityFailure(ctx context.Context) error {
	if s.schema.identity.Valid {
		return nil
	}
	for _, key := range s.schema.proofRules[s.schema.active.assembly][XSDCheckIdentity] {
		r := s.catalog.rules[key]
		p := s.catalog.plans[r.Predicate]
		if err := s.evaluateXSD(ctx, s.root, r, p, true); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) finalizeSourceSchema(ctx context.Context) error {
	s.accumulator.at = findingKey{stage: stageSchemaFinal}
	state := s.schema
	if state.run == nil {
		return nil
	}
	identity, err := state.run.Finalize(ctx, s.inputComplete)
	state.identity = identity
	state.identityReady = true
	if proofErr := s.recordXSDIdentityFailure(ctx); proofErr != nil {
		return errors.Join(err, proofErr)
	}
	return err
}

// schemaCurrent borrows immutable canonical number components as values. It
// never creates an XML lexeme or feeds canonical digits to lexical facets.
func (s *Session) schemaCurrent(ctx context.Context, evidence Evidence[Atomic]) (xsd.CurrentScalar, error) {
	if err := s.step(ctx, 1); err != nil {
		return xsd.CurrentScalar{}, err
	}
	if evidence.State == EvidenceAbsent {
		return xsd.CurrentScalar{Absent: true}, nil
	}
	if evidence.State != EvidenceKnown {
		return xsd.CurrentScalar{}, nil
	}
	value := evidence.Value
	out := xsd.CurrentScalar{Known: true}
	switch value.Kind {
	case AtomicString:
		out.Value = xsd.SimpleValue{Domain: xsd.StringDomain, Text: value.Text}
	case AtomicBoolean:
		out.Value = xsd.SimpleValue{Domain: xsd.BooleanDomain, Boolean: value.Text == "true"}
	case AtomicInteger, AtomicDecimal:
		text := value.Integer.String()
		if value.Kind == AtomicDecimal {
			text = value.Decimal.String()
		}
		if err := s.account.Check(BudgetScalarBytes, int64(len(text))); err != nil {
			return xsd.CurrentScalar{}, err
		}
		if err := s.step(ctx, 1+int64(len(text))*2); err != nil {
			return xsd.CurrentScalar{}, err
		}
		number := xsd.Decimal{}
		if len(text) > 0 && text[0] == '-' {
			number.Negative = true
			text = text[1:]
		}
		number.Whole = text
		if index := strings.IndexByte(text, '.'); index >= 0 {
			number.Whole, number.Fraction = text[:index], text[index+1:]
		}
		number.Whole = strings.TrimLeft(number.Whole, "0")
		number.Fraction = strings.TrimRight(number.Fraction, "0")
		number.Negative = number.Negative && (number.Whole != "" || number.Fraction != "")
		out.Value = xsd.SimpleValue{Domain: xsd.NumberDomain, Number: number}
	default:
		return xsd.CurrentScalar{}, nil
	}
	return out, nil
}

func (s *Session) schemaResultCause(ctx context.Context, n *factNode, check XSDCheck) (*DecisionRef, error) {
	if err := s.step(ctx, 1); err != nil {
		return nil, err
	}
	if bound := s.schema.nodes.at(n.header.ID); bound.cause != nil {
		return bound.cause, nil
	}
	if s.profile.Target != TargetModel {
		return nil, nil
	}
	switch check {
	case XSDCheckScalar, XSDCheckDeclaration:
		if n.end.Scalar.Value.State == EvidenceInvalid {
			return n.end.Scalar.Value.Cause, nil
		}
	case XSDCheckContent:
		if n.end.Order.State == EvidenceInvalid {
			return n.end.Order.Cause, nil
		}
		if n.end.ChildrenComplete.State == EvidenceInvalid {
			return n.end.ChildrenComplete.Cause, nil
		}
		if n.end.Scalar.Value.State == EvidenceInvalid {
			return n.end.Scalar.Value.Cause, nil
		}
	case XSDCheckAttributes:
		for _, attribute := range n.attributes {
			if err := s.step(ctx, 1); err != nil {
				return nil, err
			}
			if attribute.Scalar.Value.State == EvidenceInvalid {
				return attribute.Scalar.Value.Cause, nil
			}
		}
	}
	return nil, nil
}

// schemaEffectiveScalar exposes only the shared kernel's validated effective
// value. Current input remains separately available in the original fact slot.
func (s *Session) schemaEffectiveScalar(ctx context.Context, node NodeID, attribute QName) (Evidence[Atomic], error) {
	v, err := s.schemaEffectiveScalarAt(ctx, node, attribute)
	if err == nil && v.State != EvidenceKnown && v.State != EvidenceAbsent {
		s.speculativeScalarRead(node, attribute, v)
	}
	return v, err
}

func (s *Session) schemaEffectiveScalarAt(ctx context.Context, node NodeID, attribute QName) (Evidence[Atomic], error) {
	unknown := Evidence[Atomic]{State: EvidenceUnsupported, Reason: "schema-effective-value-unavailable"}
	if err := s.step(ctx, 1); err != nil {
		return unknown, err
	}
	if s.schema == nil || s.schema.run == nil {
		return unknown, nil
	}
	n := s.node(node)
	if n == nil {
		return unknown, nil
	}
	bound, ok := s.schema.nodes.get(node)
	if !ok || !bound.available {
		if bound.cause != nil {
			unknown.State = EvidenceInvalid
			unknown.Cause = bound.cause
		}
		return unknown, nil
	}
	if attribute == (QName{}) {
		if n.end.Scalar.Value.State == EvidenceInvalid {
			return *n.end.Scalar.Value, nil
		}
		_ = s.schema.typedSettled(bound)
		result := s.schema.results(bound)
		if !result.Scalar.Valid {
			return s.schemaInvalidValue(ctx, n, XSDCheckScalar)
		}
		if !result.Declaration.Valid {
			return s.schemaInvalidValue(ctx, n, XSDCheckDeclaration)
		}
		return s.schemaAtomic(ctx, s.schema.scalar(bound))
	}
	for _, input := range n.attributes {
		if err := s.step(ctx, 1); err != nil {
			return unknown, err
		}
		if input.Name == attribute && input.Scalar.Value.State == EvidenceInvalid {
			return *input.Scalar.Value, nil
		}
	}
	for result := range s.schema.attributes(bound) {
		if err := s.step(ctx, 1); err != nil {
			return unknown, err
		}
		if result.Name != (xsd.QName{Space: attribute.Space, Local: attribute.Local}) {
			continue
		}
		if result.Violation {
			return s.schemaInvalidValue(ctx, n, XSDCheckAttributes)
		}
		if !result.Present && !result.Scalar.Defaulted && result.Complete {
			return Evidence[Atomic]{State: EvidenceAbsent}, nil
		}
		if !result.TypeValid || !result.DeclarationValid {
			if result.Complete {
				return s.schemaInvalidValue(ctx, n, XSDCheckAttributes)
			}
			return unknown, nil
		}
		return s.schemaAtomic(ctx, result.Scalar)
	}
	return unknown, nil
}
func (s *Session) schemaInvalidValue(ctx context.Context, n *factNode, check XSDCheck) (Evidence[Atomic], error) {
	out := Evidence[Atomic]{State: EvidenceUnsupported, Reason: "schema-value-invalid"}
	for _, key := range s.schema.proofRules[s.schema.active.assembly][check] {
		if err := s.step(ctx, 1); err != nil {
			return out, err
		}
		if decision, ok := s.lookupDecision(decisionID{key, n.header.ID}); ok && decision.Outcome == OutcomeFail {
			if err := s.retain(64); err != nil {
				return out, err
			}
			out.State = EvidenceInvalid
			out.Cause = &DecisionRef{Rule: key, Subject: NodeRef{s.documentID, n.header.ID}}
			break
		}
	}
	if out.Cause == nil {
		s.speculativeInvalidRead(n, check)
	}
	return out, nil
}
func (s *Session) schemaResolveIdentity(ctx context.Context, node NodeID, attribute QName) (xsd.IdentityResolution, *DecisionRef, error) {
	value, err := s.schemaEffectiveScalar(ctx, node, attribute)
	if err != nil {
		return xsd.IdentityResolution{Status: xsd.IdentityIncomplete, Reason: "schema-reference-value-unavailable"}, nil, err
	}
	if value.State != EvidenceKnown || value.Value.Kind != AtomicString {
		return xsd.IdentityResolution{Status: xsd.IdentityIncomplete, Reason: "schema-reference-value-unavailable"}, value.Cause, nil
	}
	result, err := s.schema.run.ResolveIdentity(ctx, value.Value.Text)
	if err != nil {
		return result, nil, err
	}
	if speculated, ok := s.speculativeIdentity(value.Value.Text, result); ok {
		return speculated, nil, nil
	}
	if result.Status != xsd.IdentityMissing && result.Status != xsd.IdentityAmbiguous {
		return result, nil, nil
	}
	// Only a proved failure for this key uses the document identity decision as
	// its cause. An unrelated ID/IDREF failure cannot suppress a unique target.
	invalid, err := s.schemaInvalidValue(ctx, s.root, XSDCheckIdentity)
	return result, invalid.Cause, err
}
