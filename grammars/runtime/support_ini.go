//go:build !grammar_subset || grammar_subset_ini

package grammarruntime

import "sync"

var iniRuntimeOnce sync.Once

// RegisterIniSupport registers the runtime support for ini.
func RegisterIniSupport() {
	iniRuntimeOnce.Do(func() {
		registerIniLexExact()
	})
}
