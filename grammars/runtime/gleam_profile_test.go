package grammarruntime

import (
	"crypto/sha256"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func TestGleamSelfConflictProfileRequiresExactBlob(t *testing.T) {
	PurgeEmbeddedLanguageCache()
	t.Cleanup(func() { PurgeEmbeddedLanguageCache() })
	lang := Language("gleam")
	// The blob carries its own policies (_statement_seq repetition rows); the
	// profile adds the integer self conflict after them.
	found := 0
	for _, p := range lang.ConflictPolicies {
		if p.Kind != gotreesitter.ConflictPolicyDeclaredSelfReduceReduceLongest {
			continue
		}
		found++
		if p.State != gotreesitter.ConflictPolicyAnyState || p.Lookahead != gotreesitter.ConflictPolicyAnyLookahead ||
			len(p.ReduceSymbols) != 1 || lang.SymbolNames[p.ReduceSymbols[0]] != "integer" {
			t.Fatalf("unexpected Gleam policy: %+v", p)
		}
	}
	if found != 1 {
		t.Fatalf("Gleam self-conflict policies=%d, want 1", found)
	}
	uncertified := &gotreesitter.Language{}
	if attachBuiltinLanguageRuntimeProfile("gleam", sha256.Sum256([]byte("uncertified Gleam")), uncertified) ||
		len(uncertified.ConflictPolicies) != 0 {
		t.Fatal("an uncertified Gleam blob received the self-conflict policy")
	}
}
