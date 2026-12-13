//go:build !grammar_subset

package grammars

import (
	"errors"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// TestOutlineOwnerRulesNotCachedForEntryWithoutLanguage reproduces the
// reviewer sequence: a name is registered without a loader (Register
// normalizes the nil loader to a stub returning nil), OutlineOwnerRules is
// called for it, and the original entry is registered again. The empty
// result for the loader-less entry must not be cached under the language
// name, or the re-registered real entry would keep returning no rules.
func TestOutlineOwnerRulesNotCachedForEntryWithoutLanguage(t *testing.T) {
	outlineOwnerRuleCache.Delete("go")

	orig := DetectLanguageByName("go")
	if orig == nil {
		t.Fatal("go not registered")
	}
	saved := *orig
	t.Cleanup(func() {
		Register(saved)
		outlineOwnerRuleCache.Delete("go")
	})

	Register(LangEntry{Name: "go", Extensions: []string{".go"}})
	nilEntry := DetectLanguageByName("go")
	if nilEntry == nil {
		t.Fatal("go entry not found after registering it without a loader")
	}
	if got := OutlineOwnerRules(*nilEntry); len(got) != 0 {
		t.Fatalf("OutlineOwnerRules(go without a loader) = %d rules, want 0", len(got))
	}
	if _, ok := outlineOwnerRuleCache.Load("go"); ok {
		t.Fatal("OutlineOwnerRules cached a result for an entry whose loader returned no language")
	}

	Register(saved)
	real := DetectLanguageByName("go")
	if real == nil {
		t.Fatal("go entry not found after re-registering the original entry")
	}
	if got := OutlineOwnerRules(*real); len(got) != 1 {
		t.Fatalf("OutlineOwnerRules(go) after re-registering the real loader = %d rules, want 1", len(got))
	}
}

// TestParseEntryWithoutLanguageReportsEntryError checks that an entry
// registered without a loader reports errEntryWithoutLanguage from Parse
// (and NewHighlighter), as it did before Register normalized a nil loader
// to a callable stub, instead of falling through to the parser's
// ErrNoLanguage for a nil language.
func TestParseEntryWithoutLanguageReportsEntryError(t *testing.T) {
	preserveRegistryState(t)

	const name = "zz_outline_no_loader"
	Register(LangEntry{
		Name:       name,
		Extensions: []string{".zz-outline-no-loader"},
		// Language is intentionally nil: no loader was supplied.
	})

	entry := DetectLanguageByName(name)
	if entry == nil {
		t.Fatalf("entry %q not found after Register", name)
	}

	tree, err := entry.Parse([]byte("hello\n"))
	if tree != nil {
		tree.Release()
		t.Fatalf("Parse on entry without a loader returned a tree, want nil")
	}
	if !errors.Is(err, errEntryWithoutLanguage) {
		t.Fatalf("Parse error = %v, want errEntryWithoutLanguage (%v)", err, errEntryWithoutLanguage)
	}
	if errors.Is(err, gotreesitter.ErrNoLanguage) {
		t.Fatalf("Parse error = %v, must not be the parser's ErrNoLanguage", err)
	}

	if _, err := entry.NewHighlighter(); !errors.Is(err, errEntryWithoutLanguage) {
		t.Fatalf("NewHighlighter error = %v, want errEntryWithoutLanguage (%v)", err, errEntryWithoutLanguage)
	}
}
