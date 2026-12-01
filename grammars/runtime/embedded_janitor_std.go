//go:build !tinygo

package grammarruntime

import "time"

var (
	embeddedLanguageJanitorStop  chan struct{}
	embeddedLanguageJanitorAlive bool
)

func startEmbeddedLanguageJanitorLocked() {
	if embeddedLanguageJanitorAlive || embeddedLanguageIdleTTL <= 0 {
		return
	}
	if embeddedLanguageIdleSweep <= 0 {
		embeddedLanguageIdleSweep = 30 * time.Second
	}
	stop := make(chan struct{})
	embeddedLanguageJanitorStop = stop
	embeddedLanguageJanitorAlive = true
	sweep := embeddedLanguageIdleSweep

	go func() {
		ticker := time.NewTicker(sweep)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				embeddedLanguageCacheMu.Lock()
				evictIdleEmbeddedLanguagesLocked(time.Now())
				embeddedLanguageCacheMu.Unlock()
			case <-stop:
				return
			}
		}
	}()
}

func stopEmbeddedLanguageJanitorLocked() {
	if !embeddedLanguageJanitorAlive {
		return
	}
	close(embeddedLanguageJanitorStop)
	embeddedLanguageJanitorStop = nil
	embeddedLanguageJanitorAlive = false
}

func restartEmbeddedLanguageJanitorLocked() {
	if embeddedLanguageJanitorAlive {
		stopEmbeddedLanguageJanitorLocked()
		if embeddedLanguageIdleTTL > 0 {
			startEmbeddedLanguageJanitorLocked()
		}
	}
}
