//go:build !grammar_subset || grammar_subset_glsl

package grammarruntime

import "sync"

var glslRuntimeOnce sync.Once

// RegisterGlslSupport registers the runtime support for glsl.
func RegisterGlslSupport() {
	glslRuntimeOnce.Do(func() {
		registerGlslLexExact()
	})
}
