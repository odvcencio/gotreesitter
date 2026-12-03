//go:build !grammar_subset || grammar_subset_hcl

package grammarruntime

import "sync"

var hclRuntimeOnce sync.Once

// RegisterHclSupport registers the runtime support for hcl.
func RegisterHclSupport() {
	hclRuntimeOnce.Do(func() {
		registerHclScannerSpec()
		registerHclScanMode()
		registerHclLexExact()
		RegisterExternalScanner("hcl", HclExternalScanner{})
	})
}
