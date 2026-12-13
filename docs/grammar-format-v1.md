# Grammar Format v1 Specification

This document specifies the binary wire format, decompression safety limits,
structural validation rules, versioning axes, and content-identity contract for
`gotreesitter` grammar blobs (`.bin` files).

Every constant, magic header, byte layout, and check below is enforced by
`internal/engine/load_language.go`,
`internal/engine/load_language_validate.go`,
`internal/engine/language_blob_version_header.go`,
`internal/engine/language_blob_encode.go`,
`internal/engine/language_blob_envelope.go`,
`internal/engine/large_state_gotos_trailer.go`, and
`internal/lexrun/blob_end.go`.

## Overview: layered wire layout

`gotreesitter.EncodeLanguageBlob` and `gotreesitter.EncodeLanguageBlobWithGenerator`
compose optional outer layers around a gzip-compressed `encoding/gob` payload.
`gotreesitter.LoadLanguage` unwraps layers strictly from outside in, failing
closed on unknown versions, unknown flags, truncation, or trailing bytes:

```text
┌─────────────────────────────────────────────────────────────────────────┐
│ 1. Outer Version Header (optional on legacy blobs; always written now) │
│    Magic: "GTSVER1\x00" (8 B) | SchemaVersion (u16 BE = 1)             │
│    MinRuntimeVersion (u32 BE) | GeneratorVersionLen (u16 BE)           │
│    GeneratorVersion (UTF-8 bytes)                                      │
├─────────────────────────────────────────────────────────────────────────┤
│ 2. Optional Lexer End-State Extension (only if end states marked)      │
│    Magic: "GTSLEX\x01\x00" (8 B) | Count (u32 BE)                      │
│    StateIndices[Count] (u32 BE each, strictly increasing)              │
│    Requires MinRuntimeVersion >= 2                                     │
├─────────────────────────────────────────────────────────────────────────┤
│ 3. Optional LargeStateGotos Envelope (only if LargeStateGotos != empty)│
│    Magic: "GTSBLOB\x00" (8 B) | Version (u16 BE = 1)                   │
│    Flags (u16 BE = 1) | PayloadLength (u64 BE)                         │
├─────────────────────────────────────────────────────────────────────────┤
│ 4. Gzip Stream (magic 0x1f 0x8b, bounded by MaxDecompressedBlobSize)   │
│    Decompressed bytes:                                                 │
│      a. gob-encoded Language struct                                    │
│         (LargeStateGotos cleared when layer 3 is present)              │
│      b. [only if layer 3 present] gob-encoded []largeStateGotoPair     │
│         sorted ascending by Key                                        │
└─────────────────────────────────────────────────────────────────────────┘
```

All multi-byte integer fields in layers 1–3 use **big-endian** byte order.
(The gzip `ISIZE` trailer at the end of layer 4 follows RFC 1952 and is
little-endian.)

## Layer 1: Outer version header (`GTSVER1\0`)

Defined in `internal/engine/language_blob_version_header.go` and exposed through
`gotreesitter.WrapLanguageBlobVersionHeader` and
`gotreesitter.UnwrapLanguageBlobVersionHeader`.

| Offset | Size | Type | Field | Contract |
| --- | --- | --- | --- | --- |
| `0` | 8 | `[8]byte` | Magic | `{'G','T','S','V','E','R','1',0}` (`"GTSVER1\x00"`) |
| `8` | 2 | `uint16` BE | `SchemaVersion` | Must equal `1`; other values fail closed |
| `10` | 4 | `uint32` BE | `MinRuntimeVersion` | Must be `<= BlobRuntimeVersion` (`2`); higher values fail closed with an upgrade error |
| `14` | 2 | `uint16` BE | `GeneratorVersionLen` | Byte length of `GeneratorVersion` (`0..65535`) |
| `16` | `N` | raw bytes | `GeneratorVersion` | Producer identity stored as a Go `string` with no UTF-8 validation enforced on decode (default: `DefaultBlobGeneratorVersion = "gotreesitter"`, or e.g. `"ts2go"`) |
| `16+N` | rest | `[]byte` | Inner payload | Passed to Layer 2 |

### Headerless legacy blobs

If the input bytes do not start with `"GTSVER1\x00"`,
`UnwrapLanguageBlobVersionHeader` returns the input unchanged with
`LanguageBlobInfo{HasHeader: false}` (all fields zero). `LoadLanguage` continues
to decode headerless blobs for backward compatibility. Callers that want to
require versioned headers can inspect `lang.BlobInfo().HasHeader`.

`(*Language).BlobInfo()` returns:

```go
type LanguageBlobInfo struct {
    HasHeader         bool
    SchemaVersion     uint16
    GeneratorVersion  string
    MinRuntimeVersion uint32
}
```

For languages constructed in memory without `LoadLanguage` (such as direct
`grammargen.GenerateLanguage` calls), `BlobInfo()` returns the zero value
(`HasHeader == false`).

### Runtime blob compatibility version (`BlobRuntimeVersion`)

`gotreesitter.BlobRuntimeVersion` is currently **`2`**:

- **Version `1`** (`baseBlobRuntimeVersion`): Standard headered blob carrying a
  gzip-compressed `Language` gob stream (with or without the `GTSBLOB\0`
  envelope).
- **Version `2`** (`lexrun.BuiltinEndBlobRuntimeVersion`): Adds the optional
  `GTSLEX\x01\x00` unconditional lexer end-state extension.

`EncodeLanguageBlobWithGenerator` sets `MinRuntimeVersion` to the lowest version
needed by the features present in the blob (`1` when no lexer end states are
marked; `2` when one or more end states are marked).

## Layer 2: Optional lexer end-state extension (`GTSLEX\x01\x00`)

Defined in `internal/lexrun/blob_end.go`. Some grammars have main-DFA lexer
states that accept the built-in end token unconditionally before EOF (configured
via `(*Language).SetLexerEndStates` and queried via
`(*Language).LexerStateAcceptsEndBeforeEOF`).

When marked states are present, `EncodeLanguageBlobWithGenerator` prepends this
frame between the `GTSVER1\0` header and Layer 3/4 and raises
`MinRuntimeVersion` to `2`:

| Offset | Size | Type | Field | Contract |
| --- | --- | --- | --- | --- |
| `0` | 8 | `[8]byte` | Magic | `{'G','T','S','L','E','X',1,0}` (`"GTSLEX\x01\x00"`) |
| `8` | 4 | `uint32` BE | `Count` | Number of state indices; must be `> 0` and `4*Count < remainingPayloadLen` |
| `12` | `4*Count` | `[]uint32` BE | `States` | Main `LexStates` indices in strictly increasing order (`States[i-1] < States[i]`) |
| `12+4*Count` | rest | `[]byte` | Inner payload | Passed to Layer 3 |

Decode checks (all fail closed):

1. `blobInfo.MinRuntimeVersion` must be at least `2` (so a headerless blob with
   `MinRuntimeVersion == 0` cannot carry `GTSLEX\x01\x00`).
2. `States` must be strictly increasing and non-empty.
3. Every state index must satisfy `index < len(lang.LexStates)` and reference a
   state without an existing acceptance (`AcceptToken == 0 && !Skip && !AcceptEOF`).

## Layer 3: Optional `LargeStateGotos` envelope (`GTSBLOB\0`)

Defined in `internal/engine/language_blob_envelope.go` and
`internal/engine/large_state_gotos_trailer.go`, and exposed through
`WrapLanguageBlobEnvelope`, `UnwrapLanguageBlobEnvelope`,
`EncodeLargeStateGotosTrailer`, and `DecodeLargeStateGotosTrailer`.

Go's `encoding/gob` iterates `map` fields in randomized order, which would make
repeated encodes of a `Language` with a non-empty `LargeStateGotos` map
(`map[uint64]StateID`) non-deterministic. To guarantee byte-identical output
while failing closed on decoders that predate trailer support:

- When `len(lang.LargeStateGotos) == 0`, Layer 3 is omitted and the payload
  starts directly with gzip bytes (`0x1f 0x8b`).
- When `len(lang.LargeStateGotos) > 0`, `EncodeLanguageBlobWithGenerator` clears
  `LargeStateGotos` on a shallow copy before gob-encoding `Language`, appends a
  sorted gob trailer inside the same gzip stream, and wraps the gzip bytes in a
  20-byte `GTSBLOB\0` envelope:

| Offset | Size | Type | Field | Contract |
| --- | --- | --- | --- | --- |
| `0` | 8 | `[8]byte` | Magic | `{'G','T','S','B','L','O','B',0}` (`"GTSBLOB\x00"`) |
| `8` | 2 | `uint16` BE | `Version` | Must equal `1` |
| `10` | 2 | `uint16` BE | `Flags` | Must equal `1` (`LargeStateGotos` trailer present) |
| `12` | 8 | `uint64` BE | `PayloadLength` | Must equal exact remaining byte count (rejects truncation and trailing bytes) |
| `20` | `PayloadLength` | `[]byte` | Gzip payload | Must begin with gzip magic `0x1f 0x8b` |

### Sorted `LargeStateGotos` trailer

Inside the decompressed byte buffer (read via `*bytes.Reader`, never directly
from a streaming `gzip.Reader` so gob cannot read ahead past the first message
boundary), the trailer immediately follows the gob-encoded `Language` message as
a second self-contained gob message of:

```go
type largeStateGotoPair struct {
    Key    uint64  // (uint64(state) << 32) | uint64(symbol)
    Target StateID
}
```

Entries are sorted ascending by `Key`. On decode:

- `expectsTrailer == true` (envelope present) requires a non-empty decoded
  trailer.
- `expectsTrailer == false` (no envelope) rejects any non-empty trailer.
- Any unread bytes remaining after decoding the trailer fail closed.

## Layer 4: Gzip stream, size caps, and structural validation

### Decompression bounds (`ReadAllGzipWithSizeHint`)

`LoadLanguage` decompresses Layer 4 through `gotreesitter.ReadAllGzipWithSizeHint`:

- **`MaxDecompressedBlobSize`** (mutable package variable, default
  **`64 MiB` / `67,108,864` bytes**): Hard upper bound enforced via
  `io.LimitedReader` regardless of gzip `ISIZE`. Exceeding it returns a wrapped
  `gotreesitter.ErrDecompressedBlobTooLarge` (test with `errors.Is`). Setting
  `MaxDecompressedBlobSize <= 0` falls back to the 64 MiB default. Embedders
  that intentionally ship a larger grammar may raise `MaxDecompressedBlobSize`
  before calling `LoadLanguage`.
- **Gzip `ISIZE` pre-allocation hint cap (`gzipSizeHintCap = 512 MiB`)**: When
  the gzip stream's trailing 4-byte little-endian `ISIZE` satisfies
  `0 < isize < 512 MiB` (strictly less than `512 MiB`) and
  `isize <= MaxDecompressedBlobSize`, the destination slice is pre-allocated to
  avoid doubling churn during `io.ReadAll`. Untrusted or oversized `ISIZE`
  values fall back to buffered reads still strictly capped by
  `MaxDecompressedBlobSize`.

### Structural validation (`validateDecodedLanguage`)

Before `LoadLanguage` returns a `*Language`, it validates structural bounds so
malformed or adversarial blobs fail at load time instead of panicking during
parsing:

- All table counts (`SymbolCount`, `TokenCount`, `ExternalTokenCount`,
  `StateCount`, `LargeStateCount`, `FieldCount`, `ProductionIDCount`) must be
  `<= 4,000,000` (`maxSaneLanguageTableCount`).
- `SymbolCount`, `TokenCount`, the lengths of `SymbolNames` and
  `SymbolMetadata`, and the symbol-plus-alias range must also be
  `<= 65,534` (`maxOrdinarySymbolCount`; symbol 65535 is the error
  symbol and 65534 is reserved for error repetition).
- `TokenCount <= SymbolCount` and `LargeStateCount <= StateCount`.
- `SymbolNames` and `SymbolMetadata` lengths, `ExternalSymbols`,
  `SupertypeSymbols`, `ReservedWords`, and `AliasSequences` indices stay in
  bounds.
- `StateCount <= len(LexModes)` (when both are non-empty), `LexModes` indices
  into `LexStates` (supporting widened 32-bit `LexStateID` /
  `AfterWhitespaceLexStateID`) and `ExternalLexStates` stay in bounds, and all
  `LexStates` `AcceptToken`, `Default`, `EOF`, and `Transitions[j].NextState`
  indices stay in bounds.
- `ParseTable`, `SmallParseTable` / `SmallParseTableMap` group headers and
  symbols, `LargeStateGotos` `(state, symbol) -> target` entries, and
  `ParseActions` shift/recover targets, reduce symbols, and action types stay in
  bounds.

After validation, `LoadLanguage` runs `InferGeneratedRepeatAuxMetadata(lang)` to
populate `SymbolMetadata.GeneratedRepeatAux` on older blobs that predate that
field.

### Loader entry points

- **`gotreesitter.LoadLanguage(data []byte)`**: Decodes and validates the blob
  with no registry dependency (running `InferGeneratedRepeatAuxMetadata`).
  Recommended for standalone custom DSL blobs.
- **`grammars.LoadLanguage(name string, data []byte)`**: Decodes through
  `decodeLanguageBlobData` (the same compaction and repairs as the
  built-in loaders below), then calls `AttachLanguageSupport(name, lang)`
  to attach the registered external scanner and external lex states for
  `name`.
- **Built-in embedded language loaders** (`grammars.<Lang>Language()`,
  `grammars/<name>.Language()`): Decode embedded blobs through
  `decodeLanguageBlobData`, which additionally runs table compaction,
  `repairNoLookaheadLexModes`, sidecar ABI 15 reserved-word table attachment
  (`attachReservedWordsForBlob`), and built-in decode repairs before attaching
  the registered external scanner and external lex states.

## Orthogonal versioning: Grammar ABI (`LanguageVersion`)

`Language.LanguageVersion` (returned by `Language.Version()`) is independent of
`SchemaVersion` and `BlobRuntimeVersion`:

| Constant | Value | Meaning |
| --- | --- | --- |
| `MinCompatibleLanguageVersion` | `13` | Minimum supported tree-sitter grammar ABI version |
| `RuntimeLanguageVersion` | `15` | Maximum supported tree-sitter grammar ABI version |

`(*Language).CompatibleWithRuntime()` checks
`v == 0 || (v >= MinCompatibleLanguageVersion && v <= RuntimeLanguageVersion)`
(an unspecified `0` is treated as compatible). `Language.Metadata`
(`MajorVersion`, `MinorVersion`, `PatchVersion`) carries the grammar's own ABI
15+ semantic version.

`CompatibleWithRuntime()` verifies grammar ABI compatibility only; it does not
replace `BlobInfo().MinRuntimeVersion` or `GrammarBlobSHA256()`.

## Content identity (`GrammarBlobSHA256`)

`LoadLanguage` computes `sha256.Sum256(data)` over the exact compressed input
bytes passed to `LoadLanguage` (including any outer headers or envelopes) and
exposes it via:

```go
sum, ok := lang.GrammarBlobSHA256()
```

- `ok` is `true` for every `Language` decoded by `LoadLanguage` and `false` for
  in-memory languages constructed without a blob.
- `GrammarBlobSHA256()` is the exact identity used for downstream pinning and
  for `internal/ccore` certification records in
  [`testdata/ccore_certificates.json`](../testdata/ccore_certificates.json).
- `BlobInfo()` is informational metadata (two different blobs can share the same
  `GeneratorVersion` and `MinRuntimeVersion`); always compare
  `GrammarBlobSHA256()` when verifying exact grammar provenance.

## Gob schema evolution and regeneration guidance

Because the inner payload uses Go's `encoding/gob`:

- Removed exported fields from older blobs are ignored safely on decode.
- Newly added exported fields decode as their Go zero values on older blobs.
- Whenever a new feature cannot safely default to zero on an older runtime, the
  format increments `BlobRuntimeVersion` (or adds a dedicated fail-closed magic
  wrapper like `GTSLEX\x01\x00` or `GTSBLOB\0`) so older runtimes reject the
  blob cleanly instead of silently misparsing.

Custom grammar authors embedding `.bin` blobs should check in their source
`grammar.json` alongside the blob and regenerate blobs with the same
`gotreesitter` module version linked by their binary (see
[authoring-languages.md](authoring-languages.md#blob-provenance-discipline)).
