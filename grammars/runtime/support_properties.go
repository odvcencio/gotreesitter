//go:build !grammar_subset || grammar_subset_properties

package grammarruntime

import "sync"

var propertiesRuntimeOnce sync.Once

// RegisterPropertiesSupport registers the runtime support for properties.
func RegisterPropertiesSupport() {
	propertiesRuntimeOnce.Do(func() {
		registerPropertiesScanner()
		RegisterExternalScanner("properties", PropertiesExternalScanner{})
	})
}
