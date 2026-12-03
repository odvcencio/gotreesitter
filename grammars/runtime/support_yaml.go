//go:build !grammar_subset || grammar_subset_yaml

package grammarruntime

import "sync"

var yamlRuntimeOnce sync.Once

// RegisterYamlSupport registers the runtime support for yaml.
func RegisterYamlSupport() {
	yamlRuntimeOnce.Do(func() {
		registerYamlScanner()
		registerYamlExternalLexStates()
		RegisterExternalScanner("yaml", YamlExternalScanner{})
	})
}
