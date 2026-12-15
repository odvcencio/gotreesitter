package grammars

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func isRegisteredLanguage(name string) bool {
	return lookupByName(name) != nil
}

// tableBuilderBlobs are the grammargen-owned blobs that grammargen builds with
// internal/tablebuild (Grammar.TableBuilder). Their tables equal the
// tree-sitter generator's, so a decoded Language is not marked
// GeneratedByGrammargen: that flag selects the runtime's handling of tables
// that the legacy generator wrote.
var tableBuilderBlobs = map[string]bool{
	"cobol":        true,
	"disassembly":  true,
	"dot":          true,
	"earthfile":    true,
	"fish":         true,
	"fsharp":       true,
	"gn":           true,
	"go":           true,
	"heex":         true,
	"http":         true,
	"hurl":         true,
	"javascript":   true,
	"jq":           true,
	"jsonnet":      true,
	"liquid":       true,
	"nickel":       true,
	"properties":   true,
	"regex":        true,
	"requirements": true,
	"robot":        true,
	"rst":          true,
	"squirrel":     true,
	"swift":        true,
	"tsx":          true,
	"typescript":   true,
	"uxntal":       true,
}

func TestGrammargenBlobProvenance(t *testing.T) {
	for _, name := range []string{"cobol", "disassembly", "dot", "earthfile", "fish", "fsharp", "gn", "go", "heex", "http", "hurl", "javascript", "jq", "jsonnet", "liquid", "nickel", "properties", "regex", "requirements", "robot", "rst", "squirrel", "swift", "tsx", "typescript", "uxntal"} {
		t.Run(name, func(t *testing.T) {
			if !copyleftLanguageAllowed(name) {
				t.Skipf("%q excluded by gotreesitter_no_copyleft", name)
			}
			entry := DetectLanguageByName(name)
			if entry == nil {
				t.Fatalf("DetectLanguageByName(%q) returned nil", name)
			}
			if entry.GrammarSource != GrammarSourceGrammargenBlob {
				t.Fatalf("GrammarSource = %q, want %q", entry.GrammarSource, GrammarSourceGrammargenBlob)
			}
			if blob := BlobByName(name); len(blob) == 0 {
				t.Fatalf("BlobByName(%q) returned empty", name)
			}
			if entry.Language == nil {
				t.Fatal("registry language loader is nil")
			}
			lang := entry.Language()
			if lang == nil {
				t.Fatal("registry language loader returned nil")
			}
			if tableBuilderBlobs[name] {
				if lang.GeneratedByGrammargen {
					t.Fatal("decoded blob built by the tree-sitter table builder is marked GeneratedByGrammargen")
				}
				return
			}
			if !lang.GeneratedByGrammargen {
				t.Fatal("decoded blob is not marked GeneratedByGrammargen")
			}
		})
	}
}

func TestDetectLanguageGo(t *testing.T) {
	entry := DetectLanguage("main.go")
	if entry == nil {
		t.Fatal("expected to detect Go language for main.go, got nil")
	}
	if entry.Name != "go" {
		t.Fatalf("expected language name %q, got %q", "go", entry.Name)
	}
	// Go no longer registers a default TokenSourceFactory as of 0.14.0 — the
	// grammargen-compiled blob ships DFA tables that parse Go on their own,
	// and the hand-tuned GoTokenSource was calibrated to ts2go's symbol
	// layout. GoTokenSource remains available via the public API for
	// callers that carry a ts2go-compiled Go blob.
	if entry.TokenSourceFactory != nil {
		t.Fatal("Go now uses the DFA backend by default; no TokenSourceFactory should be registered")
	}
}

func TestDetectLanguageUnknown(t *testing.T) {
	entry := DetectLanguage("readme.xyz")
	if entry != nil {
		t.Fatalf("expected nil for unknown extension, got %q", entry.Name)
	}
}

func TestAllLanguages(t *testing.T) {
	langs := AllLanguages()
	if len(langs) == 0 {
		t.Fatal("expected at least one registered language, got 0")
	}

	found := false
	for _, l := range langs {
		if l.Name == "go" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected Go language to be registered")
	}
}

func TestAllLanguagesDoesNotLoadGrammars(t *testing.T) {
	// Purge all cached grammars so we start clean.
	PurgeEmbeddedLanguageCache()
	t.Cleanup(func() { PurgeEmbeddedLanguageCache() })

	// AllLanguages should be a metadata-only operation.
	langs := AllLanguages()
	if len(langs) == 0 {
		t.Fatal("expected at least one registered language")
	}

	loaded, _ := EmbeddedLanguageCacheStats()
	if loaded != 0 {
		t.Fatalf("AllLanguages() loaded %d grammars into cache; want 0 (metadata-only)", loaded)
	}
}

func TestDetectLanguageByShebang(t *testing.T) {
	// Linguist interpreter map resolves shebangs.
	entry := DetectLanguageByShebang("#!/usr/bin/env python3")
	if entry == nil || entry.Name != "python" {
		name := ""
		if entry != nil {
			name = entry.Name
		}
		t.Fatalf("DetectLanguageByShebang(python3) = %q, want %q", name, "python")
	}

	// Unknown interpreter returns nil.
	entry = DetectLanguageByShebang("#!/usr/bin/env nonexistent_interp_xyz")
	if entry != nil {
		t.Fatalf("expected nil for unknown interpreter, got %q", entry.Name)
	}
}

// parseSupportForLang evaluates parse support for a single language by name,
// loading only that grammar instead of all 206.
func parseSupportForLang(t *testing.T, name string) ParseSupport {
	t.Helper()
	report, ok := ParseSupportFor(name)
	if !ok {
		t.Fatalf("language %q not registered", name)
	}
	t.Cleanup(func() { UnloadEmbeddedLanguage(name + ".bin") })
	return report
}

func TestParseSupportForLoadsOnlyRequestedGrammar(t *testing.T) {
	PurgeEmbeddedLanguageCache()
	t.Cleanup(func() { PurgeEmbeddedLanguageCache() })

	report, ok := ParseSupportFor("go")
	if !ok || report.Name != "go" || report.Backend != ParseBackendDFA {
		t.Fatalf("ParseSupportFor(go) = (%+v, %t), want Go DFA report", report, ok)
	}
	loaded, _ := EmbeddedLanguageCacheStats()
	if loaded != 1 {
		t.Fatalf("ParseSupportFor(go) loaded %d grammars, want 1", loaded)
	}
	if report, ok := ParseSupportFor("not-a-language"); ok || report != (ParseSupport{}) {
		t.Fatalf("ParseSupportFor(missing) = (%+v, %t), want zero report and false", report, ok)
	}
	loaded, _ = EmbeddedLanguageCacheStats()
	if loaded != 1 {
		t.Fatalf("ParseSupportFor(missing) changed loaded grammar count to %d, want 1", loaded)
	}
}

func TestAuditParseSupportUsesDFAForGo(t *testing.T) {
	// As of 0.14.0 Go uses the DFA backend baked into the grammargen-compiled
	// blob rather than the hand-tuned GoTokenSource, which was calibrated to
	// ts2go's different symbol layout. Previously named
	// TestAuditParseSupportIncludesGoCustomTokenSource.
	report := parseSupportForLang(t, "go")
	if report.Backend != ParseBackendDFA {
		t.Fatalf("expected go backend %q, got %q", ParseBackendDFA, report.Backend)
	}
}

func TestAuditParseSupportIncludesCCustomTokenSource(t *testing.T) {
	report := parseSupportForLang(t, "c")
	if report.Backend != ParseBackendTokenSource {
		t.Fatalf("expected c backend %q, got %q", ParseBackendTokenSource, report.Backend)
	}
}

func TestAuditParseSupportIncludesCppCustomTokenSource(t *testing.T) {
	report := parseSupportForLang(t, "cpp")
	if report.Backend != ParseBackendTokenSource {
		t.Fatalf("expected cpp backend %q, got %q", ParseBackendTokenSource, report.Backend)
	}
}

// JSON parses through the blob's DFA lexer. Its hand-written token source was
// deleted after the DFA path matched the locked C parser on every corpus file
// the token source matched, and on more besides.
func TestAuditParseSupportJSONUsesDFA(t *testing.T) {
	report := parseSupportForLang(t, "json")
	if report.Backend != ParseBackendDFA {
		t.Fatalf("expected json backend %q, got %q", ParseBackendDFA, report.Backend)
	}
	entry := lookupByName("json")
	if entry == nil {
		t.Fatal("missing registry entry for json")
	}
	if entry.TokenSourceFactory != nil {
		t.Fatal("json should not register a token source factory")
	}
}

func TestAuditParseSupportIncludesJavaCustomTokenSource(t *testing.T) {
	report := parseSupportForLang(t, "java")
	if report.Backend != ParseBackendTokenSource {
		t.Fatalf("expected java backend %q, got %q", ParseBackendTokenSource, report.Backend)
	}
}

// Lua parses via the blob's DFA lexer plus LuaExternalScanner (a line-faithful
// port of upstream scanner.c), not the hand-tuned LuaTokenSource — the DFA path
// matches the C oracle where the token source diverged. The public
// LuaTokenSource remains available to downstream callers, but the registry no
// longer routes lua through it.
func TestAuditParseSupportLuaUsesDFAExternalScanner(t *testing.T) {
	report := parseSupportForLang(t, "lua")
	if report.Backend != ParseBackendDFA && report.Backend != ParseBackendDFAPartial {
		t.Fatalf("expected lua backend to use native DFA lexer, got %q", report.Backend)
	}
	if entry := lookupByName("lua"); entry == nil {
		t.Fatal("missing registry entry for lua")
	} else if entry.TokenSourceFactory != nil {
		t.Fatal("lua should no longer register a token source factory")
	}
}

func TestAuditParseSupportIncludesTomlNativeLexerBackend(t *testing.T) {
	report := parseSupportForLang(t, "toml")
	if report.Backend != ParseBackendDFA && report.Backend != ParseBackendDFAPartial {
		t.Fatalf("expected toml backend to use native lexer, got %q", report.Backend)
	}
}

func TestAuditParseSupportIncludesJavaScriptDFA(t *testing.T) {
	report := parseSupportForLang(t, "javascript")
	if report.Backend != ParseBackendDFA {
		t.Fatalf("expected javascript backend %q, got %q", ParseBackendDFA, report.Backend)
	}
}

func TestAuditParseSupportIncludesTypeScriptDFA(t *testing.T) {
	report := parseSupportForLang(t, "typescript")
	if report.Backend != ParseBackendDFA {
		t.Fatalf("expected typescript backend %q, got %q", ParseBackendDFA, report.Backend)
	}
}

func TestAuditParseSupportIncludesRustDFA(t *testing.T) {
	report := parseSupportForLang(t, "rust")
	if report.Backend != ParseBackendDFA {
		t.Fatalf("expected rust backend %q, got %q", ParseBackendDFA, report.Backend)
	}
}

func TestBuiltinLanguagesAdvertiseTS2GoBlobSource(t *testing.T) {
	rs := DetectLanguage("main.rs")
	if rs == nil {
		t.Fatal("expected Rust language for main.rs")
	}
	if rs.GrammarSource != GrammarSourceTS2GoBlob {
		t.Fatalf("Rust GrammarSource = %q, want %q", rs.GrammarSource, GrammarSourceTS2GoBlob)
	}
	py := DetectLanguage("main.py")
	if py == nil {
		t.Fatal("expected Python language for main.py")
	}
	if py.GrammarSource != GrammarSourceGrammargenBlob {
		t.Fatalf("Python GrammarSource = %q, want %q", py.GrammarSource, GrammarSourceGrammargenBlob)
	}
}

func TestRegisterExtensionMarksGrammargenSource(t *testing.T) {
	_ = AllLanguages()

	oldRegistry := append([]*LangEntry(nil), registry...)
	oldResolved := highlightInheritanceResolved
	oldAliases := make(map[string]string, len(extensionAliases))
	for k, v := range extensionAliases {
		oldAliases[k] = v
	}
	t.Cleanup(func() {
		registry = oldRegistry
		highlightInheritanceResolved = oldResolved
		extensionAliases = oldAliases
	})

	RegisterExtension(ExtensionEntry{
		Name:       "zz_registry_source_extension",
		Extensions: []string{".zzsrc"},
		Aliases:    []string{"zzsrc"},
		GenerateLanguage: func() (*gotreesitter.Language, error) {
			return nil, nil
		},
		HighlightQuery: "(identifier) @variable",
	})

	entry := DetectLanguage("sample.zzsrc")
	if entry == nil {
		t.Fatal("expected extension language to be registered")
	}
	if entry.GrammarSource != GrammarSourceGrammargen {
		t.Fatalf("extension GrammarSource = %q, want %q", entry.GrammarSource, GrammarSourceGrammargen)
	}
}

func TestCoreLanguagesHaveCompilableTagsQuery(t *testing.T) {
	core := []string{
		"go",
		"python",
		"javascript",
		"typescript",
		"tsx",
		"rust",
		"java",
		"c",
		"cpp",
	}

	entries := AllLanguages()
	entryByName := make(map[string]LangEntry, len(entries))
	for _, entry := range entries {
		entryByName[entry.Name] = entry
	}

	for _, name := range core {
		name := name
		t.Run(name, func(t *testing.T) {
			entry, ok := entryByName[name]
			if !ok {
				t.Fatalf("expected %q language to be registered", name)
			}
			if entry.Language == nil {
				t.Fatalf("expected %q language loader", name)
			}
			tagsQ := ResolveTagsQuery(entry)
			if tagsQ == "" {
				t.Fatalf("expected non-empty TagsQuery for %q", name)
			}
			if _, err := gotreesitter.NewTagger(entry.Language(), tagsQ); err != nil {
				t.Fatalf("compile tags query for %q: %v", name, err)
			}
		})
	}
}

func TestInferredTagsQueryCoverage(t *testing.T) {
	entries := AllLanguages()
	if len(entries) == 0 {
		t.Fatal("expected registered languages")
	}

	withTags := 0
	for _, entry := range entries {
		if ResolveTagsQuery(entry) != "" {
			withTags++
		}
	}

	// Core set (9) is explicit. Inference should expand this materially.
	// Floor raised 2026-08-11 (workstream D coverage growth pass) from 30 to
	// 84, the measured tags-query-non-empty count (T1 83 + T2 1) recorded in
	// testdata/outline_census/baseline.json. Any language that drops out of
	// this count without a stated reason and a baseline update fails here
	// first.
	if withTags < 84 {
		t.Fatalf("expected inferred tags query coverage to be >=84 languages, got %d", withTags)
	}
}

func TestInferredLessTagsQueryUsesFunctionName(t *testing.T) {
	entry := DetectLanguageByName("less")
	if entry == nil {
		t.Fatal("expected Less language entry")
	}
	tagger, err := gotreesitter.NewTagger(entry.Language(), ResolveTagsQuery(*entry))
	if err != nil {
		t.Fatal(err)
	}
	tags := tagger.Tag([]byte(".example { color: darken(#fff, 10%); }"))
	if len(tags) != 1 || tags[0].Kind != "reference.call" || tags[0].Name != "darken" {
		t.Fatalf("expected a call reference to darken, got %+v", tags)
	}
}

func TestInferredGoTagsQuerySkipsReturnTypes(t *testing.T) {
	entry := DetectLanguageByName("go")
	if entry == nil {
		t.Fatal("expected go language entry")
	}
	query := ResolveTagsQuery(*entry)
	if query == "" {
		t.Fatal("expected inferred Go tags query")
	}
	if strings.Contains(query, "(function_declaration (type_identifier)") {
		t.Fatalf("Go inferred tags query should not capture return type identifiers as functions:\n%s", query)
	}

	tagger, err := gotreesitter.NewTagger(entry.Language(), query)
	if err != nil {
		t.Fatalf("NewTagger: %v", err)
	}
	src := []byte(`package p

func levelFromKind(kind string) int {
	return 2
}

func InitDB() error {
	return nil
}
`)
	tags := tagger.Tag(src)
	var functions []string
	for _, tag := range tags {
		if tag.Kind == "definition.function" {
			functions = append(functions, tag.Name)
		}
	}
	if got, want := strings.Join(functions, ","), "levelFromKind,InitDB"; got != want {
		t.Fatalf("definition.function names = %q, want %q; tags=%+v", got, want, tags)
	}
}

func TestDetectLanguageByName(t *testing.T) {
	tests := []struct {
		input    string
		wantName string // empty = expect nil
	}{
		// Direct grammar name always works (even with empty linguist map).
		{"go", "go"},
		{"python", "python"},
		{"javascript", "javascript"},
		// Unknown.
		{"nonexistent_language_xyz", ""},
		{"", ""},
	}
	for _, tt := range tests {
		got := DetectLanguageByName(tt.input)
		if tt.wantName == "" {
			if got != nil {
				t.Errorf("DetectLanguageByName(%q) = %q, want nil", tt.input, got.Name)
			}
		} else {
			if got == nil {
				t.Errorf("DetectLanguageByName(%q) = nil, want %q", tt.input, tt.wantName)
			} else if got.Name != tt.wantName {
				t.Errorf("DetectLanguageByName(%q) = %q, want %q", tt.input, got.Name, tt.wantName)
			}
		}
	}
}

func TestDisplayName(t *testing.T) {
	// Linguist-mapped name.
	entry := &LangEntry{Name: "c_sharp"}
	got := DisplayName(entry)
	if got != "C#" {
		t.Errorf("DisplayName(c_sharp) = %q, want %q", got, "C#")
	}
	// Fallback to title-case for unmapped names.
	entry2 := &LangEntry{Name: "some_unknown_lang"}
	got2 := DisplayName(entry2)
	if got2 != "Some Unknown Lang" {
		t.Errorf("DisplayName(some_unknown_lang) fallback = %q, want %q", got2, "Some Unknown Lang")
	}
	if DisplayName(nil) != "" {
		t.Error("DisplayName(nil) should return empty string")
	}
}

func TestDetectLanguageByNameAliases(t *testing.T) {
	tests := []struct {
		input    string
		wantName string
	}{
		// Linguist canonical names (mixed case).
		{"Go", "go"},
		{"Python", "python"},
		{"JavaScript", "javascript"},
		{"TypeScript", "typescript"},
		{"C++", "cpp"},
		{"C#", "c_sharp"},
		{"Objective-C", "objc"},
		{"F#", "fsharp"},
		{"Shell", "bash"},
		{"Makefile", "make"},
		{"TSX", "tsx"},
		{"Rust", "rust"},
		{"Ruby", "ruby"},
		{"Java", "java"},
		{"HTML", "html"},
		{"CSS", "css"},
		{"YAML", "yaml"},
		{"TOML", "toml"},
		{"SQL", "sql"},
		{"Kotlin", "kotlin"},
		{"Swift", "swift"},
		{"Scala", "scala"},
		{"Elixir", "elixir"},
		// Linguist aliases.
		{"golang", "go"},
		{"js", "javascript"},
		{"ts", "typescript"},
		{"py", "python"},
		{"rb", "ruby"},
		{"rs", "rust"},
		// Case insensitivity.
		{"PYTHON", "python"},
		{"c++", "cpp"},
		{"f#", "fsharp"},
		{"shell", "bash"},
		{"javascript", "javascript"},
		{"makefile", "make"},
		// Edge: gotreesitter name directly.
		{"cpp", "cpp"},
		{"c_sharp", "c_sharp"},
		{"objc", "objc"},
		{"fsharp", "fsharp"},
		{"bash", "bash"},
	}
	for _, tt := range tests {
		if !isRegisteredLanguage(tt.wantName) {
			continue
		}
		got := DetectLanguageByName(tt.input)
		if got == nil {
			t.Errorf("DetectLanguageByName(%q) = nil, want %q", tt.input, tt.wantName)
		} else if got.Name != tt.wantName {
			t.Errorf("DetectLanguageByName(%q) = %q, want %q", tt.input, got.Name, tt.wantName)
		}
	}
}

func TestDetectLanguageFilename(t *testing.T) {
	tests := []struct {
		filename string
		wantName string // empty = expect nil
	}{
		// Exact filename matches via linguist.
		{"Makefile", "make"},
		{"Dockerfile", "dockerfile"},
		{"Gemfile", "ruby"},
		{"Rakefile", "ruby"},
		{"Vagrantfile", "ruby"},
		{"Jakefile", "javascript"},
		{".bashrc", "bash"},
		{".bash_profile", "bash"},
		{".zshrc", "bash"},
		{".profile", "bash"},
		// With directory prefix.
		{"/home/user/.bashrc", "bash"},
		{"some/path/Makefile", "make"},
		// Exact filenames take priority over extension suffix matches.
		// .tmux.conf and nginx.conf are linguist filenames; without
		// correct priority they'd match the generic ".conf" extension.
		{".tmux.conf", "bash"},
		{"nginx.conf", "nginx"},
		// Extended extensions via linguist.
		{"build.mk", "make"},
		{"build.mak", "make"},
		{"task.rake", "ruby"},
		{"app.gemspec", "ruby"},
		{"script.es6", "javascript"},
		// Standard extensions still work (registry path).
		{"main.go", "go"},
		{"app.py", "python"},
		{"index.js", "javascript"},
		// Unknown.
		{"random_file_no_ext", ""},
		{"something.xyz_unknown", ""},
	}
	for _, tt := range tests {
		if tt.wantName != "" && !isRegisteredLanguage(tt.wantName) {
			continue
		}
		got := DetectLanguage(tt.filename)
		if tt.wantName == "" {
			if got != nil {
				t.Errorf("DetectLanguage(%q) = %q, want nil", tt.filename, got.Name)
			}
		} else {
			if got == nil {
				t.Errorf("DetectLanguage(%q) = nil, want %q", tt.filename, tt.wantName)
			} else if got.Name != tt.wantName {
				t.Errorf("DetectLanguage(%q) = %q, want %q", tt.filename, got.Name, tt.wantName)
			}
		}
	}
}

func TestDetectLanguageByShebangComprehensive(t *testing.T) {
	tests := []struct {
		line     string
		wantName string // empty = expect nil
	}{
		// env form.
		{"#!/usr/bin/env python3", "python"},
		{"#!/usr/bin/env python", "python"},
		{"#!/usr/bin/env node", "javascript"},
		{"#!/usr/bin/env ruby", "ruby"},
		{"#!/usr/bin/env bash", "bash"},
		{"#!/usr/bin/env perl", "perl"},
		{"#!/usr/bin/env lua", "lua"},
		// Direct path form.
		{"#!/usr/bin/python3", "python"},
		{"#!/bin/bash", "bash"},
		{"#!/bin/sh", "bash"},
		{"#!/usr/bin/ruby", "ruby"},
		// env with flags (e.g., env -S).
		{"#!/usr/bin/env -S python3", "python"},
		// env with VAR=value assignments.
		{"#!/usr/bin/env PYTHONPATH=/foo python3", "python"},
		{"#!/usr/bin/env -S VAR=val python3", "python"},
		// Not a shebang.
		{"not a shebang", ""},
		{"", ""},
		// Unknown interpreter.
		{"#!/usr/bin/env nonexistent_xyz", ""},
	}
	for _, tt := range tests {
		got := DetectLanguageByShebang(tt.line)
		if tt.wantName == "" {
			if got != nil {
				t.Errorf("DetectLanguageByShebang(%q) = %q, want nil", tt.line, got.Name)
			}
		} else {
			if got == nil {
				t.Errorf("DetectLanguageByShebang(%q) = nil, want %q", tt.line, tt.wantName)
			} else if got.Name != tt.wantName {
				t.Errorf("DetectLanguageByShebang(%q) = %q, want %q", tt.line, got.Name, tt.wantName)
			}
		}
	}
}

func TestDetectLanguageMultiDotLinguistExtensions(t *testing.T) {
	tests := []struct {
		filename string
		wantName string
	}{
		// Multi-dot linguist extensions not shadowed by a registry
		// extension: neither ".app.src" nor ".src" is registered, and
		// neither ".erb.deface" nor ".deface" is registered, so these
		// only resolve via the longest-first linguist suffix check.
		{"myapp.app.src", "erlang"},
		{"view.erb.deface", "embedded_template"},
		// Case-insensitive via strings.ToLower on the suffix.
		{"MyApp.APP.SRC", "erlang"},
		// ".blade.php" is also a registry extension for blade and the
		// longest linguist entry; either path must resolve to blade,
		// not php.
		{"view.blade.php", "blade"},
	}
	for _, tt := range tests {
		if !isRegisteredLanguage(tt.wantName) {
			continue
		}
		got := DetectLanguage(tt.filename)
		if got == nil {
			t.Errorf("DetectLanguage(%q) = nil, want %q", tt.filename, tt.wantName)
		} else if got.Name != tt.wantName {
			t.Errorf("DetectLanguage(%q) = %q, want %q", tt.filename, got.Name, tt.wantName)
		}
	}
}

func TestShebangPrefixMatchesBoundary(t *testing.T) {
	tests := []struct {
		firstLine string
		shebang   string
		want      bool
	}{
		{"#!/usr/bin/env python", "#!/usr/bin/env python", true},
		{"#!/usr/bin/env python3", "#!/usr/bin/env python3", true},
		// The shorter entry must not prefix-match the longer interpreter.
		{"#!/usr/bin/env python3", "#!/usr/bin/env python", false},
		{"#!/usr/bin/python3", "#!/usr/bin/python", false},
		// Whitespace after the shebang is a boundary.
		{"#!/usr/bin/env python -u", "#!/usr/bin/env python", true},
		{"#!/usr/bin/env python\t-u", "#!/usr/bin/env python", true},
		{"#!/usr/bin/env python\r", "#!/usr/bin/env python", true},
		{"#!/usr/bin/env python\n", "#!/usr/bin/env python", true},
		// A shebang ending in space, tab or slash is its own boundary.
		{"#!/usr/bin/env python -u", "#!/usr/bin/env python ", true},
		{"#!/usr/bin/env python\t-u", "#!/usr/bin/env python\t", true},
		{"#!/usr/bin/python3", "#!/usr/bin/", true},
		// No prefix, no match at all.
		{"#!/usr/bin/env py", "#!/usr/bin/env python", false},
		{"not a shebang", "#!/usr/bin/env python", false},
		{"#!/usr/bin/env python", "", false},
	}
	for _, tt := range tests {
		if got := shebangPrefixMatches(tt.firstLine, tt.shebang); got != tt.want {
			t.Errorf("shebangPrefixMatches(%q, %q) = %t, want %t", tt.firstLine, tt.shebang, got, tt.want)
		}
	}
}

func TestDetectLanguageByShebangBoundary(t *testing.T) {
	preserveRegistryState(t)

	// Register the shorter "#!/usr/bin/env python" shebang first: a
	// python3 line must skip it (boundary check) and reach the more
	// specific python3 entry instead of being captured by prefix.
	Register(LangEntry{
		Name:     "zz_shebang_python",
		Shebangs: []string{"#!/usr/bin/env python"},
	})
	Register(LangEntry{
		Name:     "zz_shebang_python3",
		Shebangs: []string{"#!/usr/bin/env python3"},
	})

	tests := []struct {
		line     string
		wantName string
	}{
		{"#!/usr/bin/env python", "zz_shebang_python"},
		{"#!/usr/bin/env python3", "zz_shebang_python3"},
		{"#!/usr/bin/env python -u", "zz_shebang_python"},
		{"#!/usr/bin/env python3 -u", "zz_shebang_python3"},
	}
	for _, tt := range tests {
		got := DetectLanguageByShebang(tt.line)
		if got == nil {
			t.Errorf("DetectLanguageByShebang(%q) = nil, want %q", tt.line, tt.wantName)
		} else if got.Name != tt.wantName {
			t.Errorf("DetectLanguageByShebang(%q) = %q, want %q", tt.line, got.Name, tt.wantName)
		}
	}
}

func TestDisplayNamePopulated(t *testing.T) {
	tests := []struct {
		grammar string
		want    string
	}{
		{"cpp", "C++"},
		{"c_sharp", "C#"},
		{"objc", "Objective-C"},
		{"fsharp", "F#"},
		{"javascript", "JavaScript"},
		{"typescript", "TypeScript"},
		{"bash", "Shell"},
		{"make", "Makefile"},
		{"go", "Go"},
		{"python", "Python"},
		{"rust", "Rust"},
		{"ruby", "Ruby"},
		{"java", "Java"},
		{"html", "HTML"},
		{"css", "CSS"},
		{"yaml", "YAML"},
		{"sql", "SQL"},
	}
	for _, tt := range tests {
		entry := lookupByName(tt.grammar)
		if entry == nil {
			continue
		}
		got := DisplayName(entry)
		if got != tt.want {
			t.Errorf("DisplayName(%q) = %q, want %q", tt.grammar, got, tt.want)
		}
	}
}

func TestDetectLanguageByNameRoundTrip(t *testing.T) {
	// Every registered grammar must be resolvable by its own name.
	for _, entry := range AllLanguages() {
		got := DetectLanguageByName(entry.Name)
		if got == nil {
			t.Errorf("DetectLanguageByName(%q) = nil, want grammar entry", entry.Name)
		} else if got.Name != entry.Name {
			t.Errorf("DetectLanguageByName(%q) = %q, want %q (alias shadows direct name)", entry.Name, got.Name, entry.Name)
		}
	}
}

func TestHighlightInheritanceComposesDefaultChains(t *testing.T) {
	get := func(name string) string {
		entry := DetectLanguageByName(name)
		if entry == nil {
			t.Fatalf("expected %s to be registered", name)
		}
		return entry.HighlightQuery
	}
	for child, parent := range defaultHighlightInherits {
		childQuery, parentQuery := get(child), get(parent)
		if !strings.HasPrefix(childQuery, parentQuery) || len(childQuery) <= len(parentQuery) {
			t.Errorf("%s highlight query should compose %s base ahead of its additions (%s=%dB %s=%dB)",
				child, parent, parent, len(parentQuery), child, len(childQuery))
		}
	}
	jsQ := get("javascript")

	goEntry := DetectLanguageByName("go")
	if goEntry == nil {
		t.Fatal("expected go to be registered")
	}
	if strings.HasPrefix(goEntry.HighlightQuery, jsQ) {
		t.Error("go has no highlight parent and must not gain one")
	}
}

func TestHighlightInheritanceIdempotentAcrossReregistration(t *testing.T) {
	before := DetectLanguageByName("typescript").HighlightQuery

	oldRegistry := append([]*LangEntry(nil), registry...)
	oldResolved := highlightInheritanceResolved
	t.Cleanup(func() {
		registry = oldRegistry
		highlightInheritanceResolved = oldResolved
		extIndex = nil
	})

	// Any registration resets highlightInheritanceResolved; the next lookup
	// re-runs resolution over already-composed entries.
	Register(LangEntry{Name: "zz_idempotency_probe", HighlightQuery: "(identifier) @variable"})

	after := DetectLanguageByName("typescript").HighlightQuery
	if after != before {
		t.Fatalf("re-resolution must be idempotent: typescript query changed %dB -> %dB", len(before), len(after))
	}
}

func TestHighlightInheritanceSameNameReplacementRecapturesRawQuery(t *testing.T) {
	oldRegistry := append([]*LangEntry(nil), registry...)
	oldResolved := highlightInheritanceResolved
	t.Cleanup(func() {
		registry = oldRegistry
		highlightInheritanceResolved = oldResolved
		extIndex = nil
	})

	entry := DetectLanguageByName("typescript")
	if entry == nil {
		t.Fatal("expected typescript to be registered")
	}
	replacement := *entry
	replacementQuery := "(type_identifier) @type.definition"
	replacement.HighlightQuery = replacementQuery
	Register(replacement)

	got := DetectLanguageByName("typescript")
	parent := DetectLanguageByName("javascript")
	if got == nil || parent == nil {
		t.Fatal("expected typescript and javascript to remain registered")
	}
	if !strings.HasPrefix(got.HighlightQuery, parent.HighlightQuery) {
		t.Fatal("replacement should retain javascript inheritance")
	}
	if strings.Count(got.HighlightQuery, replacementQuery) != 1 {
		t.Fatalf("replacement query count = %d, want 1", strings.Count(got.HighlightQuery, replacementQuery))
	}

	// DetectLanguageByName returns the shared stored entry, so the
	// update is made on a value copy of it. Register recaptures a
	// public query update made on the copy rather than mistaking it
	// for an unchanged composed query.
	inPlaceQuery := "(predefined_type) @type.builtin"
	updated := *got
	updated.HighlightQuery = inPlaceQuery
	Register(updated)
	got = DetectLanguageByName("typescript")
	if strings.Count(got.HighlightQuery, inPlaceQuery) != 1 {
		t.Fatalf("in-place replacement query count = %d, want 1", strings.Count(got.HighlightQuery, inPlaceQuery))
	}
}

func TestHighlightInheritanceCycleTerminates(t *testing.T) {
	oldRegistry := append([]*LangEntry(nil), registry...)
	oldResolved := highlightInheritanceResolved
	t.Cleanup(func() {
		registry = oldRegistry
		highlightInheritanceResolved = oldResolved
		extIndex = nil
	})

	Register(LangEntry{Name: "zz_cycle_a", HighlightQuery: "(a) @x", InheritHighlights: "zz_cycle_b"})
	Register(LangEntry{Name: "zz_cycle_b", HighlightQuery: "(b) @y", InheritHighlights: "zz_cycle_a"})
	Register(LangEntry{Name: "zz_self_cycle", HighlightQuery: "(self) @z", InheritHighlights: "zz_self_cycle"})

	a := DetectLanguageByName("zz_cycle_a")
	b := DetectLanguageByName("zz_cycle_b")
	self := DetectLanguageByName("zz_self_cycle")
	if a == nil || b == nil || self == nil {
		t.Fatal("cycle entries should still be registered")
	}
	if !strings.Contains(a.HighlightQuery, "(a) @x") || !strings.Contains(b.HighlightQuery, "(b) @y") {
		t.Error("cycle members must keep their own query")
	}
	if strings.Count(a.HighlightQuery, "(a) @x") != 1 || strings.Count(b.HighlightQuery, "(b) @y") != 1 {
		t.Error("cycle resolution must not duplicate queries")
	}
	if strings.Count(self.HighlightQuery, "(self) @z") != 1 {
		t.Errorf("self-cycle query count = %d, want 1", strings.Count(self.HighlightQuery, "(self) @z"))
	}
}

// TestDetectLanguageWithoutExtIndex checks the fallback used when a concurrent
// Register resets extIndex between ensureReady and DetectLanguage's read lock.
func TestDetectLanguageWithoutExtIndex(t *testing.T) {
	if DetectLanguage("x.go") == nil {
		t.Fatal("DetectLanguage(x.go) = nil with index")
	}

	registryMu.Lock()
	defer registryMu.Unlock()
	if extIndex == nil {
		t.Fatal("extIndex is nil after DetectLanguage; cannot compare")
	}
	saved := extIndex
	defer func() { extIndex = saved }()

	names := []string{"x.go", "main.go", "a.blade.php", "x.py", "noext"}
	for i := range registry {
		for _, ext := range registry[i].Extensions {
			names = append(names, "x"+ext)
		}
	}
	want := make([]*LangEntry, len(names))
	for i, n := range names {
		want[i] = detectLanguageLocked(n)
	}
	extIndex = nil
	for i, n := range names {
		if got := detectLanguageLocked(n); got != want[i] {
			t.Fatalf("detectLanguageLocked(%q) without index = %v, with index = %v", n, entryName(got), entryName(want[i]))
		}
	}
	if got := detectLanguageLocked("x.go"); got == nil || got.Name != "go" {
		t.Fatalf("x.go without index = %v, want go", entryName(got))
	}
}

func entryName(e *LangEntry) string {
	if e == nil {
		return "<nil>"
	}
	return e.Name
}
