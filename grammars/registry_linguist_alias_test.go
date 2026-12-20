package grammars

import (
	"sort"
	"strings"
	"testing"
)

func TestRegisterExtensionReplacesNormalizedAliases(t *testing.T) {
	preserveRegistryState(t)
	const (
		ownerA = "zz_alias_owner_a"
		ownerB = "zz_alias_owner_b"
		direct = "zz_alias_direct_target"
	)
	lookup := func(name, want string) {
		t.Helper()
		got := DetectLanguageByName(name)
		if got == nil && want == "" {
			return
		}
		if got == nil || got.Name != want {
			t.Errorf("DetectLanguageByName(%q) = %v, want %q", name, got, want)
		}
	}

	RegisterExtension(ExtensionEntry{Name: direct})
	RegisterExtension(ExtensionEntry{
		Name:    ownerA,
		Aliases: []string{"  ZzMiXeD  ", "zz_stale", " ZZ_shared ", " \t ", " " + ownerA + " ", direct, " js "},
	})
	lookup(" zzMiXeD ", ownerA)
	lookup(direct, direct)
	if DetectLanguageByName("javascript") != nil { // JavaScript may be absent in a subset build.
		lookup(" JS ", "javascript")
	}
	registryMu.RLock()
	_, empty := extensionAliases[""]
	_, self := extensionAliases[ownerA]
	registryMu.RUnlock()
	if empty || self {
		t.Fatalf("registered invalid aliases: empty=%t self=%t", empty, self)
	}

	RegisterExtension(ExtensionEntry{Name: ownerB, Aliases: []string{"ZZ_SHARED", "zz_other"}})
	RegisterExtension(ExtensionEntry{Name: ownerA, Aliases: []string{" ZZ_Fresh "}})
	lookup("zzmixed", "")
	lookup("zz_stale", "")
	lookup("zz_fresh", ownerA)
	lookup("zz_shared", ownerB)
	lookup("zz_other", ownerB)

	Register(LangEntry{Name: ownerA})
	lookup("zz_fresh", ownerA)
	RegisterExtension(ExtensionEntry{Name: ownerA})
	lookup("zz_fresh", "")
	lookup("zz_shared", ownerB)
}

func TestDetectLanguageByNameMatchesMixedCaseExtension(t *testing.T) {
	preserveRegistryState(t)
	RegisterExtension(ExtensionEntry{
		Name:    "ZzMixedLang",
		Aliases: []string{"zzmixedlang", "ZZ_ML"},
	})
	for _, query := range []string{"ZzMixedLang", "zzmixedlang", "  ZZMIXEDLANG  ", "zz_ml", "ZZ_ML"} {
		got := DetectLanguageByName(query)
		if got == nil || got.Name != "ZzMixedLang" {
			t.Errorf("DetectLanguageByName(%q) = %v, want %q", query, got, "ZzMixedLang")
		}
	}
}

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
