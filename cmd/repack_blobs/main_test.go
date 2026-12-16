package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
)

func TestRepackFileRoundTripPreservesTablesAndIdentity(t *testing.T) {
	lang := &gotreesitter.Language{
		Name:            "repack_test",
		LanguageVersion: 15,
		SymbolCount:     3,
		TokenCount:      2,
		StateCount:      2,
		LargeStateCount: 2,
		SymbolNames:     []string{"end", "ident", "expr"},
		SymbolMetadata: []gotreesitter.SymbolMetadata{
			{Name: "end", Visible: false, Named: false},
			{Name: "ident", Visible: true, Named: true},
			{Name: "expr", Visible: true, Named: true},
		},
		ParseTable: [][]uint16{
			{0, 1},
			{1, 0},
		},
		ParseActions: []gotreesitter.ParseActionEntry{
			{},
			{Reusable: true, Actions: []gotreesitter.ParseAction{{Type: gotreesitter.ParseActionShift, State: 1}}},
		},
		LexModes: []gotreesitter.LexMode{
			{LexState: 0},
			{LexState: 0},
		},
		LexStates: []gotreesitter.LexState{
			{
				Default: -1,
				EOF:     -1,
				Transitions: []gotreesitter.LexTransition{
					{Lo: 'a', Hi: 'z', NextState: 0},
				},
			},
		},
		InitialState: 1,
	}

	legacyBlob, err := gotreesitter.EncodeLanguageBlobWithGenerator(lang, "repack-test/1.0")
	if err != nil {
		t.Fatalf("EncodeLanguageBlobWithGenerator: %v", err)
	}

	tmpDir := t.TempDir()
	blobPath := filepath.Join(tmpDir, "repack_test.bin")
	if err := os.WriteFile(blobPath, legacyBlob, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	entry, err := repackFile(blobPath, nil, false)
	if err != nil {
		t.Fatalf("repackFile: %v", err)
	}
	if entry.BeforeBytes != int64(len(legacyBlob)) {
		t.Fatalf("BeforeBytes = %d, want %d", entry.BeforeBytes, len(legacyBlob))
	}
	if entry.OldSHA256 != fmt.Sprintf("%x", sha256.Sum256(legacyBlob)) {
		t.Fatalf("OldSHA256 mismatch: %s", entry.OldSHA256)
	}

	repacked, err := os.ReadFile(blobPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if entry.NewSHA256 != fmt.Sprintf("%x", sha256.Sum256(repacked)) {
		t.Fatalf("NewSHA256 mismatch: %s", entry.NewSHA256)
	}

	got, err := gotreesitter.LoadLanguage(repacked)
	if err != nil {
		t.Fatalf("LoadLanguage(repacked): %v", err)
	}
	if got.BlobInfo().GeneratorVersion != "repack-test/1.0" {
		t.Fatalf("GeneratorVersion = %q, want %q", got.BlobInfo().GeneratorVersion, "repack-test/1.0")
	}

	origEng, err := engine.DecodeLanguageBlobContent(legacyBlob)
	if err != nil {
		t.Fatalf("DecodeLanguageBlobContent(legacy): %v", err)
	}
	gotEng, err := engine.DecodeLanguageBlobContent(repacked)
	if err != nil {
		t.Fatalf("DecodeLanguageBlobContent(repacked): %v", err)
	}
	if !reflect.DeepEqual((*gotreesitter.Language)(origEng.HostPtr()), (*gotreesitter.Language)(gotEng.HostPtr())) {
		t.Fatal("decoded content differs after repack")
	}
}
