package grammarruntime

import (
	"os"
	"path/filepath"
	"testing"
)

func preferredLanguageOverrideCacheEntryForTest(t *testing.T, path string) *preferredLanguageOverrideCacheEntry {
	t.Helper()
	preferredLanguageOverrideCacheMu.Lock()
	defer preferredLanguageOverrideCacheMu.Unlock()
	return preferredLanguageOverrideCache[path]
}

func TestGrammargenBlobOverrideError_CorruptFileFallsBackAndIsNotRecreated(t *testing.T) {
	PurgeEmbeddedLanguageCache()
	purgePreferredLanguageOverrideCache()
	t.Cleanup(func() {
		PurgeEmbeddedLanguageCache()
		purgePreferredLanguageOverrideCache()
	})

	overrideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(overrideDir, "go.bin"), []byte("not a grammar blob"), 0o644); err != nil {
		t.Fatalf("write corrupt override blob: %v", err)
	}
	t.Setenv(grammargenBlobDirEnv, overrideDir)

	embedded := loadEmbeddedLanguageBase("go.bin")
	path := preferredLanguageOverridePath("go")
	if path == "" {
		t.Fatal("override path is empty with the override directory set")
	}

	first := loadEmbeddedLanguage("go.bin")
	if first == nil {
		t.Fatal("load with a corrupt override returned nil")
	}
	if first != embedded {
		t.Fatal("load with a corrupt override did not fall back to the embedded language")
	}
	entry := preferredLanguageOverrideCacheEntryForTest(t, path)
	if entry == nil {
		t.Fatal("failed override entry was not kept in the cache after the first load")
	}
	if err := GrammargenBlobOverrideError("go"); err == nil {
		t.Fatal("GrammargenBlobOverrideError(\"go\") = nil after a corrupt override load, want the recorded error")
	}

	second := loadEmbeddedLanguage("go.bin")
	if second != embedded {
		t.Fatal("second load with a corrupt override did not fall back to the embedded language")
	}
	if again := preferredLanguageOverrideCacheEntryForTest(t, path); again != entry {
		t.Fatal("override cache entry was recreated between loads; the corrupt file would be read and decoded again")
	}
	if err := GrammargenBlobOverrideError("go"); err == nil {
		t.Fatal("GrammargenBlobOverrideError(\"go\") = nil after the second corrupt override load, want the recorded error")
	}
}

func TestGrammargenBlobOverrideError_MissingFileIsNil(t *testing.T) {
	PurgeEmbeddedLanguageCache()
	purgePreferredLanguageOverrideCache()
	t.Cleanup(func() {
		PurgeEmbeddedLanguageCache()
		purgePreferredLanguageOverrideCache()
	})

	t.Setenv(grammargenBlobDirEnv, t.TempDir())

	embedded := loadEmbeddedLanguageBase("go.bin")
	if got := loadEmbeddedLanguage("go.bin"); got != embedded {
		t.Fatal("load with no override file did not return the embedded language")
	}
	if err := GrammargenBlobOverrideError("go"); err != nil {
		t.Fatalf("GrammargenBlobOverrideError(\"go\") = %v with no override file, want nil", err)
	}
}

func TestGrammargenBlobOverrideError_NoOverrideDirIsNil(t *testing.T) {
	PurgeEmbeddedLanguageCache()
	purgePreferredLanguageOverrideCache()
	t.Cleanup(func() {
		PurgeEmbeddedLanguageCache()
		purgePreferredLanguageOverrideCache()
	})

	t.Setenv(grammargenBlobDirEnv, "")
	if err := GrammargenBlobOverrideError("go"); err != nil {
		t.Fatalf("GrammargenBlobOverrideError(\"go\") = %v with no override directory, want nil", err)
	}
}
