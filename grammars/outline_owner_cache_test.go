//go:build !grammar_subset

package grammars

import (
	"errors"
	"reflect"
	"sync/atomic"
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

// TestEntryReRegisteredWithLoaderParses covers the supported pattern of
// registering an entry without a loader, copying it out of the registry,
// setting a real loader, and registering it again. The copy must not carry
// any sticky "no loader" marker from the first registration: after the
// second Register, Parse and NewHighlighter work and ParseSupportFor
// finds the entry.
func TestEntryReRegisteredWithLoaderParses(t *testing.T) {
	preserveRegistryState(t)

	goEntry := DetectLanguageByName("go")
	if goEntry == nil {
		t.Fatal("go not registered")
	}
	const name = "zz_outline_reregistered"
	Register(LangEntry{Name: name, Extensions: []string{".zz-outline-reregistered"}})
	registered := DetectLanguageByName(name)
	if registered == nil {
		t.Fatalf("entry %q not found after Register without a loader", name)
	}
	e := *registered
	e.Language = goEntry.Language
	Register(e)

	got := DetectLanguageByName(name)
	if got == nil {
		t.Fatalf("entry %q not found after re-registering with a loader", name)
	}
	if got.Language == nil || got.Language() == nil {
		t.Fatal("re-registered entry has no working loader")
	}
	tree, err := got.Parse([]byte("package main\n"))
	if tree != nil {
		tree.Release()
	}
	if errors.Is(err, errEntryWithoutLanguage) {
		t.Errorf("Parse after re-registering with a real loader = %v (Language() returns a non-nil *Language)", err)
	} else if err != nil {
		t.Errorf("Parse err = %v", err)
	}
	if _, err := got.NewHighlighter(); errors.Is(err, errEntryWithoutLanguage) {
		t.Errorf("NewHighlighter after re-registering with a real loader = %v", err)
	} else if err != nil {
		t.Errorf("NewHighlighter err = %v", err)
	}
	if _, ok := ParseSupportFor(name); !ok {
		t.Errorf("ParseSupportFor(%q) = not found, although the entry has a working loader", name)
	}
}

// TestOutlineOwnerRulesNotServedFromStaleEntryCopy covers a copy of an
// entry taken before a re-registration refilling the name-keyed outline
// cache: rules gated against the old grammar must not be served for the
// language now registered under that name.
func TestOutlineOwnerRulesNotServedFromStaleEntryCopy(t *testing.T) {
	preserveRegistryState(t)
	outlineOwnerRuleCache.Delete("go")
	t.Cleanup(func() { outlineOwnerRuleCache.Delete("go") })

	orig := DetectLanguageByName("go")
	jsonEntry := DetectLanguageByName("json")
	if orig == nil || jsonEntry == nil {
		t.Fatal("go or json not registered")
	}
	old := *orig
	repl := old
	repl.Language = jsonEntry.Language // a grammar without method_declaration
	Register(repl)
	_ = OutlineOwnerRules(old) // stale copy, gated against the old Go grammar

	cur := DetectLanguageByName("go")
	if cur == nil {
		t.Fatal("go entry not found after re-registering it with json's loader")
	}
	got := OutlineOwnerRules(*cur)
	outlineOwnerRuleCache.Delete("go")
	fresh := OutlineOwnerRules(*cur)
	if len(got) != len(fresh) {
		t.Errorf("OutlineOwnerRules(registered go) = %d rules from the cache, %d when recomputed for the registered grammar", len(got), len(fresh))
	}
}

// TestRegisterDropsInferredTagsQueryCache covers Register replacing an
// entry whose inferred tags query was cached by name: the stale query
// gated against the previous grammar must not be served afterwards.
func TestRegisterDropsInferredTagsQueryCache(t *testing.T) {
	preserveRegistryState(t)
	const name = "zz_outline_tags_cache"
	t.Cleanup(func() { inferredTagsQueryCache.Delete(name) })

	jsonEntry := DetectLanguageByName("json")
	goEntry := DetectLanguageByName("go")
	if jsonEntry == nil || goEntry == nil {
		t.Fatal("go or json not registered")
	}
	Register(LangEntry{Name: name, Extensions: []string{".zz-outline-tags"}, Language: jsonEntry.Language})
	registered := DetectLanguageByName(name)
	if registered == nil {
		t.Fatalf("entry %q not found after Register", name)
	}
	_ = ResolveTagsQuery(*registered)
	Register(LangEntry{Name: name, Extensions: []string{".zz-outline-tags"}, Language: goEntry.Language})
	registered = DetectLanguageByName(name)
	if registered == nil {
		t.Fatalf("entry %q not found after re-registering it", name)
	}
	second := ResolveTagsQuery(*registered)
	inferredTagsQueryCache.Delete(name)
	fresh := ResolveTagsQuery(*registered)
	if fresh == "" {
		t.Fatal("ResolveTagsQuery for the re-registered go entry recomputes to empty")
	}
	if second != fresh {
		t.Errorf("ResolveTagsQuery after re-Register returned the old grammar's query (len %d), recomputed len %d", len(second), len(fresh))
	}
}

// TestInferredTagsQueryNotServedFromStaleEntryCopy covers a copy of an
// entry taken before a re-registration refilling the name-keyed tags
// cache: a query inferred against the old grammar must not be served
// for the language now registered under that name. Register drops the
// cached entry, but the stale copy can refill it afterwards, so the
// cache must key validity on the entry's registration generation.
func TestInferredTagsQueryNotServedFromStaleEntryCopy(t *testing.T) {
	preserveRegistryState(t)
	const name = "zz_outline_tags_stale_copy"
	t.Cleanup(func() { inferredTagsQueryCache.Delete(name) })

	jsonEntry := DetectLanguageByName("json")
	goEntry := DetectLanguageByName("go")
	if jsonEntry == nil || goEntry == nil {
		t.Fatal("go or json not registered")
	}
	Register(LangEntry{Name: name, Extensions: []string{".zz-outline-tags"}, Language: jsonEntry.Language})
	registered := DetectLanguageByName(name)
	if registered == nil {
		t.Fatalf("entry %q not found after Register", name)
	}
	old := *registered
	Register(LangEntry{Name: name, Extensions: []string{".zz-outline-tags"}, Language: goEntry.Language})
	_ = ResolveTagsQuery(old) // stale copy refills the cache with json's result

	curEntry := DetectLanguageByName(name)
	if curEntry == nil {
		t.Fatalf("entry %q not found after re-registering it", name)
	}
	cur := *curEntry
	got := ResolveTagsQuery(cur)
	inferredTagsQueryCache.Delete(name)
	fresh := ResolveTagsQuery(cur)
	if fresh == "" {
		t.Fatal("ResolveTagsQuery for the re-registered go entry recomputes to empty")
	}
	if got != fresh {
		t.Errorf("ResolveTagsQuery returned the stale copy's query (len %d), recomputed len %d", len(got), len(fresh))
	}
}

// TestTagsQueryCacheAvoidsLoaderOnHit registers a counting loader under a
// test name and resolves its tags query twice: the first call may load
// the language once to infer the query, the second must be served from
// the generation-keyed cache without calling the loader at all. Keying
// the cache on the loaded *Language called the loader on every call
// (to compare pointers) and could never hit after a loader eviction
// handed back a fresh *Language.
func TestTagsQueryCacheAvoidsLoaderOnHit(t *testing.T) {
	preserveRegistryState(t)
	const name = "zz_gen_tags_loader"
	t.Cleanup(func() { inferredTagsQueryCache.Delete(name) })

	goEntry := DetectLanguageByName("go")
	if goEntry == nil || goEntry.Language == nil {
		t.Fatal("go not registered")
	}
	var calls atomic.Int32
	loader := goEntry.Language
	Register(LangEntry{
		Name:       name,
		Extensions: []string{".zz-gen-tags-loader"},
		Language: func() *gotreesitter.Language {
			calls.Add(1)
			return loader()
		},
	})
	registered := DetectLanguageByName(name)
	if registered == nil {
		t.Fatalf("entry %q not found after Register", name)
	}
	entry := *registered
	if entry.gen == 0 {
		t.Fatal("registered entry copy carries gen 0, want its registration generation")
	}

	first := ResolveTagsQuery(entry)
	if first == "" {
		t.Fatal("first ResolveTagsQuery recomputed to empty")
	}
	if got := calls.Load(); got > 1 {
		t.Fatalf("first ResolveTagsQuery called the loader %d times, want at most 1", got)
	}
	second := ResolveTagsQuery(entry)
	if second != first {
		t.Errorf("second ResolveTagsQuery = %q, want the cached first result", second)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("second ResolveTagsQuery called the loader again (total %d calls), want a cache hit with no loader call", got)
	}
}

// TestOutlineOwnerRulesCacheAvoidsLoaderOnHit is the outline-owner half
// of the generation-keyed cache contract: with a counting loader
// registered for "go" (the only name with candidate owner rules), the
// first OutlineOwnerRules call loads once and the second is served from
// the cache without calling the loader at all.
func TestOutlineOwnerRulesCacheAvoidsLoaderOnHit(t *testing.T) {
	preserveRegistryState(t)
	t.Cleanup(func() { outlineOwnerRuleCache.Delete("go") })

	orig := DetectLanguageByName("go")
	if orig == nil {
		t.Fatal("go not registered")
	}
	var calls atomic.Int32
	loader := orig.Language
	repl := *orig
	repl.Language = func() *gotreesitter.Language {
		calls.Add(1)
		return loader()
	}
	Register(repl)
	registered := DetectLanguageByName("go")
	if registered == nil {
		t.Fatal("go entry not found after re-registering it")
	}
	entry := *registered
	if entry.gen == 0 {
		t.Fatal("registered entry copy carries gen 0, want its registration generation")
	}

	first := OutlineOwnerRules(entry)
	if len(first) != 1 {
		t.Fatalf("first OutlineOwnerRules(go) = %d rules, want 1", len(first))
	}
	if got := calls.Load(); got > 1 {
		t.Fatalf("first OutlineOwnerRules called the loader %d times, want at most 1", got)
	}
	second := OutlineOwnerRules(entry)
	if len(second) != len(first) {
		t.Errorf("second OutlineOwnerRules(go) = %d rules, want the cached %d", len(second), len(first))
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("second OutlineOwnerRules called the loader again (total %d calls), want a cache hit with no loader call", got)
	}
}

// TestCacheEntryTypesHoldNoLanguage asserts neither generation-keyed
// cache value retains a *gotreesitter.Language: a cached *Language
// would keep its grammar alive after the loader evicts it and would
// miss on every call once the loader hands back a fresh pointer.
func TestCacheEntryTypesHoldNoLanguage(t *testing.T) {
	langType := reflect.TypeOf((*gotreesitter.Language)(nil))
	for _, tc := range []struct {
		name string
		typ  reflect.Type
	}{
		{"inferredTagsQueryCacheEntry", reflect.TypeOf(inferredTagsQueryCacheEntry{})},
		{"outlineOwnerRuleCacheEntry", reflect.TypeOf(outlineOwnerRuleCacheEntry{})},
	} {
		if _, ok := tc.typ.FieldByName("gen"); !ok {
			t.Errorf("%s has no gen field to key validity on", tc.name)
		}
		for i := 0; i < tc.typ.NumField(); i++ {
			field := tc.typ.Field(i)
			if field.Type == langType {
				t.Errorf("%s.%s is *gotreesitter.Language; cache values must hold only gen and the result", tc.name, field.Name)
			}
		}
	}
}

// TestOverrideTagsQueryAvoidsLoader registers a counting loader under
// "python", a name from the inferredTagsQueryOverrides table: resolving
// its tags query must return the override constant without calling the
// loader at all. The original registration is restored in Cleanup.
func TestOverrideTagsQueryAvoidsLoader(t *testing.T) {
	preserveRegistryState(t)
	const name = "python"
	want, ok := inferredTagsQueryOverrides[name]
	if !ok || want == "" {
		t.Fatalf("test premise broken: %q is not an override-table name", name)
	}
	orig := DetectLanguageByName(name)
	if orig == nil {
		t.Fatalf("%s not registered", name)
	}
	saved := *orig
	t.Cleanup(func() {
		Register(saved)
		inferredTagsQueryCache.Delete(name)
	})

	var calls atomic.Int32
	loader := saved.Language
	Register(LangEntry{
		Name:       name,
		Extensions: []string{".zz-override-python"},
		Language: func() *gotreesitter.Language {
			calls.Add(1)
			return loader()
		},
	})
	registered := DetectLanguageByName(name)
	if registered == nil {
		t.Fatalf("entry %q not found after Register", name)
	}
	got := ResolveTagsQuery(*registered)
	if got != want {
		t.Errorf("ResolveTagsQuery(%s) did not return the override row", name)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("ResolveTagsQuery(%s) called the loader %d times, want 0 for an override row", name, n)
	}
}
