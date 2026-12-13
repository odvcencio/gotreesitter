package grammarruntime

import (
	"testing"
	"time"
)

// TestPurgeEmbeddedLanguageCacheStaleEntry pins the purge fix: purging must
// detach every old entry from the LRU, and recording use of a pre-purge
// (stale) entry must not relink a dead LRU element or resurrect the entry.
// Without the fix the stale record either corrupts the LRU length
// accounting or makes enforceEmbeddedLanguageLimitLocked loop forever when
// later loads run.
func TestPurgeEmbeddedLanguageCacheStaleEntry(t *testing.T) {
	// Save the cache limit and idle TTL this test found (they may come
	// from GOTREESITTER_GRAMMAR_CACHE_LIMIT) and restore them afterwards,
	// instead of forcing the defaults on every later test in the process.
	_, origLimit := EmbeddedLanguageCacheStats()
	origTTL, _ := EmbeddedLanguageIdleConfig()
	t.Cleanup(func() {
		SetEmbeddedLanguageCacheLimit(origLimit)
		SetEmbeddedLanguageIdleTTL(origTTL)
		PurgeEmbeddedLanguageCache()
	})

	// Start from a known-empty, unlimited cache.
	SetEmbeddedLanguageCacheLimit(-1)
	SetEmbeddedLanguageIdleTTL(0)
	PurgeEmbeddedLanguageCache()

	SetEmbeddedLanguageCacheLimit(2)
	_ = GoLanguage()

	embeddedLanguageCacheMu.Lock()
	stale := embeddedLanguageCache["go.bin"]
	embeddedLanguageCacheMu.Unlock()
	if stale == nil {
		t.Fatal("go.bin not in embedded cache after GoLanguage()")
	}

	PurgeEmbeddedLanguageCache()

	embeddedLanguageCacheMu.Lock()
	staleNode := stale.lruNode
	embeddedLanguageCacheMu.Unlock()
	if staleNode != nil {
		t.Fatal("purge left a stale lruNode on the pre-purge entry; want nil")
	}

	recordEmbeddedLanguageUse(stale)

	embeddedLanguageCacheMu.Lock()
	lruLen := embeddedLanguageLRU.Len()
	mapLen := len(embeddedLanguageCache)
	embeddedLanguageCacheMu.Unlock()
	if lruLen != mapLen {
		t.Fatalf("after recording stale entry: LRU length = %d, map length = %d; want equal", lruLen, mapLen)
	}
	if mapLen != 0 {
		t.Fatalf("stale entry resurrected into cache: map length = %d, want 0", mapLen)
	}

	// Loading past the limit after the stale record must terminate and
	// hold at most the limit. Run it in a goroutine with a deadline so a
	// looping enforceEmbeddedLanguageLimitLocked fails instead of hanging.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = GoLanguage()
		_ = CssLanguage()
		_ = JsonLanguage()
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("loading three languages with limit 2 did not finish within 20s (possible infinite loop in enforceEmbeddedLanguageLimitLocked)")
	}

	loaded, limit := EmbeddedLanguageCacheStats()
	if limit != 2 {
		t.Fatalf("cache limit = %d, want 2", limit)
	}
	if loaded > 2 {
		t.Fatalf("cache holds %d entries with limit 2; want at most 2", loaded)
	}

	embeddedLanguageCacheMu.Lock()
	lruLen = embeddedLanguageLRU.Len()
	mapLen = len(embeddedLanguageCache)
	embeddedLanguageCacheMu.Unlock()
	if lruLen != mapLen {
		t.Fatalf("after loading three languages: LRU length = %d, map length = %d; want equal", lruLen, mapLen)
	}
}
