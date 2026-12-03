//go:build !grammar_subset || grammar_subset_ocaml

package grammarruntime

import "sync"

var ocamlRuntimeOnce sync.Once

// RegisterOcamlSupport registers the runtime support for ocaml.
func RegisterOcamlSupport() {
	ocamlRuntimeOnce.Do(func() {
		registerOcamlScanner()
		RegisterExternalScanner("ocaml", OcamlExternalScanner{})
	})
}
