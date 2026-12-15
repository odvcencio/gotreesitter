package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustRawMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var raw map[string]any
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		t.Fatalf("unmarshal fixture %q: %v", s, err)
	}
	return raw
}

func TestApplySessionHashesMalformedReturnsError(t *testing.T) {
	calculated := []realEntry{
		{Language: "go", Role: "sample", SessionSHA256: "abc"},
		{Language: "rust", Role: "sample", SessionSHA256: "def"},
	}
	cases := map[string]string{
		"not object":   `{"entries":123}`,
		"missing":      `{}`,
		"entry scalar": `{"entries":["nope", {"role":"sample"}]}`,
		"entry null":   `{"entries":[null, {"role":"sample"}]}`,
		"out of range": `{"entries":[{"role":"sample"}]}`,
	}
	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			raw := mustRawMap(t, s)
			if err := applySessionHashes(raw, calculated); err == nil {
				t.Fatalf("applySessionHashes(%s) succeeded, want error", s)
			}
		})
	}
}

func TestVerifySessionHashesMalformedReturnsError(t *testing.T) {
	calculated := []realEntry{
		{Language: "go", Role: "sample", SessionSHA256: "abc"},
	}
	cases := map[string]string{
		"entries not array":   `{"entries":123}`,
		"entries missing":     `{}`,
		"entry not object":    `{"entries":[42]}`,
		"language not string": `{"entries":[{"role":"sample","committed_path":"x.go","language":42,"session_sha256":"abc"}]}`,
		"language missing":    `{"entries":[{"role":"sample","committed_path":"x.go","session_sha256":"abc"}]}`,
	}
	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			stored := mustRawMap(t, s)
			if err := verifySessionHashes(stored, calculated, false); err == nil {
				t.Fatalf("verifySessionHashes(%s) succeeded, want error", s)
			}
		})
	}
}

func TestVerifySessionHashesMatchAndMismatch(t *testing.T) {
	calculated := []realEntry{
		{Language: "go", Role: "sample", SessionSHA256: "abc"},
		{Language: "rust", Role: "sample", SessionSHA256: "def"},
	}
	stored := mustRawMap(t, `{"entries":[
		{"role":"sample","language":"go","committed_path":"go.txt","session_sha256":"abc"},
		{"role":"meta","language":"rust","committed_path":"rust.txt","session_sha256":"zzz"},
		{"role":"sample","language":"rust","session_sha256":"zzz"}
	]}`)
	// go matches; meta is skipped; rust sample has no committed_path and
	// no external root, so it is skipped as well.
	if err := verifySessionHashes(stored, calculated, false); err != nil {
		t.Fatalf("verifySessionHashes matching entries: %v", err)
	}
	if err := verifySessionHashes(stored, calculated, true); err == nil || !strings.Contains(err.Error(), "rust") {
		t.Fatalf("verifySessionHashes with external root = %v, want rust mismatch error", err)
	}

	mismatched := mustRawMap(t, `{"entries":[{"role":"sample","language":"go","committed_path":"go.txt","session_sha256":"changed"}]}`)
	if err := verifySessionHashes(mismatched, calculated, false); err == nil || !strings.Contains(err.Error(), "editing session digest changed") {
		t.Fatalf("verifySessionHashes mismatched = %v, want changed error", err)
	}
}

func TestApplySessionHashesHappyPath(t *testing.T) {
	raw := mustRawMap(t, `{"entries":[{"role":"sample"},{"role":"meta"},{"role":"sample"}]}`)
	calculated := []realEntry{
		{Language: "go", Role: "sample", SessionSHA256: "abc"},
		{Language: "rust", Role: "meta", SessionSHA256: "ignored"},
		{Language: "python", Role: "sample", SessionSHA256: "def"},
	}
	if err := applySessionHashes(raw, calculated); err != nil {
		t.Fatalf("applySessionHashes: %v", err)
	}
	entries, err := entriesArray(raw)
	if err != nil {
		t.Fatalf("entriesArray: %v", err)
	}
	first, ok := entries[0].(map[string]any)
	if !ok {
		t.Fatalf("entries[0] = %T, want object", entries[0])
	}
	second, ok := entries[1].(map[string]any)
	if !ok {
		t.Fatalf("entries[1] = %T, want object", entries[1])
	}
	third, ok := entries[2].(map[string]any)
	if !ok {
		t.Fatalf("entries[2] = %T, want object", entries[2])
	}
	if first["session_sha256"] != "abc" || third["session_sha256"] != "def" {
		t.Errorf("sample hashes not applied: %v %v", first, third)
	}
	if _, ok := second["session_sha256"]; ok {
		t.Errorf("non-sample entry was modified: %v", second)
	}
}

func TestSampleLanguageSetRejectsDuplicateSample(t *testing.T) {
	entries := []realEntry{
		{Language: "go", Role: "sample"},
		{Language: "rust", Role: "sample"},
		{Language: "go", Role: "sample"},
	}
	_, err := sampleLanguageSet(entries)
	if err == nil || !strings.Contains(err.Error(), `duplicate sample language "go"`) {
		t.Fatalf("sampleLanguageSet duplicate = %v, want duplicate sample language error", err)
	}

	seen, err := sampleLanguageSet([]realEntry{
		{Language: "go", Role: "sample"},
		{Language: "go", Role: "meta"},
		{Language: "rust", Role: "sample"},
	})
	if err != nil {
		t.Fatalf("sampleLanguageSet distinct samples: %v", err)
	}
	if len(seen) != 2 || !seen["go"] || !seen["rust"] {
		t.Errorf("seen = %v, want go and rust", seen)
	}
}

func TestCheckJSONWriteVerifyAndTamper(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "generated.json")
	value := map[string]any{"schema": "benchfixture-generated-v1", "seed": float64(1)}

	if err := checkJSON(path, value, true); err != nil {
		t.Fatalf("checkJSON write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat written file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Errorf("perm = %o, want 0644", perm)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	if !strings.HasSuffix(string(data), "\n") {
		t.Errorf("written JSON does not end with newline: %q", data)
	}
	if err := checkJSON(path, value, false); err != nil {
		t.Fatalf("checkJSON verify matching file: %v", err)
	}

	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("tamper file: %v", err)
	}
	if err := checkJSON(path, value, false); err == nil {
		t.Fatal("checkJSON verify tampered file succeeded, want error")
	}

	// Rewriting restores the pinned content and leaves no temp files.
	if err := checkJSON(path, value, true); err != nil {
		t.Fatalf("checkJSON rewrite: %v", err)
	}
	if err := checkJSON(path, value, false); err != nil {
		t.Fatalf("checkJSON verify after rewrite: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != "generated.json" {
			t.Errorf("unexpected leftover file %q", entry.Name())
		}
	}

	if err := checkJSON(filepath.Join(dir, "missing", "generated.json"), value, true); err == nil {
		t.Fatal("checkJSON write into missing directory succeeded, want error")
	}
	if err := checkJSON(filepath.Join(dir, "absent.json"), value, false); err == nil {
		t.Fatal("checkJSON verify of missing file succeeded, want error")
	}
}
