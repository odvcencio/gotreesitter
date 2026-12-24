package engine

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"reflect"
	"sync"
	"unsafe"
)

// This file reads the format that gotreesitter wrote up to v1.0.0-rc.4: the
// gob stream of the Language struct of that time, in gzip. The entries of its
// LargeStateGotos come behind the struct, sorted, because gob writes a map in
// random order. Such a file has an envelope around the gzip data, so that a
// version that does not know of the entries refuses it. In files from before
// v0.23.1 the map is in the struct, and there is no envelope.

var languageBlobEnvelopeMagic = [8]byte{'G', 'T', 'S', 'B', 'L', 'O', 'B', 0}

const (
	languageBlobEnvelopeVersionOffset              = len(languageBlobEnvelopeMagic)
	languageBlobEnvelopeFlagsOffset                = languageBlobEnvelopeVersionOffset + 2
	languageBlobEnvelopePayloadLengthOffset        = languageBlobEnvelopeFlagsOffset + 2
	languageBlobEnvelopeHeaderSize                 = languageBlobEnvelopePayloadLengthOffset + 8
	languageBlobEnvelopeVersion                    = uint16(1)
	languageBlobEnvelopeFlagLargeStateGotosTrailer = uint16(1)
)

// unwrapLanguageBlobEnvelope returns the gzip data, and whether data had an
// envelope, which means that gotos follow the struct.
func unwrapLanguageBlobEnvelope(data []byte) (compressed []byte, expectsGotos bool, err error) {
	if !bytes.HasPrefix(data, languageBlobEnvelopeMagic[:]) {
		return data, false, nil
	}
	if len(data) < languageBlobEnvelopeHeaderSize {
		return nil, false, fmt.Errorf("unwrap language blob envelope: truncated header: got %d bytes, need %d", len(data), languageBlobEnvelopeHeaderSize)
	}

	version := binary.BigEndian.Uint16(data[languageBlobEnvelopeVersionOffset:languageBlobEnvelopeFlagsOffset])
	if version != languageBlobEnvelopeVersion {
		return nil, false, fmt.Errorf("unwrap language blob envelope: unsupported version %d", version)
	}
	flags := binary.BigEndian.Uint16(data[languageBlobEnvelopeFlagsOffset:languageBlobEnvelopePayloadLengthOffset])
	if flags != languageBlobEnvelopeFlagLargeStateGotosTrailer {
		return nil, false, fmt.Errorf("unwrap language blob envelope: unsupported flags %#x", flags)
	}

	wantLen := binary.BigEndian.Uint64(data[languageBlobEnvelopePayloadLengthOffset:languageBlobEnvelopeHeaderSize])
	gotLen := uint64(len(data) - languageBlobEnvelopeHeaderSize)
	if wantLen != gotLen {
		return nil, false, fmt.Errorf("unwrap language blob envelope: payload length = %d, actual = %d", wantLen, gotLen)
	}
	payload := data[languageBlobEnvelopeHeaderSize:]
	if !hasGzipHeader(payload) {
		return nil, false, fmt.Errorf("unwrap language blob envelope: payload is not gzip data")
	}
	return payload, true, nil
}

func hasGzipHeader(data []byte) bool {
	return len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b
}

// gobFields is LanguageFields with the field names of an old file, where a
// language and a symbol have their name in the field Name. Only names differ, so
// the two types have the same layout.
var gobFields = sync.OnceValue(func() reflect.Type {
	renamed := func(t reflect.Type, field string) []reflect.StructField {
		fields := reflect.VisibleFields(t)
		f, _ := t.FieldByName(field)
		fields[f.Index[0]] = reflect.StructField{Name: "Name", Type: f.Type}
		return fields
	}
	t := reflect.TypeFor[LanguageFields]()
	language := renamed(t, "LanguageName")
	symbols, _ := t.FieldByName("SymbolMetadata")
	language[symbols.Index[0]].Type = reflect.SliceOf(reflect.StructOf(renamed(symbols.Type.Elem(), "SymbolName")))
	return reflect.StructOf(language)
})

// decodeGobLanguage reads the struct and the gotos behind it.
func decodeGobLanguage(raw []byte, expectsGotos bool) (*LanguageFields, error) {
	f := &LanguageFields{}
	r := bytes.NewReader(raw) // it has ReadByte, so gob stops where the struct ends
	if err := gob.NewDecoder(r).DecodeValue(reflect.NewAt(gobFields(), unsafe.Pointer(f))); err != nil {
		return nil, err
	}

	var gotos []struct {
		Key    uint64
		Target StateID
	}
	if r.Len() > 0 {
		if err := gob.NewDecoder(r).Decode(&gotos); err != nil {
			return nil, fmt.Errorf("decode large-state gotos: %w", err)
		}
		if r.Len() > 0 {
			return nil, fmt.Errorf("decode large-state gotos: %d trailing bytes", r.Len())
		}
	}
	if expectsGotos != (len(gotos) > 0) {
		return nil, fmt.Errorf("large-state gotos and their envelope belong together: %d gotos, envelope: %t", len(gotos), expectsGotos)
	}
	if len(gotos) > 0 {
		f.LargeStateGotos = make(map[uint64]StateID, len(gotos))
		for _, g := range gotos {
			f.LargeStateGotos[g.Key] = g.Target
		}
	}

	restoreSymbolNames(f.SymbolNames, f.SymbolMetadata)
	foldLexStates(f.LexStates)
	foldLexStates(f.KeywordLexStates)
	return f, nil
}
