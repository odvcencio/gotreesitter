//go:build !gotreesitter_no_legacy_gob

package engine

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/gob"
	"maps"
	"os"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

// oldLanguage has the fields of the struct in an old grammar file that these
// tests use. The names count, not their order.
type oldLanguage struct {
	Name            string
	TokenCount      uint32
	SymbolNames     []string
	SymbolMetadata  []oldSymbolMetadata
	LexStates       []oldLexState
	LargeStateGotos map[uint64]StateID
}

type oldSymbolMetadata struct {
	Name           string
	Visible, Named bool
}

// oldLexState is LexState before it had AcceptPriority, Skip and AcceptEOF.
type oldLexState struct {
	AcceptToken  Symbol
	Default, EOF int
	Transitions  []LexTransition
}

type oldGoto struct {
	Key    uint64
	Target StateID
}

// oldFile writes lang as an old grammar file, and more values behind it in the
// same gzip data.
func oldFile(t *testing.T, lang oldLanguage, behind ...any) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	for _, v := range append([]any{lang}, behind...) {
		if err := gob.NewEncoder(gzw).Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// envelope puts the envelope of a file with gotos behind the struct around
// compressed.
func envelope(compressed []byte) []byte {
	out := slices.Clone(languageBlobEnvelopeMagic[:])
	out = binary.BigEndian.AppendUint16(out, languageBlobEnvelopeVersion)
	out = binary.BigEndian.AppendUint16(out, languageBlobEnvelopeFlagLargeStateGotosTrailer)
	out = binary.BigEndian.AppendUint64(out, uint64(len(compressed)))
	return append(out, compressed...)
}

func TestGobLanguageLayout(t *testing.T) {
	compare := func(old, now reflect.Type, renamed string) {
		if old.NumField() != now.NumField() || old.Size() != now.Size() {
			t.Fatalf("%v has %d fields and %d bytes, %v %d and %d", old, old.NumField(), old.Size(), now, now.NumField(), now.Size())
		}
		for i := range now.NumField() {
			o, n := old.Field(i), now.Field(i)
			if n.Name == renamed {
				n.Name = "Name"
			}
			if n.Type == reflect.TypeFor[[]SymbolMetadata]() {
				n.Type = reflect.TypeFor[[]gobSymbolMetadata]()
			}
			if o.Name != n.Name || o.Type != n.Type || o.Offset != n.Offset {
				t.Errorf("%v: field %s %v at %d, want %s %v at %d", old, o.Name, o.Type, o.Offset, n.Name, n.Type, n.Offset)
			}
		}
	}
	compare(reflect.TypeFor[gobLanguage](), reflect.TypeFor[LanguageFields](), "LanguageName")
	compare(reflect.TypeFor[gobSymbolMetadata](), reflect.TypeFor[SymbolMetadata](), "SymbolName")
}

// v1.0.0-rc.4 wrote this file, from the fields that the test compares it with.
func TestOldFileKeepsEveryField(t *testing.T) {
	file, err := os.ReadFile("testdata/old_format/all_fields_v1.0.0-rc.4.bin")
	if err != nil {
		t.Fatal(err)
	}
	want := buildRichTestLanguageFields()
	want.AliasSequences[1], want.ExternalLexStates[2] = nil, nil // gob writes an empty list as none
	got, err := DecodeLanguageBlobContent(file)
	if err != nil {
		t.Fatal(err)
	}
	compareFields(t, got, want)

	loaded, err := LoadLanguage(file)
	if err != nil {
		t.Fatal(err)
	}
	if info := loaded.BlobInfo(); !info.HasHeader || info.GeneratorVersion != "v1.0.0-rc.4" {
		t.Errorf("BlobInfo() = %+v, want the header of v1.0.0-rc.4", info)
	}
}

// TestSymbolNamesInOldGrammarFile checks that legacy gob blobs unescape
// stored \? symbol names.
func TestSymbolNamesInOldGrammarFile(t *testing.T) {
	old := oldLanguage{Name: "names"}
	var wantNames []string
	var wantMetadata []SymbolMetadata
	for i, c := range punctuationNames {
		meta := SymbolMetadata{SymbolName: c.name, Visible: true}
		if i%2 == 1 {
			meta.SymbolName = "own?" + c.name
		}
		wantNames = append(wantNames, c.name)
		wantMetadata = append(wantMetadata, meta)
		old.SymbolNames = append(old.SymbolNames, storedSymbolName(c.name))
		old.SymbolMetadata = append(old.SymbolMetadata, oldSymbolMetadata{Name: storedSymbolName(meta.SymbolName), Visible: true})
	}
	loaded, err := LoadLanguage(oldFile(t, old))
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.symbolNames(); !slices.Equal(got, wantNames) {
		t.Errorf("loaded names %q, want %q", got, wantNames)
	}
	if got := loaded.symbolMetadata(); !slices.Equal(got, wantMetadata) {
		t.Errorf("loaded metadata %+v, want %+v", got, wantMetadata)
	}
}

// The gotos of states above 65,535 stood in the struct at first, then behind it
// in a file with an envelope.
func TestOldFileGotosOfLargeStates(t *testing.T) {
	want, list := map[uint64]StateID{}, []oldGoto(nil)
	for i := range 300 {
		g := oldGoto{Key: uint64(70000+i)<<32 | uint64(i%512), Target: StateID(80000 + 3*i)}
		want[g.Key], list = g.Target, append(list, g)
	}
	lang := oldLanguage{Name: "large", SymbolNames: []string{"end"}}
	inStruct := lang
	inStruct.LargeStateGotos = want
	for name, file := range map[string][]byte{
		"in the struct": oldFile(t, inStruct),
		"behind it":     envelope(oldFile(t, lang, list)),
	} {
		loaded, err := LoadLanguage(file)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if f := loaded.Fields(); f.LanguageName != "large" || !maps.Equal(f.LargeStateGotos, want) {
			t.Errorf("%s: read %q with %d gotos, want %q with %d", name, f.LanguageName, len(f.LargeStateGotos), "large", len(want))
		}
	}
	for name, file := range map[string][]byte{
		"gotos without an envelope":  oldFile(t, lang, list),
		"an envelope without gotos":  envelope(oldFile(t, lang)),
		"more behind the gotos":      envelope(oldFile(t, lang, list, list)),
		"something else than gotos":  envelope(oldFile(t, lang, "gotos")),
		"a struct without its names": oldFile(t, oldLanguage{})[:40],
	} {
		if _, err := LoadLanguage(file); err == nil {
			t.Errorf("LoadLanguage accepted %s", name)
		}
	}
}

// gob makes a map as large as the file says, before it reads the entries. A file of 100 bytes
// could so take all memory.
func TestOldFileForgedCount(t *testing.T) {
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(struct{ LargeStateGotos map[uint64]StateID }{map[uint64]StateID{1: 1}}); err != nil {
		t.Fatal(err)
	}
	// The last message is its length, the type, and the field: one entry, the key 1, the
	// value 1, and the end. Four more bytes make a million entries of the one.
	raw := buf.Bytes()
	end := []byte{1, 1, 1, 1, 0}
	at := len(raw) - len(end)
	if !bytes.HasSuffix(raw, end) || int(raw[at-3]) != 2+len(end) {
		t.Fatalf("gob wrote % x, which this test does not know", raw)
	}
	raw[at-3] += 3
	raw = slices.Replace(raw, at+1, at+2, 0xfd, 0x0f, 0x42, 0x40)

	var file bytes.Buffer
	gzw := gzip.NewWriter(&file)
	if _, err := gzw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := LoadLanguage(file.Bytes())
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Error("LoadLanguage accepted a map with one of its million entries")
	}
	if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 8 {
		t.Errorf("a file of %d bytes took %d MB (%v)", file.Len(), mb, err)
	}
}

func TestOldFileBadEnvelope(t *testing.T) {
	file := envelope(oldFile(t, oldLanguage{Name: "x"}, []oldGoto{{Key: 70000 << 32, Target: 80000}}))
	if _, err := LoadLanguage(file); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(file []byte) []byte{
		"cut after the first bytes": func(file []byte) []byte { return file[:len(languageBlobEnvelopeMagic)] },
		"an unknown version":        func(file []byte) []byte { file[languageBlobEnvelopeVersionOffset]++; return file },
		"an unknown flag":           func(file []byte) []byte { file[languageBlobEnvelopeFlagsOffset] |= 0x80; return file },
		"a wrong length":            func(file []byte) []byte { return append(file, 0) },
		"no gzip data":              func(file []byte) []byte { file[languageBlobEnvelopeHeaderSize] = 0; return file },
	} {
		if _, err := LoadLanguage(change(slices.Clone(file))); err == nil {
			t.Errorf("LoadLanguage accepted an envelope with %s", name)
		}
	}
}

// What later versions of the struct added is missing in a file from before.
func TestOldFileWithoutLaterFields(t *testing.T) {
	loaded, err := LoadLanguage(oldFile(t, oldLanguage{
		TokenCount:     2,
		SymbolNames:    []string{"end", "token_repeat1", "module_repeat1", "visible_repeat2", "named_repeat3"},
		SymbolMetadata: []oldSymbolMetadata{{Named: true}, {}, {}, {Visible: true}, {Named: true}},
		LexStates: []oldLexState{
			{Default: -1, EOF: 1, Transitions: []LexTransition{{Lo: 'a', Hi: 'a', NextState: 2}}},
			{Default: -1, EOF: -1},
			{AcceptToken: 1, Default: -1, EOF: -1},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	f := loaded.Fields()
	for i, state := range f.LexStates {
		if state.AcceptEOF || state.Skip || state.AcceptPriority != 0 {
			t.Errorf("lexer state %d: %+v, want no acceptance that the file does not have", i, state)
		}
	}
}

// The file of JSON from v0.50.0 has none of the fields that came later, among
// them the ABI version.
func TestOldJSONFileParses(t *testing.T) {
	file, err := os.ReadFile("testdata/old_format/json_v0.50.0.bin")
	if err != nil {
		t.Fatal(err)
	}
	lang, err := LoadLanguage(file)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := NewParser(lang).Parse([]byte("{\"a\": [1, true, \"x\\n\"]} // no\n"))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	const want = "(document (object (pair (string (string_content)) (array (number) (true) (string (string_content) (escape_sequence))))) (comment))"
	if got := tree.RootNode().SExpr(lang); got != want {
		t.Errorf("tree %s\nwant %s", got, want)
	}
}
