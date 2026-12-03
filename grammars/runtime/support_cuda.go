//go:build !grammar_subset || grammar_subset_cuda

package grammarruntime

import "sync"

var cudaRuntimeOnce sync.Once

// RegisterCudaSupport registers the runtime support for cuda.
func RegisterCudaSupport() {
	cudaRuntimeOnce.Do(func() {
		registerCudaScanner()
		registerCudaLexExact()
		registerCudaExternalLexStates()
		RegisterExternalScanner("cuda", CudaExternalScanner{})
	})
}
