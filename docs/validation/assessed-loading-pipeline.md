# Mandatory assessed-loading pipeline

Strict loading is scenario 2 of the [scenarios](../../API.md#scenarios): it
returns a valid MusicXML 4.0 structure or an error, over three
[validation lines](../../API.md#validation-lines). Line 1 is the XML decoder.
Line 2, `ProfileSourceLine`, runs while `DecodeAssessed` reads the document and
checks what the converted structure cannot show: XSD on the original bytes and
their DTD infoset, source provenance, schema hints and the numeric values the
Go model cannot hold. Line 3, direct `ProfileModelSemantics`, checks the
converted structure. `DecodeMXLAssessed` runs line 2 on the original archive
with `ProfileMXLSourceLine` (archive bytes and schema-hint pairing, rootfile
documents with `ProfileSourceLine`, no resource links) and then line 3 on the
current state of the whole converted package with `ProfileMXLModelSemantics`,
as `AssessMXLPackage` does. Lines 2 and 3 do not check the same thing, except
for the overlap `AllowedLineOverlap` lists. Until the lines were split, both
loaders ran the full `ProfileSourceSemantics` (`ProfileMXLSourceSemantics`),
which repeated 62 of the 64 rules of the model stage. The former
`DecodeAssessedWithDictionaries` was removed; its dictionary options are
`SourceOptions.Dictionaries`.
This breaks the earlier unreleased development API; these entry points did not
exist in v0.1.0. It does not widen the XML loader's profiles or change their
catalog digests, and it does not establish complete MusicXML conformance. The
MXL package profiles changed identity later, with revision 2 of the schema-hint
pairing rule.

Ordinary `Decode`, typed decode helpers and `DecodeWithOptions` remain transport
operations. `InspectXML`, `AssessModel` and the resource/MXL inspection and
assessment APIs retain their explicit-profile and data-selection contracts; an
empty profile selects their semantic profile (see
[Scenarios](../../API.md#scenarios)). `DecodeMXLAssessed` is the assessed
package decoder.

## Loading and report contract

The loaders retain one source/parser owner. Original source observation precedes
model namespace filtering, attribute projection and unknown-element skipping;
conversion uses that same stream. A recoverable mapping failure drains the same
healthy parser without resuming the failed reflection decoder. There is no reader
replay, second XML parse, or encoding the Go model back into XML for assessment.

The acceptance sequence is:

1. Validate context, profile, decode limits, budgets and dictionary configuration
   before reading input or calling a dictionary source.
2. Run line 2, `ProfileSourceLine`, on the original source while converting
   through the existing mapping path. Line 2 reads no dictionaries. Source EOF,
   line-2 acceptance, successful conversion and no earlier stream error are
   required to advance; the lenient mode advances after any line 2 without an
   operational failure.
3. Import one dictionary set for line 3, then run line 3,
   `ProfileModelSemantics`, on the actual converted Go object. A document that
   does not reach line 3 never calls the dictionary source. The
   walker uses current field/index facts directly; it does not invent source
   bytes, lexical values, namespace declarations or discarded attributes. A
   dictionary import that failed but returned a set does not stop line 3, so
   its report shows the unavailable evidence.
4. Return the document only if both reports are satisfied, conversion succeeded
   and no operation, import or close error occurred.

`DecodeResult` separates four outputs:

- `SourceLine`: the line-2 report of the original source, including the best
  partial report on interruption when available.
- `Conversion`: mapping state and bounded findings. `ConversionConverted` is not
  an exact lexical or numeric round-trip guarantee.
- `ModelLine`: the independent line-3 report of the converted model, when
  initialized. `ModelLine.Requested` can be false after an earlier failure, a
  dictionary import that refuses after line 2, or a failure to start the model
  session, including cancellation after satisfied source assessment and
  successful conversion. It cannot distinguish those cases and is never a pass.
  Once a model report exists, it is retained even if model assessment fails.
- `Document`: nonnil only on complete successful loading. It is nil for source or
  model violation, incomplete required assessment, conversion failure, operation
  failure or close failure.

On request (`DecodeAssessmentOptions.SourceValues`), `SourceValues` adds the
exact numeric values of the source, read from the same parse, with their source
and model places. It leaves the reports, the conversion and the model as they
are, and changes one verdict: a valid source whose numbers the model cannot
hold unchanged is no longer rejected for that alone. The document comes back
with a `*ProjectionError` when the model rounds a value, and a value beyond
its Go type leaves the `*ConversionError`; both match `ErrInexactProjection`.
See [exact source values](../../API.md#exact-source-values) and
[projection of valid sources](../../API.md#projection-of-valid-sources).

A source value the model cannot hold unchanged, such as an exact positive
decimal that would underflow to zero in a `float64` field, is rejected in the
source by the representability rule (`MX40-SOURCE-REPRESENTABLE-*`), so the
model stage sees the values the source assessed. With `SourceValues` the rule's
failures stay in the source report but reject only when `SourceValues` cannot
account for them: the count of elements with such a value must equal the
rule's failures, each value must be held exactly, and no other check may fail.
The model stage then sees the rounded values. The model stage remains the
assessment of the converted structure, the same as `AssessModel`. Model
locations remain field/index locations; a model-stage failure does not rewrite
the satisfied source report.

Reports and typed error causes remain independently useful. Normative violation
can match `ErrInvalidDocument`; incomplete required assessment retains
`ErrIncompleteAssessment` / `validation.IncompleteError`. Syntax, I/O,
cancellation, resource, conversion and dictionary causes remain inspectable with
`errors.Is` / `errors.As`. A proved violation and incomplete work may coexist;
diagnostic truncation cannot turn either into acceptance.

## Options and migration

`DecodeAssessed` accepts nil assessment options, an empty assessment value, or
the explicit `ProfileSourceLine`, and always selects `ProfileModelSemantics`
for line 3. `DecodeMXLAssessed` accepts an empty `Graph.Profile` or
`ProfileMXLSourceLine`, and always selects `ProfileMXLModelSemantics` for
line 3. The former `ProfileSourceSemantics` and `ProfileMXLSourceSemantics`
options are configuration errors: they remain diagnostic profiles of
`InspectXML` and `InspectMXL`. Neither model profile is
caller-replaceable. Any other profile, including
`ProfileSourceXSDPreview`, `ProfileSourceLocal`, `ProfileSourceTimeline`,
`ProfileSourceContext`, narrower internal-DTD/dictionary profiles, model/package
profiles and unknown IDs, fails configuration before I/O.

**External DOCTYPE subsets:** both assessed loaders read a DOCTYPE external
subset from the bundled official MusicXML 4.0 DTDs, selected by the official
catalog's public identifiers (MusicXML 1.0 through 4.0) or official system
identifiers, or from a caller `DTDSource` (`DecodeOptions.DTD`). No subset is
fetched. An unrecognized external subset still cannot be accepted, including
with nil or empty assessment options, and raising budgets does not remove that
authority limit. See [External DTD subsets](../../API.md#external-dtd-subsets).

With the bundled DTDs, default assessed loading accepted 140 of the 154 score and
opus files in `testdata/official` and the MusicXML test suite when measured for
this change, including the 148 test-suite files' common external DOCTYPE;
`TestAssessedLoadingCorpusMeasurement` keeps that floor. The remaining files
report genuine violations, unestablished semantic context or resource limits,
not unread-DTD evidence. The history below records the state before the bundled DTDs.

In the [PR 46 corpus review][review-corpus] of head `7e7126e9405e0731e6cefa713e801515b4874703`,
the reviewer reported that default loading changed from 153 of 157 repository
fixtures on the prior main branch to only the two DOCTYPE-free official opus
fixtures. The 148 test-suite XML files and `Chant.musicxml` were incomplete for
unread external-DTD evidence; the two larger official scores also reached a
resource limit. This is a reviewer-reported compatibility observation, not an
independent corpus run or a universal-conformance result.

Zero-value options configure the required pipeline; they do not guarantee that
a particular input is within its evidence or resource limits:

```go
result, err := musicxml.DecodeAssessed(ctx, reader, musicxml.DecodeAssessmentOptions{})
if err != nil {
    // result.SourceLine, result.Conversion and result.ModelLine retain available evidence.
    return err
}
document := result.Document
```

Callers who relied on nil assessment to load external-DOCTYPE files must use
ordinary `Decode(reader)` or `DecodeWithOptions` if they want the previous
transport/conversion behavior. These APIs do not validate the source and are not
a substitute for successful assessed loading. They retain XML/security checks,
but provide no source-and-model conformance guarantee:

```go
document, err := musicxml.DecodeWithOptions(reader, decodeOptions)
```

To retain a narrower source-only assessment, use `InspectXML` with its explicit
profile and inspect `report.Satisfied()`. For dictionary-dependent profiles, use
`InspectXML` with explicit `Dictionaries.Source` and `Selections`; with an
explicit profile and nil `Dictionaries`, `InspectXML` supplies no dictionary
evidence. This includes the source
dictionary, internal-DTD dictionary and source-sounds dictionary profiles.
Ordinary normative violations still return a report without an operation error.
A separate conversion needs its own reader; do not reuse a consumed reader.
Narrow inspection plus conversion does not provide the mandatory loader's
source-and-model acceptance guarantee or close unread external-DTD evidence.

Finite overrides remain available without selecting a different profile:

```go
options := musicxml.DecodeAssessmentOptions{
    Decode: decodeOptions,
    Assessment: &musicxml.SourceOptions{
        Budgets: budgets,
    },
}
result, err := musicxml.DecodeAssessed(ctx, reader, options)
```

`DecodeOptions` is unchanged. Existing depth/security limits still apply alongside
assessment limits. Invalid limits, budgets and contexts fail preflight. The
`DecodeResult` fields are `SourceLine` and `ModelLine`, named after the
validation lines; the earlier `Source` and `Model` fields were renamed.

## Required dictionary evidence

Only validation line 3 reads dictionaries. Default assessed loading uses
`BundledDictionarySource()` with these exact selections (the constants are in
`validation`):

| Manifest | Required relation |
| --- | --- |
| `DictionaryManifestSMuFL14Canonical` (`smufl-1.4-canonical-v1`) | `DictionaryRelationCanonicalName` (`canonical-name`) |
| `DictionaryManifestIPARepresentation2015Unicode13` (`ipa-2015-unicode13-representation-v1`) | `DictionaryRelationIPARepresentation` (`ipa-symbol-representation`) |

The IPA selection is the current representation manifest, not the legacy partial
positive manifest. A previous positive-IPA-only override must add the required
representation manifest/relation, along with canonical SMuFL; positive evidence
does not satisfy the representation selection requirement. Bundling supplies
pinned evidence; it does not turn an unproved IPA input into a negative judgment
or establish universal IPA coverage.
Standard-sound recognition and dictionary-backed rendering advice are not added
to the score semantic profiles.

`DecodeAssessed` uses the same defaults when `Assessment` or
`Assessment.Dictionaries` is nil, or when the dictionaries' `Source` is nil and
they have no selections (nil and empty slices both qualify). A typed-nil
`Source` is an explicit override and does not activate
defaults. Any explicit override must include both required manifest/relation
pairs. Other supported selections may be added; unknown, duplicate or incomplete
selections fail before input reads or callbacks.
A custom source with empty selections is an incomplete configuration.

For an explicit source, provide the required selections together:

```go
options := musicxml.DecodeAssessmentOptions{
    Assessment: &musicxml.SourceOptions{
        Dictionaries: &musicxml.DictionaryOptions{
            Source: dictionarySource,
            Selections: []validation.DictionarySelection{
                {
                    Manifest: validation.DictionaryManifestSMuFL14Canonical,
                    Relations: []validation.DictionaryRelation{
                        validation.DictionaryRelationCanonicalName,
                    },
                },
                {
                    Manifest: validation.DictionaryManifestIPARepresentation2015Unicode13,
                    Relations: []validation.DictionaryRelation{
                        validation.DictionaryRelationIPARepresentation,
                    },
                },
            },
        },
    },
}
result, err := musicxml.DecodeAssessed(ctx, reader, options)
```

The explicit source is honored, including a nil, typed-nil or unavailable source
with explicit selections. No failure triggers bundled fallback, and no component
outside the explicit selections is implicitly requested. Missing evidence remains
unavailable wherever selected checks require it; import or close errors withhold
the document even if unrelated report obligations are satisfied. The caller's
input reader is never closed. Every usable dictionary body transferred to the
importer is closed under the existing ownership contract.

Bundled data uses committed local assets and the existing bounded verifier and
importer. It needs no runtime files or network access. Any binary referencing
`DecodeAssessed` or another entry point listed under [Scenarios](../../API.md#scenarios)
embeds all five components,
even when every call supplies a custom source or different selections. Direct
use of `BundledDictionarySource` also retains all five. Options control runtime
import and assessment; they do not remove the embedded assets. Distribute these
binaries with the five notice/license files in the
[bundled-data distribution instructions][bundled-notices]. They include CC BY-SA
4.0 IPA-derived data and Unicode License v3 notices; the code's MIT license does
not replace those data terms.

## Budgets and capacity

One finite account covers both validation lines and the dictionary set.
`DecodeAssessed` and `DecodeMXLAssessed` both obtain the set only when line 3
starts, so a document that line 2 rejects in the strict mode never opens a
dictionary source. Retained source-report context stays accounted for while
the model stage runs; the model stage does not receive a fresh allowance. The
source graph and model candidate make single-pass input different from
constant-memory processing. No default resource limit is raised. Previous
source-only budget receipts do not promise capacity for the combined pipeline.

Minimal budgets of `DecodeAssessed`, found by binary search through the public
API on darwin/arm64. "Before the split" is the pipeline before the validation
lines; "lines" is `59d4536`; "batch 2" adds the verified-set cache, the
deferred import, real-layout projection accounting and shared attribute
tables, with the complete projection that was then the default; "now" adds
the default empty context selection, compact XSD state, outcome bits,
interned engine strings, the release of XSD work charges when a subject
completes, and evaluation scratch (layout formatting, navigation runs,
performance records) charged only while its rule evaluation runs; "now,
complete projection" sets `SourceOptions.Context` to
`validation.ContextFamilyAll`:

| File | Before the split | Lines | Batch 2 | Now | Now, complete projection |
| --- | --- | --- | --- | --- | --- |
| `01a-Pitches-Pitches.xml`, 31 KB | 21.69 million rule steps, 53.2 MiB buffer | 13.68 million, 34.2 MiB | 9.69 million, 27.1 MiB | 8.68 million, 6.3 MiB | 9.73 million, 21.2 MiB |
| `41c-StaffGroups.xml`, 42 KB | 24.90 million, 72.4 MiB | 15.59 million, 46.5 MiB | 11.38 million, 34.7 MiB | 10.13 million, 8.3 MiB | 11.40 million, 27.5 MiB |
| `MozartTrio.musicxml`, 95 KB | — | 31.88 million, 98.9 MiB | 26.66 million, 75.6 MiB | 23.92 million, 20.0 MiB | 26.74 million, 61.2 MiB |
| `MozaChloSample.musicxml`, 223 KB | — | 37.57 million, 109.8 MiB | 32.18 million, 84.4 MiB | 29.23 million, 21.8 MiB | 32.24 million, 66.2 MiB |

The first two load within the default budgets;
`TestStrictLoadingFitsDefaultBudgets` keeps that. The two official scores also
load with the default budgets, also packed as MXL and MozartTrio also with the
complete projection, since the default rule-step limit grows with the document:
20 million steps plus 10,000 per node, at most 1,000 per document byte
(`TestStrictLoadingOfficialScoresFitTheDefaultBudgets`). These
are logical account figures for these files, not heap measurements or general
capacity; at the end of input the charge covers the live heap
(`TestBufferedChargeCoversTheHeapAtEndOfInput`). While `Finish` evaluates
the document families, the charge it adds covers the heap it adds
(`TestFinishChargeCoversTheHeapItAdds`, on corpus, official and hostile
documents, except a document with tens of thousands of failed decisions, whose
map grows during `Finish`; its whole run is still checked) and stays within
five and a half times it (`TestFinishChargeStaysNearTheHeapItAdds`; about 4.9
times on MozartTrio). A one-off
comparison when these changes were made, not a test, found the reports
unchanged: on every corpus and official file, the reports of `DecodeAssessed`,
`DecodeMXLAssessed`, `InspectXML`, `InspectMXL`, `AssessModel`,
`AssessMXLPackage` and both graph entry points, for every profile and with the
complete projection selected, were identical to those of `9d61a8b`.

### Dictionary import cost

The required bundled selections, canonical SMuFL and the IPA representation
bundle from `BundledDictionarySource()`, are imported, verified and parsed once
per process, on a private account with the default budgets. Every later call that selects exactly them, including the
defaults of both loaders and of `InspectXML` and `AssessModel` with an empty
profile, reads the same verified set: its fingerprint and every report are those
of a fresh import. Each call is charged the set's retained storage on its
`MaxBufferedBytes` for as long as it holds the set, but none of the import
work: a few rule steps and no `MaxExternalBytes`. A failed process-wide import is
not cached; the call then imports on its own account as before.

Any other source, including a caller source that serves the same bundled
bytes, and any other selection, including the required ones in another order,
is imported on the caller's account on every call. Earlier figures for that
path, reported by the [PR 46 performance review][review-import] at reviewed head
`7e7126e9405e0731e6cefa713e801515b4874703`: about 3.08 ms, 1.55 MB allocated and
8,641 allocations per import, and, by the [same review's logical-budget
probe][review-budget], 3,279,308 rule steps and 360,428 `MaxExternalBytes`
(the embedded component bytes, though nothing is fetched). These are
reviewer-reported observations at that head, not portable minima.

An import refusal is resource incompleteness, not invalid MusicXML. In
`DecodeAssessed` it now happens after line 2, so `SourceLine` holds the
completed line-2 report.

### Context projection cost

`Report.Context` is accounted for at the heap it occupies: each record's
cloned strings and payload rounded to the allocator's size classes, and the
backing array exactly for its capacity, including the moment it grows.
`TestContextProjectionAccountingCoversItsHeap` checks on corpus documents that
the charge never falls below the measured heap. `Report.Context` is empty
unless the caller selects context families (the `Context` field of every
options type). Within budgets that admit both runs, every decision, count and
finding is the same whatever the selection; the default empty selection needs
about a third of the buffer of the complete projection (table above). A graph's resource snapshots keep
the records their package rules read whatever the selection.

### Low-level retained-report ownership

`validation.Session.FinishWithRetainedReport` finalizes the session and transfers
the already admitted `Report.Context` projection to an optional `ReportLease`,
without copying it or making a resource snapshot. No context means no lease is
needed. The loaders keep this source lease through direct model assessment; it is
a cross-package accounting seam, not another user option or a changed snapshot
API. If its bounded handle cannot be admitted, the report is incomplete and
dependent assessment cannot continue.

Low-level callers must close a nonnil lease even when finalization returns an
error. Do not copy the lease or use it concurrently. `ReportLease.Close` is safe
for nil/already-closed leases; it releases live accounting without invalidating
the returned report or refunding cumulative quotas. Caller mutations and extra
report copies remain outside this lease's admitted storage contract. See the
[ownership API](../../API.md#retained-report-ownership).

### Official-score capacity control

The unchanged original `testdata/official/MozaChloSample.musicxml` is 223,068 bytes
of UTF-16BE input, with SHA-256
`4323af5d7daa23ee3ae4fc27ff51274e98055a775824c49d3f4312f7586bc23e`.
Before the validation lines were split, on the asserted linux/amd64 migration
control, mandatory default loading reached the 64 MiB (67,108,864-byte)
buffered-byte ceiling before source EOF. It retained `SyntaxIncomplete`,
`InputComplete=false` and incomplete conversion, with the model unrequested and
no document. The error retains
both resource-limit and incomplete-assessment recognition. This is a capacity
change from the earlier narrower source-only loading contract, not a MusicXML
violation or a malformed-input claim. This exact refusal was asserted only on
amd64; the [reviewer also reproduced it on darwin/arm64 and
darwin/amd64][review-architecture]. Size-based accounting makes it
architecture-dependent.

The smaller original `testdata/official/MozartTrio.musicxml` is 94,916 bytes.
The [PR 46 reviewer][review-mozart] also observed a default 64 MiB refusal for
that fixture: 67,108,764 bytes live plus a 452-byte request exceeded 67,108,864.
In that observation source EOF and conversion were complete, but source
finalization retained a resource-limit terminal and the loader returned no
document. It is not a portable boundary. Input byte size alone cannot place the
capacity threshold above 200 KB.

With the bundled external DTD, both larger originals do their full source and
model work. Both lines accept them within the default budgets; before the
default rule-step limit grew with the document, line 3 reached its fixed 20
million steps. The focused regression
[TestSourceInternalDTDOfficialDOCTYPEsResolveBundledDTD][official-capacity-test]
accepts both with the default budgets and with `MaxBufferedBytes: 256 << 20` and
`MaxRuleSteps: 100_000_000`. `Chant.musicxml` is accepted with default budgets.
`TestSourceAssessmentAgainstSchema` exercises the same controls.

The configured allowance is fixture-specific, not a new default, a measured
minimum or a production recommendation. Earlier standalone source-semantics
observations remain in the [historical capacity receipt][capacity-history].
Logical live accounting is not heap usage or a general input-byte capacity
guarantee; the original bytes, BOM and DOCTYPE are preserved in both controls.

## Authority and acceptance boundaries

These are the existing bounded semantic profiles. Required `Unknown`, unsupported
or otherwise incomplete evidence remains an error and withholds the document.
External DTD subsets and entities are never fetched. A subset is read only from
the bundled official MusicXML DTDs or a caller DTD source; bounded processing of
actually read declarations does not add general DTD validation. Source and current-model evidence remain distinct.

Successful loading establishes only the selected intrinsic source and model
contracts. It does not establish universal MusicXML conformance, arbitrary
repeat/playback/layout behavior, author intent, linked-resource validity or MXL
package acceptance. Use the separate explicit resource/package APIs for their
bounded obligations. See the
[semantic composition scope](semantic-composition-scope.md) and
[public API](../../API.md#mandatory-assessed-loading).

Historical profile-identity tables, design proposals, measurements and execution
receipts remain evidence for their stated revisions. They do not verify this
later loading migration; verification must use the changed tree.

[review-corpus]: https://github.com/go-muse/musicxml/pull/46#discussion_r4302240891
[review-import]: https://github.com/go-muse/musicxml/pull/46#discussion_r4302240900
[review-budget]: https://github.com/go-muse/musicxml/pull/46#discussion_r4302240905
[review-architecture]: https://github.com/go-muse/musicxml/pull/46#discussion_r4302240930
[review-mozart]: https://github.com/go-muse/musicxml/pull/46#discussion_r4302240934
[bundled-notices]: ../../THIRD_PARTY_NOTICES.md#embedded-copies-of-the-pinned-dictionary-data
[capacity-history]: resource-fragment-budget-evidence.md#official-utf-16be-sample-and-standalone-composition

[official-capacity-test]: ../../source_dtd_no_fetch_review_test.go#L67
