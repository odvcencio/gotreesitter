//go:build !grammar_subset || grammar_subset_graphql

package grammarruntime

import "sync"

var graphqlRuntimeOnce sync.Once

// RegisterGraphqlSupport registers the runtime support for graphql.
func RegisterGraphqlSupport() {
	graphqlRuntimeOnce.Do(func() {
		registerGraphqlLexExact()
	})
}
