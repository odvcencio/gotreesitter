package grammars

import (
	"sort"
	"strings"
	"testing"
)

// DetectLanguageByName consults linguistToGrammar before extensionAliases
// (registry.go: the linguist result is returned directly). A linguist key
// that is also a registered extension alias of a different grammar would
// therefore silently shadow that alias. This test pins that no such
// collision exists; a future collision fails here with the names.
func TestLinguistKeysDoNotCollideWithExtensionAliases(t *testing.T) {
	ensureReady()

	registryMu.RLock()
	aliases := make(map[string]string, len(extensionAliases))
	for alias, canonical := range extensionAliases {
		aliases[alias] = canonical
	}
	registryMu.RUnlock()

	var collisions []string
	for key, grammar := range linguistToGrammar {
		if canonical, ok := aliases[key]; ok && canonical != grammar {
			collisions = append(collisions, key+" (linguist+"+grammar+" vs extension alias of "+canonical+")")
		}
	}
	sort.Strings(collisions)
	if len(collisions) > 0 {
		t.Fatalf("linguist keys colliding with extension aliases of a different grammar:\n%s", strings.Join(collisions, "\n"))
	}
}
