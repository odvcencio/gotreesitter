//go:build tinygo

package grammarruntime

// Under TinyGo, avoid spawning a background ticker goroutine so consumers built
// with -scheduler=none compile cleanly. Idle entries are still evicted lazily on
// cache access and config updates via evictIdleEmbeddedLanguagesLocked.
func startEmbeddedLanguageJanitorLocked()   {}
func stopEmbeddedLanguageJanitorLocked()    {}
func restartEmbeddedLanguageJanitorLocked() {}
