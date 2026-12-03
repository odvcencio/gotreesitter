//go:build !grammar_subset || grammar_subset_xml

package grammarruntime

import "sync"

var xmlRuntimeOnce sync.Once

// RegisterXmlSupport registers the runtime support for xml.
func RegisterXmlSupport() {
	xmlRuntimeOnce.Do(func() {
		registerXmlScanner()
		registerXmlLexExact()
		RegisterExternalScanner("xml", XMLExternalScanner{})
	})
}
