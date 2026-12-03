//go:build !grammar_subset || grammar_subset_clojure

package grammarruntime

import "sync"

var clojureRuntimeOnce sync.Once

// RegisterClojureSupport registers the runtime support for clojure.
func RegisterClojureSupport() {
	clojureRuntimeOnce.Do(func() {
		registerClojureLexExact()
	})
}
