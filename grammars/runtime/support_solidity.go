//go:build !grammar_subset || grammar_subset_solidity

package grammarruntime

import "sync"

var solidityRuntimeOnce sync.Once

// RegisterSoliditySupport registers the runtime support for solidity.
func RegisterSoliditySupport() {
	solidityRuntimeOnce.Do(func() {
		registerSolidityLexExact()
	})
}
