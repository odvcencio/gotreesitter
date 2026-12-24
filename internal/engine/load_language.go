package engine

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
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

// LoadLanguage reads a grammar file, as EncodeLanguageBlob and
// grammargen.Generate return it. It also reads the files of older versions.
func LoadLanguage(data []byte) (*Language, error) {
	f, info, err := decodeLanguageBlob(data)
	if err != nil {
		return nil, err
	}
	if err := validateDecodedLanguage(NewLanguage(f)); err != nil {
		return nil, fmt.Errorf("decode language: %w", err)
	}
	InferGeneratedRepeatAuxMetadata(f)
	markExtraEndStates(f)
	lang := NewHostedLanguage(f)
	lang.grammarBlobSHA256 = sha256.Sum256(data)
	lang.grammarBlobSHA256Valid = true
	lang.blobInfo = info
	return lang, nil
}

// DecodeLanguageBlobContent reads a grammar file without the checks of
// LoadLanguage and without what that adds to older files, for comparing files.
func DecodeLanguageBlobContent(data []byte) (*LanguageFields, error) {
	f, _, err := decodeLanguageBlob(data)
	return f, err
}

func decodeLanguageBlob(data []byte) (*LanguageFields, LanguageBlobInfo, error) {
	fail := func(what string, err error) (*LanguageFields, LanguageBlobInfo, error) {
		return nil, LanguageBlobInfo{}, fmt.Errorf("%s: %w", what, err)
	}
	payload, info, err := unwrapLanguageBlobVersionHeader(data)
	if err != nil {
		return fail("decode language", err)
	}
	payload, endStates, err := lexrun.UnwrapBuiltinEndStates(payload)
	if err != nil {
		return fail("decode language", err)
	}
	if len(endStates) != 0 && info.MinRuntimeVersion < lexrun.BuiltinEndBlobRuntimeVersion {
		return fail("decode language", fmt.Errorf("lexer end metadata requires blob runtime version %d", lexrun.BuiltinEndBlobRuntimeVersion))
	}
	compressed, isV3, err := unwrapLanguageBlobV3(payload)
	expectsGotos := false
	if err == nil && !isV3 {
		compressed, expectsGotos, err = unwrapLanguageBlobEnvelope(payload)
	}
	if err != nil {
		return fail("decode language", err)
	}

	gzr, err := acquireGzipReader(bytes.NewReader(compressed))
	if err != nil {
		return fail("open gzip", err)
	}
	defer releaseGzipReader(gzr)
	raw, err := readAllGzipWithSizeHint(gzr, compressed)
	if err != nil {
		return fail("read gzip", err)
	}
	var f *LanguageFields
	if isV3 {
		f, err = decodeLanguageFieldsV3(raw)
	} else {
		f, err = decodeGobLanguage(raw, expectsGotos)
	}
	if err != nil {
		return fail("decode language", err)
	}
	if err := f.SetLexerEndStates(endStates); err != nil {
		return fail("decode language", err)
	}
	return f, info, nil
}

// MaxDecompressedBlobSize is the hard ceiling readAllGzipWithSizeHint (and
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
// readAllGzipWithSizeHint: an ISIZE hint at or above this value is treated as
// untrustworthy for pre-sizing purposes (but the read itself is still capped
// by MaxDecompressedBlobSize either way, via the LimitReader below).
const gzipSizeHintCap = 512 * 1024 * 1024 // 512 MB

// ErrDecompressedBlobTooLarge is returned (wrapped, with the offending size
// and the active limit) by readAllGzipWithSizeHint, and so by LoadLanguage,
// when a gzip stream's decompressed content would exceed
// MaxDecompressedBlobSize. Test for this condition with errors.Is.
var ErrDecompressedBlobTooLarge = errors.New("gzip stream exceeds the decompressed-size limit")

// readAllGzipWithSizeHint reads all of r — an open gzip.Reader positioned at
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
func readAllGzipWithSizeHint(r io.Reader, compressed []byte) ([]byte, error) {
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
