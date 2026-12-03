//go:build !grammar_subset || grammar_subset_embedded_template

package grammarruntime

import "sync"

var embeddedTemplateRuntimeOnce sync.Once

// RegisterEmbedded_templateSupport registers the runtime support for embedded_template.
func RegisterEmbedded_templateSupport() {
	embeddedTemplateRuntimeOnce.Do(func() {
		registerEmbeddedTemplateLexExact()
	})
}
