//go:build !grammar_subset || grammar_subset_scss

package grammarruntime

import "sync"

var scssRuntimeOnce sync.Once

// RegisterScssSupport registers the runtime support for scss.
func RegisterScssSupport() {
	scssRuntimeOnce.Do(func() {
		registerScssScanner()
		RegisterExternalScanner("scss", ScssExternalScanner{})
	})
}
