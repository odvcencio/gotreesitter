//go:build !grammar_subset || grammar_subset_proto

package grammarruntime

import "sync"

var protoRuntimeOnce sync.Once

// RegisterProtoSupport registers the runtime support for proto.
func RegisterProtoSupport() {
	protoRuntimeOnce.Do(func() {
		registerProtoLexExact()
	})
}
