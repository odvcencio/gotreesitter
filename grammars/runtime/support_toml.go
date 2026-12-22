//go:build !grammar_subset || grammar_subset_toml

package grammarruntime

import "sync"

var tomlRuntimeOnce sync.Once

// RegisterTomlSupport registers the runtime support for toml.
func RegisterTomlSupport() {
	tomlRuntimeOnce.Do(func() {
		registerTomlScanner()
		registerTomlExternalLexStates()
		RegisterExternalScanner("toml", TomlExternalScanner{})
	})
}
