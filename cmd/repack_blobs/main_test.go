package main

import (
	"bytes"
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
	// v1.0.0-rc.4 wrote this file in the old format.
	legacyBlob, err := os.ReadFile("../../internal/engine/testdata/old_format/all_fields_v1.0.0-rc.4.bin")
	if err != nil {
		t.Fatal(err)
	}
	newFormat := []byte("GTSV3")
	if bytes.Contains(legacyBlob, newFormat) {
		t.Fatal("the file is in the new format already")
	}

	tmpDir := t.TempDir()
	blobPath := filepath.Join(tmpDir, "repack_test.bin")
	if err := os.WriteFile(blobPath, legacyBlob, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	entry, err := repackFile(blobPath, "v3", nil, false)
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
	if !bytes.Contains(repacked[:64], newFormat) {
		t.Fatalf("the repacked file starts with %q, want the new format", repacked[:16])
	}
	if entry.NewSHA256 != fmt.Sprintf("%x", sha256.Sum256(repacked)) {
		t.Fatalf("NewSHA256 mismatch: %s", entry.NewSHA256)
	}

	got, err := gotreesitter.LoadLanguage(repacked)
	if err != nil {
		t.Fatalf("LoadLanguage(repacked): %v", err)
	}
	if got.BlobInfo().GeneratorVersion != "v1.0.0-rc.4" {
		t.Fatalf("GeneratorVersion = %q, want %q", got.BlobInfo().GeneratorVersion, "v1.0.0-rc.4")
	}

	orig, err := engine.DecodeLanguageBlobContent(legacyBlob)
	if err != nil {
		t.Fatalf("DecodeLanguageBlobContent(legacy): %v", err)
	}
	repackedFields, err := engine.DecodeLanguageBlobContent(repacked)
	if err != nil {
		t.Fatalf("DecodeLanguageBlobContent(repacked): %v", err)
	}
	if !reflect.DeepEqual(orig, repackedFields) {
		t.Fatal("decoded content differs after repack")
	}
}

func TestRepackFileRoundTripV4PreservesTablesAndIdentity(t *testing.T) {
	legacyBlob, err := os.ReadFile("../../internal/engine/testdata/old_format/all_fields_v1.0.0-rc.4.bin")
	if err != nil {
		t.Fatal(err)
	}
	v4Magic := []byte("GTSV4")
	if bytes.Contains(legacyBlob, v4Magic) {
		t.Fatal("the file is in GTSV4 format already")
	}

	tmpDir := t.TempDir()
	blobPath := filepath.Join(tmpDir, "repack_v4_test.bin")
	if err := os.WriteFile(blobPath, legacyBlob, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	entry, err := repackFile(blobPath, "v4", nil, false)
	if err != nil {
		t.Fatalf("repackFile(v4): %v", err)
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
	if !bytes.Contains(repacked[:64], v4Magic) {
		t.Fatalf("the repacked file starts with %q, want GTSV4", repacked[:16])
	}
	if entry.NewSHA256 != fmt.Sprintf("%x", sha256.Sum256(repacked)) {
		t.Fatalf("NewSHA256 mismatch: %s", entry.NewSHA256)
	}

	got, err := gotreesitter.LoadLanguage(repacked)
	if err != nil {
		t.Fatalf("LoadLanguage(repacked v4): %v", err)
	}
	if got.BlobInfo().GeneratorVersion != "v1.0.0-rc.4" {
		t.Fatalf("GeneratorVersion = %q, want %q", got.BlobInfo().GeneratorVersion, "v1.0.0-rc.4")
	}

	orig, err := engine.DecodeLanguageBlobContent(legacyBlob)
	if err != nil {
		t.Fatalf("DecodeLanguageBlobContent(legacy): %v", err)
	}
	repackedFields, err := engine.DecodeLanguageBlobContent(repacked)
	if err != nil {
		t.Fatalf("DecodeLanguageBlobContent(repacked v4): %v", err)
	}
	if !reflect.DeepEqual(orig, repackedFields) {
		t.Fatal("decoded content differs after v4 repack")
	}

	if _, err := repackFile(blobPath, "v9", nil, true); err == nil {
		t.Fatal("expected error for unsupported format")
	}
}
