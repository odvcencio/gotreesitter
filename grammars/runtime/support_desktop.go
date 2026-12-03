//go:build !grammar_subset || grammar_subset_desktop

package grammarruntime

import "sync"

var desktopRuntimeOnce sync.Once

// RegisterDesktopSupport registers the runtime support for desktop.
func RegisterDesktopSupport() {
	desktopRuntimeOnce.Do(func() {
		registerDesktopLexExact()
	})
}
