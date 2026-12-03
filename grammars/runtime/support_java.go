//go:build !grammar_subset || grammar_subset_java

package grammarruntime

import "sync"

var javaRuntimeOnce sync.Once

// RegisterJavaSupport registers the runtime support for java.
func RegisterJavaSupport() {
	javaRuntimeOnce.Do(func() {
		registerJavaLexExact()
		registerBuiltinTokenSourceFactory("java", NewJavaTokenSourceOrEOF)
	})
}
