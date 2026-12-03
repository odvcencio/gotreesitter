//go:build !grammar_subset || grammar_subset_llvm

package grammarruntime

import "sync"

var llvmRuntimeOnce sync.Once

// RegisterLlvmSupport registers the runtime support for llvm.
func RegisterLlvmSupport() {
	llvmRuntimeOnce.Do(func() {
		registerLlvmLexExact()
	})
}
