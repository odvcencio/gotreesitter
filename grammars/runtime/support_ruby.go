//go:build !grammar_subset || grammar_subset_ruby

package grammarruntime

import "sync"

var rubyRuntimeOnce sync.Once

// RegisterRubySupport registers the runtime support for ruby.
func RegisterRubySupport() {
	rubyRuntimeOnce.Do(func() {
		registerRubyScanner()
		registerRubyLexExact()
		registerRubyExternalLexStates()
		RegisterExternalScanner("ruby", RubyExternalScanner{})
	})
}
