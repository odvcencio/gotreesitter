package grammarruntime

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/odvcencio/gotreesitter"
)

const grammargenBlobDirEnv = "GOTREESITTER_GRAMMARGEN_BLOB_DIR"

type preferredLanguageOverrideCacheEntry struct {
	path string
	once sync.Once
	lang *gotreesitter.Language
	err  error
}

var (
	preferredLanguageOverrideCacheMu sync.Mutex
	preferredLanguageOverrideCache   = map[string]*preferredLanguageOverrideCacheEntry{}
)

// loadPreferredLanguage loads the checked-in blob for a language while honoring
// GOTREESITTER_GRAMMARGEN_BLOB_DIR overrides. The override lookup is applied by
// loadEmbeddedLanguage for all built-in languages, so callers can use either
// entrypoint.
func loadPreferredLanguage(name string) *gotreesitter.Language {
	return loadEmbeddedLanguage(name + ".bin")
}

func loadPreferredLanguageOverride(name string) *gotreesitter.Language {
	entry := loadPreferredLanguageOverrideEntry(name)
	if entry == nil || entry.err != nil {
		return nil
	}
	return entry.lang
}

func loadPreferredLanguageOverrideEntry(name string) *preferredLanguageOverrideCacheEntry {
	path := preferredLanguageOverridePath(name)
	if path == "" {
		return nil
	}

	entry := getPreferredLanguageOverrideCacheEntry(path)
	entry.once.Do(func() {
		data, err := os.ReadFile(path)
		if err != nil {
			entry.err = fmt.Errorf("read grammar blob %q: %w", path, err)
			return
		}
		lang, err := decodeLanguageBlobData(path, data)
		if err != nil {
			entry.err = err
			return
		}
		if lang == nil {
			entry.err = fmt.Errorf("decoded nil language")
			return
		}
		if !lang.CompatibleWithRuntime() {
			entry.err = fmt.Errorf("override blob %q uses incompatible ABI version %d", path, lang.Version())
			return
		}
		if len(lang.ExternalSymbols) > 0 && !AdaptScannerForLanguage(name, lang) {
			entry.err = fmt.Errorf("override blob %q requires scanner adaptation for %q", path, name)
			return
		}
		entry.lang = lang
	})
	if entry.err != nil {
		// Keep failed entries so a bad override file is read and decoded
		// once per process instead of on every load. A missing file is
		// not a failed override, so drop its entry and let a file created
		// later in the same process still be picked up.
		if errors.Is(entry.err, fs.ErrNotExist) {
			preferredLanguageOverrideCacheMu.Lock()
			if current, ok := preferredLanguageOverrideCache[path]; ok && current == entry {
				delete(preferredLanguageOverrideCache, path)
			}
			preferredLanguageOverrideCacheMu.Unlock()
		}
	}
	return entry
}

// GrammargenBlobOverrideError returns the error recorded for the
// GOTREESITTER_GRAMMARGEN_BLOB_DIR override of the named language, loading
// the override first if no load has recorded one yet. It returns nil when
// no override directory is set, when the name is not a bare language name,
// when the directory has no file for the language, or when the override
// loaded successfully. A non-nil error means that language fell back to its
// embedded blob.
func GrammargenBlobOverrideError(name string) error {
	entry := loadPreferredLanguageOverrideEntry(name)
	if entry == nil || entry.err == nil || errors.Is(entry.err, fs.ErrNotExist) {
		return nil
	}
	return entry.err
}

func preferredLanguageOverridePath(name string) string {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return ""
	}
	root := strings.TrimSpace(os.Getenv(grammargenBlobDirEnv))
	if root == "" {
		return ""
	}
	return filepath.Join(root, name+".bin")
}

func getPreferredLanguageOverrideCacheEntry(path string) *preferredLanguageOverrideCacheEntry {
	preferredLanguageOverrideCacheMu.Lock()
	defer preferredLanguageOverrideCacheMu.Unlock()
	if entry, ok := preferredLanguageOverrideCache[path]; ok {
		return entry
	}
	entry := &preferredLanguageOverrideCacheEntry{path: path}
	preferredLanguageOverrideCache[path] = entry
	return entry
}

func purgePreferredLanguageOverrideCache() {
	preferredLanguageOverrideCacheMu.Lock()
	defer preferredLanguageOverrideCacheMu.Unlock()
	preferredLanguageOverrideCache = map[string]*preferredLanguageOverrideCacheEntry{}
}
