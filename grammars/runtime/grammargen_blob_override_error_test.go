package grammarruntime

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	loadedEntry := loadPreferredLanguageOverrideEntry("go")
	if loadedEntry != entry {
		t.Fatal("loadPreferredLanguageOverrideEntry did not return the cached corrupt entry")
	}
	if loadedEntry.lang != nil {
		t.Fatal("corrupt override entry kept a decoded language; a rejected override must not retain its tables")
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

func TestGrammargenBlobOverrideError_ConcurrentWithPurgeAndMissingFile(t *testing.T) {
	PurgeEmbeddedLanguageCache()
	purgePreferredLanguageOverrideCache()
	t.Cleanup(func() {
		PurgeEmbeddedLanguageCache()
		purgePreferredLanguageOverrideCache()
	})

	overrideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(overrideDir, "corruptlang.bin"), []byte("not a grammar blob"), 0o644); err != nil {
		t.Fatalf("write corrupt override blob: %v", err)
	}
	t.Setenv(grammargenBlobDirEnv, overrideDir)

	const iterations = 200
	const workers = 4
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []string
	record := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		if len(failures) < 10 {
			failures = append(failures, fmt.Sprintf(format, args...))
		}
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				if err := GrammargenBlobOverrideError("missinglang"); err != nil {
					record("GrammargenBlobOverrideError(missinglang) = %v, want nil", err)
				}
				if err := GrammargenBlobOverrideError("corruptlang"); err == nil {
					record("GrammargenBlobOverrideError(corruptlang) = nil, want the recorded error")
				}
				_ = loadPreferredLanguageOverride("corruptlang")
				PurgeEmbeddedLanguageCache()
			}
		}()
	}
	wg.Wait()
	if len(failures) > 0 {
		t.Fatalf("concurrent override loads failed:\n%s", strings.Join(failures, "\n"))
	}
}

func TestGrammargenBlobOverrideError_PathLikeNameIsNoOverride(t *testing.T) {
	PurgeEmbeddedLanguageCache()
	purgePreferredLanguageOverrideCache()
	t.Cleanup(func() {
		PurgeEmbeddedLanguageCache()
		purgePreferredLanguageOverrideCache()
	})

	original, err := os.ReadFile(filepath.Join("..", "grammar_blobs", "fortran.bin"))
	if err != nil {
		t.Fatalf("read checked-in fortran blob: %v", err)
	}
	overrideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(overrideDir, "fortran.bin"), original, 0o644); err != nil {
		t.Fatalf("write fortran override blob: %v", err)
	}
	t.Setenv(grammargenBlobDirEnv, overrideDir)

	for _, name := range []string{"", ".", "..", "./fortran", "../fortran", "a/b", `a\b`} {
		if path := preferredLanguageOverridePath(name); path != "" {
			t.Errorf("preferredLanguageOverridePath(%q) = %q, want \"\" for a non-bare name", name, path)
		}
	}
	if err := GrammargenBlobOverrideError("./fortran"); err != nil {
		t.Fatalf("GrammargenBlobOverrideError(%q) = %v, want nil", "./fortran", err)
	}
	sharedPath := filepath.Join(overrideDir, "fortran.bin")
	if entry := preferredLanguageOverrideCacheEntryForTest(t, sharedPath); entry != nil {
		t.Fatalf("path-like name created a cache entry for %q", sharedPath)
	}
	if lang := loadPreferredLanguageOverride("fortran"); lang == nil {
		t.Fatal("loadPreferredLanguageOverride(\"fortran\") = nil after a path-like call, want the valid override")
	}
	if err := GrammargenBlobOverrideError("fortran"); err != nil {
		t.Fatalf("GrammargenBlobOverrideError(\"fortran\") = %v after the valid override loaded, want nil", err)
	}
}

func TestLoadPreferredLanguageOverride_RejectedDecodableOverrideHasNilLang(t *testing.T) {
	PurgeEmbeddedLanguageCache()
	purgePreferredLanguageOverrideCache()
	t.Cleanup(func() {
		PurgeEmbeddedLanguageCache()
		purgePreferredLanguageOverrideCache()
	})

	original, err := os.ReadFile(filepath.Join("..", "grammar_blobs", "fortran.bin"))
	if err != nil {
		t.Fatalf("read checked-in fortran blob: %v", err)
	}
	decoded, err := decodeLanguageBlobData("../grammar_blobs/fortran.bin", original)
	if err != nil {
		t.Fatalf("decode checked-in fortran blob: %v", err)
	}
	if len(decoded.ExternalSymbols) == 0 {
		t.Fatal("checked-in fortran blob has no external symbols; fixture cannot exercise scanner-adaptation rejection")
	}
	overrideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(overrideDir, "unadapted.bin"), original, 0o644); err != nil {
		t.Fatalf("write unadapted override blob: %v", err)
	}
	t.Setenv(grammargenBlobDirEnv, overrideDir)

	entry := loadPreferredLanguageOverrideEntry("unadapted")
	if entry == nil {
		t.Fatal("rejected override entry was not kept in the cache")
	}
	if entry.err == nil {
		t.Fatal("rejected override entry recorded no error, want a scanner-adaptation error")
	}
	if entry.lang != nil {
		t.Fatal("rejected override kept its decoded language; entry.lang must be nil when entry.err is set")
	}
}
