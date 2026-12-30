//go:build gotreesitter_no_legacy_gob

package engine

import (
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

func TestLoadLanguageRejectsLegacyGobWhenDisabled(t *testing.T) {
	var gz bytes.Buffer
	gzw := gzip.NewWriter(&gz)
	if _, err := gzw.Write([]byte("legacy-gob-bytes")); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}

	_, err := LoadLanguage(gz.Bytes())
	if err == nil {
		t.Fatal("expected error for legacy gob blob under gotreesitter_no_legacy_gob")
	}
	if !strings.Contains(err.Error(), "gotreesitter_no_legacy_gob") {
		t.Fatalf("unexpected error: %v", err)
	}
}
