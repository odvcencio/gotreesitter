//go:build !grammar_subset || grammar_subset_csv

package grammarruntime

import "sync"

var csvRuntimeOnce sync.Once

// RegisterCsvSupport registers the runtime support for csv.
func RegisterCsvSupport() {
	csvRuntimeOnce.Do(func() {
		registerCsvLexExact()
	})
}
