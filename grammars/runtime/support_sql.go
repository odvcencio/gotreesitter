//go:build !grammar_subset || grammar_subset_sql

package grammarruntime

import "sync"

var sqlRuntimeOnce sync.Once

// RegisterSqlSupport registers the runtime support for sql.
func RegisterSqlSupport() {
	sqlRuntimeOnce.Do(func() {
		registerSqlScanner()
		registerSqlLexExact()
		registerSqlExternalLexStates()
		RegisterExternalScanner("sql", SqlExternalScanner{})
	})
}
