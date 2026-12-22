//go:build grammar_blobs_external

package grammars

import (
	"os"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func init() {
	if os.Getenv("GOTREESITTER_GRAMMAR_BLOB_DIR") != "" {
		return
	}
	if _, err := os.Stat("grammar_blobs"); err == nil {
		_ = os.Setenv("GOTREESITTER_GRAMMAR_BLOB_DIR", "grammar_blobs")
	}
}

// TestCopyleftExternalBlobsFollowBuildTag checks that the
// gotreesitter_no_copyleft tag also holds when the external folder has a copyleft
// table. Such a build has no external scanner for caddy, disassembly and nim, so
// their tables alone would parse wrongly without an error.
func TestCopyleftExternalBlobsFollowBuildTag(t *testing.T) {
	t.Setenv("GOTREESITTER_GRAMMAR_BLOB_DIR", "grammar_blobs")
	for name, load := range map[string]func() *gotreesitter.Language{
		"caddy": CaddyLanguage, "disassembly": DisassemblyLanguage, "jq": JqLanguage, "nim": NimLanguage,
	} {
		loaded := func() (loaded bool) {
			defer func() { _ = recover() }()
			return load() != nil
		}()
		if want := copyleftLanguageAllowed(name); loaded != want {
			t.Errorf("%s loaded from the external folder: %t, want %t", name, loaded, want)
		}
	}
}
