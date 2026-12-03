//go:build !grammar_subset || grammar_subset_asm

package grammarruntime

import "sync"

var asmRuntimeOnce sync.Once

// RegisterAsmSupport registers the runtime support for asm.
func RegisterAsmSupport() {
	asmRuntimeOnce.Do(func() {
		registerAsmLexExact()
	})
}
