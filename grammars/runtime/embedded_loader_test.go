package grammarruntime

import (
	"bytes"
	"compress/gzip"
	"encoding/gob"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestDecodeLanguageBlobDataDecodesEnvelopedLargeStateGotosTrailer(t *testing.T) {
	want := map[uint64]gotreesitter.StateID{
		uint64(70000)<<32 | 3: 80001,
		uint64(70001)<<32 | 9: 80007,
		uint64(70002)<<32 | 5: 80011,
	}
	trailer, err := gotreesitter.EncodeLargeStateGotosTrailer(want)
	if err != nil {
		t.Fatalf("EncodeLargeStateGotosTrailer: %v", err)
	}

	lang := &gotreesitter.Language{
		Name:        "embedded_c_sharp_like",
		SymbolNames: []string{"end", "identifier"},
		// The deterministic encoder clears this field from the gob payload.
	}
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	if err := gob.NewEncoder(gzw).Encode(lang); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if _, err := gzw.Write(trailer); err != nil {
		t.Fatalf("write trailer: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("gzip Close: %v", err)
	}
	enveloped, err := gotreesitter.WrapLanguageBlobEnvelope(buf.Bytes())
	if err != nil {
		t.Fatalf("WrapLanguageBlobEnvelope: %v", err)
	}
	if _, err := gzip.NewReader(bytes.NewReader(enveloped)); err == nil {
		t.Fatal("legacy gzip-first embedded loader accepted an enveloped blob")
	}

	decoded, err := decodeLanguageBlobData("c_sharp_like.bin", enveloped)
	if err != nil {
		t.Fatalf("decodeLanguageBlobData: %v", err)
	}
	if len(decoded.LargeStateGotos) != len(want) {
		t.Fatalf("LargeStateGotos has %d entries, want %d", len(decoded.LargeStateGotos), len(want))
	}
	for key, target := range want {
		if got := decoded.LargeStateGotos[key]; got != target {
			t.Fatalf("LargeStateGotos[%d] = %d, want %d", key, got, target)
		}
	}
}

func TestDecodeLanguageBlobDataInfersGeneratedRepeatAuxMetadata(t *testing.T) {
	lang := &gotreesitter.Language{
		TokenCount: 2,
		SymbolNames: []string{
			"end",
			"token_repeat1",
			"module_repeat1",
			"visible_repeat2",
			"named_repeat3",
		},
		SymbolMetadata: []gotreesitter.SymbolMetadata{
			{Name: "end", Named: true},
			{},
			{},
			{Visible: true},
			{Named: true},
		},
	}

	decoded, err := decodeLanguageBlobData("tiny.bin", encodeLanguageBlobForTest(t, lang))
	if err != nil {
		t.Fatalf("decodeLanguageBlobData: %v", err)
	}
	if !decoded.SymbolMetadata[2].GeneratedRepeatAux {
		t.Fatal("decodeLanguageBlobData did not infer GeneratedRepeatAux for invisible anonymous module_repeat1")
	}
	for _, idx := range []int{1, 3, 4} {
		if decoded.SymbolMetadata[idx].GeneratedRepeatAux {
			t.Fatalf("SymbolMetadata[%d].GeneratedRepeatAux = true, want false", idx)
		}
	}
}

func TestDhallArrowHasItsRealName(t *testing.T) {
	t.Cleanup(func() { PurgeEmbeddedLanguageCache() })

	lang := DhallLanguage()
	sym, ok := lang.SymbolByName("\u2192")
	if !ok {
		t.Fatal("DhallLanguage missing decoded anonymous arrow symbol")
	}
	if int(sym) >= len(lang.SymbolNames) {
		t.Fatalf("arrow symbol %d out of SymbolNames range %d", sym, len(lang.SymbolNames))
	}
	if got := lang.SymbolNames[sym]; got != "\u2192" {
		t.Fatalf("SymbolNames[%d] = %q, want decoded arrow", sym, got)
	}
	if int(sym) >= len(lang.SymbolMetadata) {
		t.Fatalf("arrow symbol %d out of SymbolMetadata range %d", sym, len(lang.SymbolMetadata))
	}
	meta := lang.SymbolMetadata[sym]
	if meta.Name != "\u2192" || !meta.Visible || meta.Named {
		t.Fatalf("arrow metadata = %+v, want visible anonymous decoded arrow", meta)
	}
	if _, ok := lang.SymbolByName(`\u2192`); ok {
		t.Fatal("DhallLanguage still exposes escaped arrow symbol name")
	}
}
