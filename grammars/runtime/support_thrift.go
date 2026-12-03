//go:build !grammar_subset || grammar_subset_thrift

package grammarruntime

import "sync"

var thriftRuntimeOnce sync.Once

// RegisterThriftSupport registers the runtime support for thrift.
func RegisterThriftSupport() {
	thriftRuntimeOnce.Do(func() {
		registerThriftLexExact()
	})
}
