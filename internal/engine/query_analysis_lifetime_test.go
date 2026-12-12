package engine

import (
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestQueryChildAnalysisLanguageLifetime(t *testing.T) {
	langA := NewLanguage(&LanguageFields{LanguageName: "lifetime_a"})
	langB := NewLanguage(&LanguageFields{LanguageName: "lifetime_b"})

	a1 := languageChildAnalysisFor(langA)
	a2 := languageChildAnalysisFor(langA)
	if a1 == nil || a1 != a2 {
		t.Fatal("simultaneous calls for one language did not return the same analysis")
	}
	if languageChildAnalysisFor(langB) == a1 {
		t.Fatal("distinct languages shared one child analysis")
	}
	if got := languageChildAnalysisFor(nil); got == nil {
		t.Fatal("nil language returned a nil analysis")
	}

	// Concurrent first users of one live language share one analysis.
	langC := NewLanguage(&LanguageFields{LanguageName: "lifetime_c"})
	const workers = 16
	results := make([]*languageChildAnalysis, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = languageChildAnalysisFor(langC)
		}(i)
	}
	close(start)
	wg.Wait()
	for i := 1; i < workers; i++ {
		if results[i] != results[0] {
			t.Fatal("concurrent calls for one language returned distinct analyses")
		}
	}

	// A temporary language (including an ok=false analysis) must be
	// collectable once no caller retains it: no process-global cache may
	// keep it (and its backing tables) alive. The finalizer is on a
	// separate backing array referenced by the language, following the
	// collectible pattern in language_test.go, not on the cyclic language
	// itself.
	done := make(chan struct{})
	makeLifetimeSentinelLanguage(done)
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		runtime.GC()
		select {
		case <-done:
			return
		case <-deadline.C:
			t.Fatal("temporary language was retained after becoming unreachable (global analysis cache?)")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

//go:noinline
func makeLifetimeSentinelLanguage(done chan<- struct{}) {
	backing := new([128]SymbolMetadata)
	runtime.SetFinalizer(backing, func(*[128]SymbolMetadata) { close(done) })
	lang := NewLanguage(&LanguageFields{
		LanguageName:   "lifetime_temporary",
		SymbolMetadata: backing[:],
	})
	analysis := languageChildAnalysisFor(lang)
	runtime.KeepAlive(analysis)
	runtime.KeepAlive(lang)
}
