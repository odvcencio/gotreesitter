package grammars

import (
	"strings"
	"testing"
)

// TestDetectLanguageConcurrentRegisterRace checks that reading an entry
// returned by DetectLanguage does not race a concurrent Register of the
// same name. Stored entries are read-only and Register stores a
// replacement pointer instead of writing through the old entry, so the
// held entry keeps the old registration.
func TestDetectLanguageConcurrentRegisterRace(t *testing.T) {
	preserveRegistryState(t)

	const name = "zz_detect_race"
	Register(LangEntry{
		Name:           name,
		Extensions:     []string{".zz-detect-race"},
		Shebangs:       []string{"#!/usr/bin/env zz-detect-race"},
		HighlightQuery: "(a) @x",
	})
	// Settle the lazy highlight and extension-index work triggered by
	// the registration before taking the entry under test.
	if DetectLanguage("sample.zz-detect-race") == nil {
		t.Fatalf("DetectLanguage(sample.zz-detect-race) = nil after Register")
	}

	e := DetectLanguage("sample.zz-detect-race")
	if e == nil {
		t.Fatalf("DetectLanguage(sample.zz-detect-race) = nil")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Register(LangEntry{
			Name:           name,
			Extensions:     []string{".zz-detect-race"},
			Shebangs:       []string{"#!/usr/bin/env zz-detect-race"},
			HighlightQuery: "(b) @x",
		})
		_ = DetectLanguageByName(name)
	}()
	_ = e.HighlightQuery
	<-done

	if e.HighlightQuery != "(a) @x" {
		t.Errorf("entry obtained before re-Register has HighlightQuery %q, want old %q", e.HighlightQuery, "(a) @x")
	}
}

// TestDetectLanguageByNameConcurrentRegisterRace is the
// DetectLanguageByName half of TestDetectLanguageConcurrentRegisterRace.
func TestDetectLanguageByNameConcurrentRegisterRace(t *testing.T) {
	preserveRegistryState(t)

	const name = "zz_detect_by_name_race"
	Register(LangEntry{
		Name:           name,
		Extensions:     []string{".zz-detect-by-name-race"},
		Shebangs:       []string{"#!/usr/bin/env zz-detect-by-name-race"},
		HighlightQuery: "(a) @x",
	})
	if DetectLanguageByName(name) == nil {
		t.Fatalf("DetectLanguageByName(%q) = nil after Register", name)
	}

	e := DetectLanguageByName(name)
	if e == nil {
		t.Fatalf("DetectLanguageByName(%q) = nil", name)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Register(LangEntry{
			Name:           name,
			Extensions:     []string{".zz-detect-by-name-race"},
			Shebangs:       []string{"#!/usr/bin/env zz-detect-by-name-race"},
			HighlightQuery: "(b) @x",
		})
		_ = DetectLanguageByName(name)
	}()
	_ = e.HighlightQuery
	<-done

	if e.HighlightQuery != "(a) @x" {
		t.Errorf("entry obtained before re-Register has HighlightQuery %q, want old %q", e.HighlightQuery, "(a) @x")
	}
}

// TestDetectLanguageByShebangConcurrentRegisterRace is the
// DetectLanguageByShebang half of TestDetectLanguageConcurrentRegisterRace.
func TestDetectLanguageByShebangConcurrentRegisterRace(t *testing.T) {
	preserveRegistryState(t)

	const name = "zz_detect_shebang_race"
	const shebang = "#!/usr/bin/env zz-detect-shebang-race"
	Register(LangEntry{
		Name:           name,
		Extensions:     []string{".zz-detect-shebang-race"},
		Shebangs:       []string{shebang},
		HighlightQuery: "(a) @x",
	})
	if DetectLanguageByShebang(shebang) == nil {
		t.Fatalf("DetectLanguageByShebang(%q) = nil after Register", shebang)
	}

	e := DetectLanguageByShebang(shebang)
	if e == nil {
		t.Fatalf("DetectLanguageByShebang(%q) = nil", shebang)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Register(LangEntry{
			Name:           name,
			Extensions:     []string{".zz-detect-shebang-race"},
			Shebangs:       []string{shebang},
			HighlightQuery: "(b) @x",
		})
		_ = DetectLanguageByName(name)
	}()
	_ = e.HighlightQuery
	<-done

	if e.HighlightQuery != "(a) @x" {
		t.Errorf("entry obtained before re-Register has HighlightQuery %q, want old %q", e.HighlightQuery, "(a) @x")
	}
}

// TestDetectLanguageHeldEntryKeepsOldValuesAfterReRegister checks that
// an entry held from before a re-Register still shows the old values,
// while a new lookup shows the new ones.
func TestDetectLanguageHeldEntryKeepsOldValuesAfterReRegister(t *testing.T) {
	preserveRegistryState(t)

	const name = "zz_held_entry"
	Register(LangEntry{
		Name:           name,
		Extensions:     []string{".zz-held-entry"},
		HighlightQuery: "(a) @x",
	})
	held := DetectLanguageByName(name)
	if held == nil {
		t.Fatalf("DetectLanguageByName(%q) = nil after Register", name)
	}
	if held.HighlightQuery != "(a) @x" {
		t.Fatalf("held entry HighlightQuery = %q, want %q", held.HighlightQuery, "(a) @x")
	}

	Register(LangEntry{
		Name:           name,
		Extensions:     []string{".zz-held-entry"},
		HighlightQuery: "(b) @x",
	})

	if held.HighlightQuery != "(a) @x" {
		t.Errorf("held entry HighlightQuery after re-Register = %q, want old %q", held.HighlightQuery, "(a) @x")
	}
	fresh := DetectLanguageByName(name)
	if fresh == nil {
		t.Fatalf("DetectLanguageByName(%q) = nil after re-Register", name)
	}
	if fresh.HighlightQuery != "(b) @x" {
		t.Errorf("new lookup HighlightQuery = %q, want new %q", fresh.HighlightQuery, "(b) @x")
	}
	if fresh == held {
		t.Errorf("new lookup returned the held entry; re-Register must store a replacement entry")
	}
}

// TestDetectLanguageLookupsDoNotAllocate checks that the three lookup
// entry points return the stored entry without allocating.
func TestDetectLanguageLookupsDoNotAllocate(t *testing.T) {
	preserveRegistryState(t)

	const name = "zz_detect_alloc"
	const shebang = "#!/usr/bin/env zz-detect-alloc"
	Register(LangEntry{
		Name:           name,
		Extensions:     []string{".zz-detect-alloc"},
		Shebangs:       []string{shebang},
		HighlightQuery: "(a) @x",
	})
	// Settle the lazy highlight and extension-index work so the
	// measurements below use the fast lookup paths.
	if DetectLanguage("sample.zz-detect-alloc") == nil {
		t.Fatal("DetectLanguage(sample.zz-detect-alloc) = nil after Register")
	}
	if DetectLanguageByName(name) == nil {
		t.Fatalf("DetectLanguageByName(%q) = nil after Register", name)
	}
	if DetectLanguageByShebang(shebang) == nil {
		t.Fatalf("DetectLanguageByShebang(%q) = nil after Register", shebang)
	}

	if allocations := testing.AllocsPerRun(100, func() {
		_ = DetectLanguage("sample.zz-detect-alloc")
	}); allocations != 0 {
		t.Errorf("DetectLanguage allocated %g times per run, want 0", allocations)
	}
	if allocations := testing.AllocsPerRun(100, func() {
		_ = DetectLanguageByName(name)
	}); allocations != 0 {
		t.Errorf("DetectLanguageByName allocated %g times per run, want 0", allocations)
	}
	if allocations := testing.AllocsPerRun(100, func() {
		_ = DetectLanguageByShebang(shebang)
	}); allocations != 0 {
		t.Errorf("DetectLanguageByShebang allocated %g times per run, want 0", allocations)
	}
}

// TestHeldChildEntryNotWrittenByInheritance checks that a held child
// entry is not written when its parent is re-registered and highlight
// inheritance recomposes the child's query. The held entry keeps its
// old query, while a new lookup shows the parent's new query.
func TestHeldChildEntryNotWrittenByInheritance(t *testing.T) {
	preserveRegistryState(t)

	child := DetectLanguageByName("typescript")
	parent := DetectLanguageByName("javascript")
	if child == nil || parent == nil {
		t.Skip("typescript or javascript not registered")
	}
	before := child.HighlightQuery
	updated := *parent
	updated.HighlightQuery = parent.HighlightQuery + "\n(identifier) @zz.marker\n"
	done := make(chan struct{})
	go func() {
		defer close(done)
		Register(updated)
		_ = DetectLanguageByName("typescript")
	}()
	_ = child.HighlightQuery
	<-done

	if child.HighlightQuery != before {
		t.Errorf("held typescript entry HighlightQuery changed after javascript re-Register: got %q, want old %q", child.HighlightQuery, before)
	}
	now := DetectLanguageByName("typescript")
	if now == nil {
		t.Fatal("DetectLanguageByName(typescript) = nil after javascript re-Register")
	}
	if !strings.Contains(now.HighlightQuery, "@zz.marker") {
		t.Errorf("new typescript lookup does not show the parent's new query")
	}
}

// TestHeldEntryNotWrittenByFactoryFill checks that a held entry is
// not written when the token-source factory fill in ensureReady runs
// for it. The language is "c", which has a default token-source
// factory. Register normally fills that factory when an entry is
// stored, so this test first stores a copy of the "c" entry with a
// nil factory; that is the state the fill in ensureReady exists for.
// The fill must store a replacement entry, leaving the held entry's
// factory nil.
func TestHeldEntryNotWrittenByFactoryFill(t *testing.T) {
	preserveRegistryState(t)

	const name = "c"
	if defaultTokenSourceFactory(name) == nil {
		t.Skip("c has no default token-source factory")
	}

	registryMu.Lock()
	var held *LangEntry
	for i := range registry {
		if registry[i].Name == name {
			copied := *registry[i]
			copied.TokenSourceFactory = nil
			registry[i] = &copied
			held = &copied
			break
		}
	}
	extIndex = nil
	registryMu.Unlock()
	if held == nil {
		t.Skip("c not registered")
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		Register(LangEntry{Name: "zz_factory_fill", Extensions: []string{".zz-factory-fill"}})
		_ = DetectLanguage("x.zz-factory-fill")
	}()
	_ = held.TokenSourceFactory
	<-done

	if held.TokenSourceFactory != nil {
		t.Errorf("held c entry TokenSourceFactory was filled in place; want nil on the held entry")
	}
}

// TestRegisterDoesNotRepublishUnrelatedEntries checks that Register
// of a new language does not replace the stored entries of unrelated
// languages: a lookup after the Register returns the same pointers
// taken before it.
func TestRegisterDoesNotRepublishUnrelatedEntries(t *testing.T) {
	preserveRegistryState(t)

	names := []string{"go", "json", "python"}
	before := make(map[string]*LangEntry, len(names))
	for _, name := range names {
		entry := DetectLanguageByName(name)
		if entry == nil {
			t.Skipf("DetectLanguageByName(%q) = nil; cannot compare pointers", name)
		}
		before[name] = entry
	}

	Register(LangEntry{
		Name:       "zz_unrelated_republish",
		Extensions: []string{".zz-unrelated-republish"},
	})

	for _, name := range names {
		got := DetectLanguageByName(name)
		if got != before[name] {
			t.Errorf("DetectLanguageByName(%q) after unrelated Register = %p, want held entry %p", name, got, before[name])
		}
	}
}
