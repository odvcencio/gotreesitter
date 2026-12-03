//go:build !grammar_subset || grammar_subset_sparql

package grammarruntime

import "sync"

var sparqlRuntimeOnce sync.Once

// RegisterSparqlSupport registers the runtime support for sparql.
func RegisterSparqlSupport() {
	sparqlRuntimeOnce.Do(func() {
		registerSparqlLexExact()
	})
}
