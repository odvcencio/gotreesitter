//go:build !grammar_subset || grammar_subset_ledger

package grammarruntime

import "sync"

var ledgerRuntimeOnce sync.Once

// RegisterLedgerSupport registers the runtime support for ledger.
func RegisterLedgerSupport() {
	ledgerRuntimeOnce.Do(func() {
		registerLedgerLexExact()
	})
}
