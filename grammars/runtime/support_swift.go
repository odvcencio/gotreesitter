//go:build !grammar_subset || grammar_subset_swift

package grammarruntime

import "sync"

var swiftRuntimeOnce sync.Once

// RegisterSwiftSupport registers the runtime support for swift.
func RegisterSwiftSupport() {
	swiftRuntimeOnce.Do(func() {
		registerSwiftScanner()
		RegisterExternalScanner("swift", SwiftExternalScanner{})
	})
}
