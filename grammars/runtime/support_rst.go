//go:build !grammar_subset || grammar_subset_rst

package grammarruntime

import "sync"

var rstRuntimeOnce sync.Once

// RegisterRstSupport registers the runtime support for rst.
func RegisterRstSupport() {
	rstRuntimeOnce.Do(func() {
		registerRstScanner()
		RegisterExternalScanner("rst", RstExternalScanner{})
	})
}
