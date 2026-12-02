package engine

import (
	"bytes"
	"compress/gzip"
	"encoding/gob"
	"io"
	"testing"
)

func encodeGobTestValue(w io.Writer, v any) error {
	if l, ok := v.(*Language); ok {
		if l == nil {
			if langHost != nil && langHost.EncodeFieldsGob != nil {
				return langHost.EncodeFieldsGob(nil, w)
			}
			var nilLF *LanguageFields
			return gob.NewEncoder(w).Encode(nilLF)
		}
		if p := l.hostPtr(); p != nil && langHost != nil && langHost.EncodeGob != nil {
			return langHost.EncodeGob(p, w, false)
		}
		if langHost != nil && langHost.EncodeFieldsGob != nil {
			return langHost.EncodeFieldsGob(l.StandaloneFields(), w)
		}
		return gob.NewEncoder(w).Encode(l.StandaloneFields())
	}
	return gob.NewEncoder(w).Encode(v)
}

func TestLoadLanguageLegacyLexState(t *testing.T) {
	type legacyLexState struct {
		AcceptToken  Symbol
		Default, EOF int
		Transitions  []LexTransition
	}
	legacy := struct{ LexStates []legacyLexState }{
		LexStates: []legacyLexState{
			{Default: -1, EOF: 1, Transitions: []LexTransition{{Lo: 'a', Hi: 'a', NextState: 2}}},
			{Default: -1, EOF: -1},
			{AcceptToken: 1, Default: -1, EOF: -1},
		},
	}
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	if err := gob.NewEncoder(gzw).Encode(legacy); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadLanguage(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	for i, state := range loaded.lexStates() {
		if state.AcceptEOF {
			t.Fatalf("legacy state %d acquired end acceptance", i)
		}
	}
	lex := NewLexer(loaded.lexStates(), []byte("a"))
	if token := lex.Next(0); token.Symbol != 1 || token.EndByte != 1 {
		t.Fatalf("legacy text token=%+v", token)
	}
	if token := lex.Next(0); token.Symbol != 0 || token.StartByte != 1 || token.EndByte != 1 {
		t.Fatalf("legacy end token=%+v", token)
	}
}

func TestLoadLanguageInfersGeneratedRepeatAuxMetadata(t *testing.T) {
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	lang := NewLanguage(&LanguageFields{
		TokenCount:  2,
		SymbolNames: []string{"end", "token_repeat1", "module_repeat1", "visible_repeat2", "named_repeat3"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "end", Named: true},
			{},
			{},
			{Visible: true},
			{Named: true},
		},
	})
	if err := encodeGobTestValue(gzw, lang); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	loaded, err := LoadLanguage(buf.Bytes())
	if err != nil {
		t.Fatalf("LoadLanguage: %v", err)
	}
	if !loaded.symbolMetadata()[2].GeneratedRepeatAux {
		t.Fatal("LoadLanguage did not infer GeneratedRepeatAux for invisible anonymous module_repeat1")
	}
	if loaded.symbolMetadata()[1].GeneratedRepeatAux {
		t.Fatal("LoadLanguage marked terminal repeat-like symbol GeneratedRepeatAux")
	}
	if loaded.symbolMetadata()[3].GeneratedRepeatAux {
		t.Fatal("LoadLanguage marked visible repeat-like symbol GeneratedRepeatAux")
	}
	if loaded.symbolMetadata()[4].GeneratedRepeatAux {
		t.Fatal("LoadLanguage marked named repeat-like symbol GeneratedRepeatAux")
	}
}
