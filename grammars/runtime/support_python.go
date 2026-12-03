//go:build !grammar_subset || grammar_subset_python

package grammarruntime

import "sync"

var pythonRuntimeOnce sync.Once

// RegisterPythonSupport registers the runtime support for python.
func RegisterPythonSupport() {
	pythonRuntimeOnce.Do(func() {
		registerPythonScanner()
		registerPythonLexExact()
		registerPythonExternalLexStates()
		registerPythonReservedWords()
		RegisterExternalScanner("python", PythonExternalScanner{})
	})
}
