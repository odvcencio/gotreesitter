//go:build !grammar_subset || grammar_subset_org

package grammarruntime

import "sync"

var orgRuntimeOnce sync.Once

// RegisterOrgSupport registers the runtime support for org.
func RegisterOrgSupport() {
	orgRuntimeOnce.Do(func() {
		registerOrgScanner()
		registerOrgExternalLexStates()
		RegisterExternalScanner("org", OrgExternalScanner{})
	})
}
