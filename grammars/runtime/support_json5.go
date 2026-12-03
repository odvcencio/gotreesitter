//go:build !grammar_subset || grammar_subset_json5

package grammarruntime

import "sync"

var json5RuntimeOnce sync.Once

// RegisterJson5Support registers the runtime support for json5.
func RegisterJson5Support() {
	json5RuntimeOnce.Do(func() {
		registerJson5LexExact()
	})
}
