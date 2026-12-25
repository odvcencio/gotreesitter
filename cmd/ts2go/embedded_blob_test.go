package main

import (
	"bytes"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

func ts2goMapBearingLanguage() *engine.LanguageFields {
	largeGotos := make(map[uint64]engine.StateID, 2048)
	for i := 0; i < 2048; i++ {
		key := uint64(70_000+i)<<32 | uint64(i%257)
		largeGotos[key] = engine.StateID(80_000 + i*3)
	}
	return &engine.LanguageFields{
		LanguageName:    "ts2go_map_bearing",
		SymbolNames:     []string{"end", "identifier", "class_declaration"},
		StateCount:      90_000,
		LargeStateGotos: largeGotos,

		// All states share one row, which has no group.
		SmallParseTable:    []uint16{0},
		SmallParseTableMap: make([]uint32, 90_000),
	}
}

func TestEncodeLanguageBlobDeterministicMapBearingRoundTrip(t *testing.T) {
	lang := ts2goMapBearingLanguage()
	first, err := EncodeLanguageBlob(lang)
	if err != nil {
		t.Fatalf("EncodeLanguageBlob: %v", err)
	}
	if len(first) == 0 {
		t.Fatal("EncodeLanguageBlob returned empty payload")
	}

	for i := 0; i < 20; i++ {
		got, err := EncodeLanguageBlob(lang)
		if err != nil {
			t.Fatalf("EncodeLanguageBlob run %d: %v", i, err)
		}
		if !bytes.Equal(first, got) {
			t.Fatalf("EncodeLanguageBlob run %d differs from run 0", i)
		}
	}

	language, err := gotreesitter.LoadLanguage(first)
	if err != nil {
		t.Fatalf("gotreesitter.LoadLanguage: %v", err)
	}
	loaded := langtables.Fields(language)
	if loaded.LanguageName != lang.LanguageName {
		t.Fatalf("loaded Name = %q, want %q", loaded.LanguageName, lang.LanguageName)
	}
	if len(loaded.LargeStateGotos) != len(lang.LargeStateGotos) {
		t.Fatalf("loaded LargeStateGotos = %d entries, want %d", len(loaded.LargeStateGotos), len(lang.LargeStateGotos))
	}
	for key, want := range lang.LargeStateGotos {
		if got := loaded.LargeStateGotos[key]; got != want {
			t.Fatalf("loaded LargeStateGotos[%d] = %d, want %d", key, got, want)
		}
	}
}
