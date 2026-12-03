//go:build !grammar_subset || grammar_subset_json

package grammarruntime

import "sync"

var jsonRuntimeOnce sync.Once

// RegisterJsonSupport registers the runtime support for json.
func RegisterJsonSupport() {
	jsonRuntimeOnce.Do(func() {
		registerJsonLexExact()
	})
}
