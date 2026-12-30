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
	compressed, isV4, err := UnwrapLanguageBlobV4(payload)
	if err != nil {
		return fail("decode language", err)
	}
	if isV4 {
		f, err := decodeStructuredLanguageBlob(compressed, endStates, true)
		if err != nil {
			return fail("decode language", err)
		}
		return f, info, nil
	}
	compressed, isV3, err := unwrapLanguageBlobV3(payload)
	if err != nil {
		return fail("decode language", err)
	}
	if isV3 {
		f, err := decodeStructuredLanguageBlob(compressed, endStates, false)
		if err != nil {
			return fail("decode language", err)
		}
		return f, info, nil
	}
	compressed, expectsGotos, err := unwrapLanguageBlobEnvelope(payload)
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
	f, err := decodeGobLanguage(raw, expectsGotos)
	if err != nil {
		return fail("decode language", err)
	}
	if err := f.SetLexerEndStates(endStates); err != nil {
		return fail("decode language", err)
	}
	return f, info, nil
}

func decodeStructuredLanguageBlob(compressed []byte, endStates []uint32, allowV4 bool) (*LanguageFields, error) {
	gzr, err := acquireGzipReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("open gzip: %w", err)
	}
	defer releaseGzipReader(gzr)
	raw, err := readAllGzipWithSizeHint(gzr, compressed)
	if err != nil {
		return nil, fmt.Errorf("read gzip: %w", err)
	}
	f, err := decodeLanguageBlobPayload(raw, allowV4)
	if err != nil {
		return nil, err
	}
	if err := f.SetLexerEndStates(endStates); err != nil {
		return nil, err
	}
	return f, nil
}

// MaxDecompressedBlobSize limits how many bytes a grammar file can unpack to in LoadLanguage.
// It protects a program against a small file that unpacks to a very large one. The size that
// the file gives for itself does not count.
//
// The largest grammar that gotreesitter ships unpacks to 3.2 MiB. A program that loads a grammar
// above the limit can raise it before the call.
var MaxDecompressedBlobSize int64 = 64 * 1024 * 1024 // 64 MiB

// gzipSizeHintCap bounds the ISIZE-derived pre-allocation in
// readAllGzipWithSizeHint: an ISIZE hint at or above this value is treated as
// untrustworthy for pre-sizing purposes (but the read itself is still capped
// by MaxDecompressedBlobSize either way, via the LimitReader below).
const gzipSizeHintCap = 512 * 1024 * 1024 // 512 MB

// ErrDecompressedBlobTooLarge says that a grammar file unpacks to more than
// MaxDecompressedBlobSize. LoadLanguage returns it wrapped, with the limit, so test for it with
// errors.Is.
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
