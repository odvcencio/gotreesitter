//go:build !grammar_subset || grammar_subset_objc

package grammarruntime

import "sync"

var objcRuntimeOnce sync.Once

// RegisterObjcSupport registers the runtime support for objc.
func RegisterObjcSupport() {
	objcRuntimeOnce.Do(func() {
		registerObjcLexExact()
	})
}
