//go:build !grammar_subset || grammar_subset_jinja2

package grammarruntime

import "sync"

var jinja2RuntimeOnce sync.Once

// RegisterJinja2Support registers the runtime support for jinja2.
func RegisterJinja2Support() {
	jinja2RuntimeOnce.Do(func() {
		registerJinja2LexExact()
	})
}
