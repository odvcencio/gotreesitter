//go:build !grammar_subset || grammar_subset_textproto

package grammarruntime

import "sync"

var textprotoRuntimeOnce sync.Once

// RegisterTextprotoSupport registers the runtime support for textproto.
func RegisterTextprotoSupport() {
	textprotoRuntimeOnce.Do(func() {
		registerTextprotoLexExact()
	})
}
