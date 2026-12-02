package engine

import (
	"bytes"
	"compress/gzip"
	"encoding/gob"
	"fmt"

	"github.com/odvcencio/gotreesitter/internal/lexrun"
)

// DefaultBlobGeneratorVersion is the generator identity EncodeLanguageBlob
// stamps on every blob it writes. Callers that want their own tool identity
// recorded (e.g. "ts2go" or "grammargen", each with its own version string)
// should use EncodeLanguageBlobWithGenerator instead.
const DefaultBlobGeneratorVersion = "gotreesitter"

// EncodeLanguageBlob serializes lang in the runtime's stable grammar-blob
// format, stamped with DefaultBlobGeneratorVersion. See
// EncodeLanguageBlobWithGenerator for the full format description and for
// attaching a caller-specific generator identity.
func EncodeLanguageBlob(lang *Language) ([]byte, error) {
	return EncodeLanguageBlobWithGenerator(lang, DefaultBlobGeneratorVersion)
}

// EncodeLanguageBlobWithGenerator serializes lang in the runtime's stable
// grammar-blob format.
func EncodeLanguageBlobWithGenerator(lang *Language, generatorVersion string) ([]byte, error) {
	var trailer []byte
	if lang != nil && lang.lenLargeStateGotos() > 0 {
		var err error
		trailer, err = EncodeLargeStateGotosTrailer(lang.copyLargeStateGotos())
		if err != nil {
			return nil, fmt.Errorf("encode language blob: %w", err)
		}
	}

	var out bytes.Buffer
	gzw := gzip.NewWriter(&out)
	if lang != nil {
		if p := lang.hostPtr(); p != nil {
			if err := langHost.EncodeGob(p, gzw, len(trailer) > 0); err != nil {
				_ = gzw.Close()
				return nil, fmt.Errorf("encode language blob: %w", err)
			}
		} else {
			toEncode := lang.standalone
			if toEncode == nil {
				toEncode = &LanguageFields{}
			} else if len(trailer) > 0 {
				clone := *toEncode
				clone.LargeStateGotos = nil
				toEncode = &clone
			}
			if langHost != nil && langHost.EncodeFieldsGob != nil {
				if err := langHost.EncodeFieldsGob(toEncode, gzw); err != nil {
					_ = gzw.Close()
					return nil, fmt.Errorf("encode language blob: %w", err)
				}
			} else if err := gob.NewEncoder(gzw).Encode(toEncode); err != nil {
				_ = gzw.Close()
				return nil, fmt.Errorf("encode language blob: %w", err)
			}
		}
	} else {
		if langHost != nil && langHost.EncodeFieldsGob != nil {
			if err := langHost.EncodeFieldsGob(nil, gzw); err != nil {
				_ = gzw.Close()
				return nil, fmt.Errorf("encode language blob: %w", err)
			}
		} else {
			var nilLang *LanguageFields
			if err := gob.NewEncoder(gzw).Encode(nilLang); err != nil {
				_ = gzw.Close()
				return nil, fmt.Errorf("encode language blob: %w", err)
			}
		}
	}
	if len(trailer) > 0 {
		if _, err := gzw.Write(trailer); err != nil {
			_ = gzw.Close()
			return nil, fmt.Errorf("encode language blob: %w", err)
		}
	}
	if err := gzw.Close(); err != nil {
		return nil, fmt.Errorf("finalize language blob: %w", err)
	}

	result := out.Bytes()
	if len(trailer) > 0 {
		enveloped, err := WrapLanguageBlobEnvelope(result)
		if err != nil {
			return nil, fmt.Errorf("finalize language blob: %w", err)
		}
		result = enveloped
	}

	minVersion := baseBlobRuntimeVersion
	var endStates []uint32
	if lang != nil {
		lexStates := lang.lexStates()
		for i, marked := range lang.lexerEndStates {
			if !marked {
				continue
			}
			if i >= len(lexStates) {
				return nil, fmt.Errorf("encode language blob: lexer end state %d outside LexStates", i)
			}
			state := &lexStates[i]
			if state.AcceptToken != 0 || state.Skip || state.AcceptEOF {
				return nil, fmt.Errorf("encode language blob: lexer end state %d already has an acceptance", i)
			}
			endStates = append(endStates, uint32(i))
		}
	}
	if len(endStates) != 0 {
		result = lexrun.WrapBuiltinEndStates(result, endStates)
		minVersion = lexrun.BuiltinEndBlobRuntimeVersion
	}
	headered, err := WrapLanguageBlobVersionHeader(result, minVersion, generatorVersion)
	if err != nil {
		return nil, fmt.Errorf("finalize language blob: %w", err)
	}
	return headered, nil
}
