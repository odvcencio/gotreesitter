package engine

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/odvcencio/gotreesitter/internal/lexrun"
)

var gzipReaderPool sync.Pool

func acquireGzipReader(r io.Reader) (*gzip.Reader, error) {
	if pooled, ok := gzipReaderPool.Get().(*gzip.Reader); ok {
		if err := pooled.Reset(r); err != nil {
			gzipReaderPool.Put(pooled)
			return nil, err
		}
		return pooled, nil
	}
	return gzip.NewReader(r)
}

func releaseGzipReader(gzr *gzip.Reader) {
	_ = gzr.Close()
	gzipReaderPool.Put(gzr)
}

// LoadLanguage deserializes a compressed grammar blob into a Language.
// Blobs are produced by EncodeLanguageBlob, grammargen.Generate, or the
// grammar build toolchain. This is the only function needed at runtime to load
// pre-compiled grammars — no grammargen import required. It accepts legacy
// gzip blobs and version-enveloped trailer-bearing blobs.
func LoadLanguage(data []byte) (*Language, error) {
	lang, blobInfo, err := decodeLanguageBlobInner(data)
	if err != nil {
		return nil, err
	}
	if err := validateDecodedLanguage(lang); err != nil {
		return nil, fmt.Errorf("decode language: %w", err)
	}
	lang.grammarBlobSHA256 = sha256.Sum256(data)
	lang.grammarBlobSHA256Valid = true
	lang.blobInfo = blobInfo
	InferGeneratedRepeatAuxMetadata(lang)
	markExtraEndStates(lang)

	return lang, nil
}

// DecodeLanguageBlobContent decodes a grammar blob's table content without
// running load-time validation, per-blob SHA-256 stamping, or the additions that
// LoadLanguage makes to older files.
// It is used by grammargen and repack tooling to assert table-for-table equality
// across blob encodings.
func DecodeLanguageBlobContent(data []byte) (*Language, error) {
	lang, _, err := decodeLanguageBlobInner(data)
	if err != nil {
		return nil, err
	}
	return lang, nil
}

func decodeLanguageBlobInner(data []byte) (*Language, LanguageBlobInfo, error) {
	enveloped, blobInfo, err := UnwrapLanguageBlobVersionHeader(data)
	if err != nil {
		return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: %w", err)
	}

	enveloped, endStates, err := lexrun.UnwrapBuiltinEndStates(enveloped)
	if err != nil {
		return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: %w", err)
	}
	if len(endStates) != 0 && blobInfo.MinRuntimeVersion < lexrun.BuiltinEndBlobRuntimeVersion {
		return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: lexer end metadata requires blob runtime version %d", lexrun.BuiltinEndBlobRuntimeVersion)
	}

	if compressedV3, isV3, err := UnwrapLanguageBlobV3(enveloped); err != nil {
		return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: %w", err)
	} else if isV3 {
		gzr, err := acquireGzipReader(bytes.NewReader(compressedV3))
		if err != nil {
			return nil, LanguageBlobInfo{}, fmt.Errorf("open gzip: %w", err)
		}
		defer releaseGzipReader(gzr)

		raw, err := ReadAllGzipWithSizeHint(gzr, compressedV3)
		if err != nil {
			return nil, LanguageBlobInfo{}, fmt.Errorf("read gzip: %w", err)
		}
		lf, err := DecodeLanguageBlobV3Payload(raw)
		if err != nil {
			return nil, LanguageBlobInfo{}, fmt.Errorf("decode language v3: %w", err)
		}
		var lang *Language
		if langHost != nil && langHost.NewHostLanguage != nil {
			lang = langHost.NewHostLanguage(lf)
		} else {
			lang = NewLanguage(lf)
		}
		if err := lang.SetLexerEndStates(endStates); err != nil {
			return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: %w", err)
		}
		return lang, blobInfo, nil
	}

	compressed, expectsTrailer, err := UnwrapLanguageBlobEnvelope(enveloped)
	if err != nil {
		return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: %w", err)
	}
	gzr, err := acquireGzipReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, LanguageBlobInfo{}, fmt.Errorf("open gzip: %w", err)
	}
	defer releaseGzipReader(gzr)

	raw, err := ReadAllGzipWithSizeHint(gzr, compressed)
	if err != nil {
		return nil, LanguageBlobInfo{}, fmt.Errorf("read gzip: %w", err)
	}

	br := bytes.NewReader(raw)
	var lang *Language
	if langHost != nil && langHost.DecodeGob != nil {
		lang, err = langHost.DecodeGob(br)
		if err != nil {
			return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: %w", err)
		}
	} else {
		var lf LanguageFields
		if err := gob.NewDecoder(br).Decode(&lf); err != nil {
			return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: %w", err)
		}
		lang = NewLanguage(&lf)
	}
	restoreSymbolNames(lang.symbolNames(), lang.symbolMetadata())
	foldLexStates(lang.lexStates())
	foldLexStates(lang.keywordLexStates())
	trailer, err := DecodeLargeStateGotosTrailer(br)
	if err != nil {
		return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: %w", err)
	}
	if expectsTrailer && len(trailer) == 0 {
		return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: envelope requires a non-empty large-state-gotos trailer")
	}
	if !expectsTrailer && len(trailer) != 0 {
		return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: large-state-gotos trailer requires a versioned envelope")
	}
	if trailer != nil {
		lang.setLargeStateGotos(trailer)
	}
	if err := lang.SetLexerEndStates(endStates); err != nil {
		return nil, LanguageBlobInfo{}, fmt.Errorf("decode language: %w", err)
	}
	return lang, blobInfo, nil
}

// MaxDecompressedBlobSize is the hard ceiling ReadAllGzipWithSizeHint (and
// therefore LoadLanguage) enforces on the decompressed size of a gzip
// grammar blob, regardless of what the ISIZE trailer claims or how much data
// the gzip stream actually contains. It guards against a decompression bomb:
// a small compressed blob that decodes to an unbounded stream, whether
// because ISIZE lies (ISIZE is only the true size mod 2^32) or because the
// stream really is that large.
//
// The default is set to roughly 4x the largest legitimate shipped grammar
// blob's decompressed size (Swift, ~16.1 MiB as of v0.43.1, after
// grammargen's lex-state minimization brought its LexStates table down from
// 63,150 to 2,067 entries — see grammars/language_memory_ceiling_test.go for
// the retained-heap figure and grammargen/dfa_minimize.go for the fix). That
// leaves headroom for grammar growth while still catching a bogus or
// adversarial stream long before it could exhaust available memory.
//
// This is a package-level variable, not a constant, so an embedder that
// legitimately ships a larger grammar can raise it before calling
// LoadLanguage. Lowering it below the largest blob actually loaded turns
// that blob's LoadLanguage call into an error.
var MaxDecompressedBlobSize int64 = 64 * 1024 * 1024 // 64 MiB

// gzipSizeHintCap bounds the ISIZE-derived pre-allocation in
// ReadAllGzipWithSizeHint: an ISIZE hint at or above this value is treated as
// untrustworthy for pre-sizing purposes (but the read itself is still capped
// by MaxDecompressedBlobSize either way, via the LimitReader below).
const gzipSizeHintCap = 512 * 1024 * 1024 // 512 MB

// ErrDecompressedBlobTooLarge is returned (wrapped, with the offending size
// and the active limit) by ReadAllGzipWithSizeHint, and so by LoadLanguage,
// when a gzip stream's decompressed content would exceed
// MaxDecompressedBlobSize. Test for this condition with errors.Is.
var ErrDecompressedBlobTooLarge = errors.New("gzip stream exceeds the decompressed-size limit")

// ReadAllGzipWithSizeHint reads all of r — an open gzip.Reader positioned at
// the start of the member whose raw (still-compressed) bytes are compressed
// — into memory, pre-sizing the destination buffer from the gzip ISIZE
// trailer (the last 4 bytes of compressed) instead of letting io.ReadAll grow
// the buffer by repeated doubling. ISIZE is the uncompressed size mod 2^32,
// which is exact for every blob under 4 GB; grammar blobs are always far
// smaller. Falls back to plain buffered reads when the hint is missing,
// zero, or exceeds gzipSizeHintCap.
//
// Every code path here is bounded by MaxDecompressedBlobSize: r is always
// wrapped in an io.LimitReader before any read happens, so neither the
// ISIZE-preallocated fast path nor the fallback path can be tricked into an
// unbounded read by a corrupt or adversarial ISIZE trailer or an oversized
// gzip stream. Reading more than MaxDecompressedBlobSize returns
// ErrDecompressedBlobTooLarge.
//
// This matters at grammar-load time: io.ReadAll's doubling growth roughly
// doubles peak transient allocation versus the final size, and for the
// largest shipped grammar blobs that transient churn is measured in tens of
// MB (observed via alloc-space pprof on Language() calls), which is what
// actually trips container memory limits even though the final retained
// Language is smaller.
func ReadAllGzipWithSizeHint(r io.Reader, compressed []byte) ([]byte, error) {
	limit := currentMaxDecompressedBlobSize()
	if limit <= 0 {
		limit = 64 * 1024 * 1024
	}
	limited := &io.LimitedReader{R: r, N: limit + 1}

	if len(compressed) >= 4 {
		isize := int64(binary.LittleEndian.Uint32(compressed[len(compressed)-4:]))
		if isize > 0 && isize < gzipSizeHintCap && isize <= limit {
			bufCap := isize + 1
			if bufCap > limit+1 {
				bufCap = limit + 1
			}
			raw := make([]byte, bufCap)
			total := 0
			for {
				if total == len(raw) {
					if int64(total) > limit {
						return nil, fmt.Errorf("%w: exceeded %d bytes", ErrDecompressedBlobTooLarge, limit)
					}
					rest, readErr := io.ReadAll(limited)
					if readErr != nil {
						return nil, readErr
					}
					raw = append(raw[:total], rest...)
					if int64(len(raw)) > limit {
						return nil, fmt.Errorf("%w: exceeded %d bytes", ErrDecompressedBlobTooLarge, limit)
					}
					return raw, nil
				}
				n, readErr := limited.Read(raw[total:])
				total += n
				if int64(total) > limit {
					return nil, fmt.Errorf("%w: exceeded %d bytes", ErrDecompressedBlobTooLarge, limit)
				}
				if readErr == io.EOF {
					return raw[:total], nil
				}
				if readErr != nil {
					return nil, readErr
				}
			}
		}
	}

	raw, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("%w: exceeded %d bytes", ErrDecompressedBlobTooLarge, limit)
	}
	return raw, nil
}
