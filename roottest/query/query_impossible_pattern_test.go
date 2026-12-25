package query_test

// Tests of WithStrictPatternValidation, which refuses a pattern that no tree can match, as
// tree-sitter's ts_query_new does. The dead patterns are from the tags queries that
// gotreesitter shipped until 2026-08-11: they compiled and never matched.

import (
	"fmt"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// historicalDeadPattern is one (language, pattern) pair that tree-sitter's C
// query compiler rejects as structurally impossible and that gotreesitter's
// pre-fix tags tables shipped anyway.
type historicalDeadPattern struct {
	lang    string
	pattern string
	child   string // the node type that never stands there
}

var historicalDeadPatterns = []historicalDeadPattern{
	// javascript: every method_definition names through property_identifier,
	// computed_property_name, or private_property_identifier -- never a bare
	// identifier.
	{"javascript", "(method_definition (identifier) @name) @definition.method", "identifier"},

	// typescript, tsx: function/enum name through identifier only,
	// class/interface name through type_identifier only -- never the other
	// spelling, for any of the four.
	{"typescript", "(function_declaration (type_identifier) @name) @definition.function", "type_identifier"},
	{"tsx", "(function_declaration (type_identifier) @name) @definition.function", "type_identifier"},
	{"typescript", "(class_declaration (identifier) @name) @definition.class", "identifier"},
	{"tsx", "(class_declaration (identifier) @name) @definition.class", "identifier"},
	{"typescript", "(interface_declaration (identifier) @name) @definition.interface", "identifier"},
	{"tsx", "(interface_declaration (identifier) @name) @definition.interface", "identifier"},
	{"typescript", "(enum_declaration (type_identifier) @name) @definition.type", "type_identifier"},
	{"tsx", "(enum_declaration (type_identifier) @name) @definition.type", "type_identifier"},

	// rust: field_identifier for a method-call reference like "obj.method()"
	// is always nested one level inside field_expression, never a bare
	// direct child of call_expression.
	{"rust", "(call_expression (field_identifier) @name) @reference.call", "field_identifier"},

	// java: own-name child is (identifier) only for all three; type_identifier
	// appears solely inside type_parameters/superclass/super_interfaces/
	// extends/implements clauses, never as the declaration's own name.
	{"java", "(class_declaration (type_identifier) @name) @definition.class", "type_identifier"},
	{"java", "(interface_declaration (type_identifier) @name) @definition.interface", "type_identifier"},
	{"java", "(enum_declaration (type_identifier) @name) @definition.type", "type_identifier"},
}

// historicalDeadPatternLanguage resolves a *gotreesitter.Language for a
// historicalDeadPattern's language name, skipping the test entry if the
// grammar cannot be loaded (defensive; every language above is built in).
func historicalDeadPatternLanguage(t *testing.T, name string) *gotreesitter.Language {
	t.Helper()
	entry := grammars.DetectLanguageByName(name)
	if entry == nil || entry.Language == nil {
		t.Fatalf("no registered grammar for %q", name)
	}
	lang := entry.Language()
	if lang == nil {
		t.Fatalf("grammar loader for %q returned nil", name)
	}
	return lang
}

// currentCleanPattern is one of the exact single patterns that replaced a
// historicalDeadPatterns row in grammars/tags_query_infer.go's override
// tables. Today's queries name the field as well.
type currentCleanPattern struct {
	lang    string
	pattern string
}

var currentCleanPatterns = []currentCleanPattern{
	{"javascript", "(method_definition (property_identifier) @name) @definition.method"},
	{"typescript", "(function_declaration (identifier) @name) @definition.function"},
	{"tsx", "(function_declaration (identifier) @name) @definition.function"},
	{"typescript", "(class_declaration (type_identifier) @name) @definition.class"},
	{"tsx", "(class_declaration (type_identifier) @name) @definition.class"},
	{"typescript", "(interface_declaration (type_identifier) @name) @definition.interface"},
	{"tsx", "(interface_declaration (type_identifier) @name) @definition.interface"},
	{"typescript", "(enum_declaration (identifier) @name) @definition.type"},
	{"tsx", "(enum_declaration (identifier) @name) @definition.type"},
	{"rust", "(call_expression (field_expression (field_identifier) @name)) @reference.call"},
	{"java", "(class_declaration (identifier) @name) @definition.class"},
	{"java", "(interface_declaration (identifier) @name) @definition.interface"},
	{"java", "(enum_declaration (identifier) @name) @definition.type"},
	{"c", "(function_definition (function_declarator (field_identifier) @name)) @definition.function"},
	{"c", "(function_definition (function_declarator (identifier) @name)) @definition.function"},
	{"cpp", "(type_definition (type_identifier) @name) @definition.type"},
	{"cpp", "(function_definition (function_declarator (identifier) @name)) @definition.function"},
	// A handful of unrelated, ordinary patterns across other core languages,
	// so this table is not exclusively "patterns that replaced a dead one".
	{"go", "(function_declaration name: (identifier) @name) @definition.function"},
	{"go", "(method_declaration name: (field_identifier) @name) @definition.method"},
	{"python", "(function_definition (identifier) @name) @definition.function"},
	{"python", "(class_definition (identifier) @name) @definition.class"},
}

// NewQuery accepts an impossible pattern, and the strict option reports it with the place of
// the node that cannot stand there.
func TestStrictQueryRefusesImpossiblePatterns(t *testing.T) {
	for _, tc := range historicalDeadPatterns {
		lang := historicalDeadPatternLanguage(t, tc.lang)
		if _, err := gotreesitter.NewQuery(tc.pattern, lang); err != nil {
			t.Errorf("%s: NewQuery(%s): %v", tc.lang, tc.pattern, err)
		}
		q, err := gotreesitter.NewQueryWithOptions(tc.pattern, lang, gotreesitter.WithStrictPatternValidation())
		child := strings.Index(tc.pattern, "("+tc.child+")")
		want := fmt.Sprintf("query: impossible pattern at line 1, column %d: (%s)", child+1, tc.child)
		if q != nil || err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: strict %s: %v, want %s...", tc.lang, tc.pattern, err, want)
		}
	}
	// So is a child in a field that never holds it.
	const field = "(function_declaration name: (block) @x)"
	golang := historicalDeadPatternLanguage(t, "go")
	if _, err := gotreesitter.NewQueryWithOptions(field, golang, gotreesitter.WithStrictPatternValidation()); err == nil {
		t.Errorf("strict %s compiles", field)
	}
}

func TestStrictQueryAcceptsPossiblePatterns(t *testing.T) {
	patterns := append([]currentCleanPattern{
		{"go", "(block (comment))"}, // an extra may stand anywhere
	}, currentCleanPatterns...)
	for _, tc := range patterns {
		lang := historicalDeadPatternLanguage(t, tc.lang)
		if _, err := gotreesitter.NewQueryWithOptions(tc.pattern, lang, gotreesitter.WithStrictPatternValidation()); err != nil {
			t.Errorf("%s: strict %s: %v", tc.lang, tc.pattern, err)
		}
	}
}

// No pattern of a tags query that gotreesitter ships is impossible.
func TestStrictQueryAcceptsShippedTags(t *testing.T) {
	checked := 0
	for _, entry := range grammars.AllLanguages() {
		source := grammars.ResolveTagsQuery(entry)
		if strings.TrimSpace(source) == "" {
			continue
		}
		checked++
		if _, err := gotreesitter.NewQueryWithOptions(source, entry.Language(), gotreesitter.WithStrictPatternValidation()); err != nil {
			t.Errorf("%s: %v", entry.Name, err)
		}
	}
	if checked < 80 {
		t.Errorf("checked %d tags queries, want at least 80", checked)
	}
}

// NewQuery keeps its signature and accepts a pattern that matches nothing.
func TestNewQueryDefaultBehaviorUnchanged(t *testing.T) {
	var _ func(string, *gotreesitter.Language) (*gotreesitter.Query, error) = gotreesitter.NewQuery

	lang := historicalDeadPatternLanguage(t, "javascript")
	tree, err := gotreesitter.NewParser(lang).Parse([]byte("class Widget {\n  render() {\n    return null\n  }\n}\n"))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	defer tree.Release()
	for pattern, want := range map[string]int{
		"(method_definition (identifier) @name) @definition.method":          0,
		"(method_definition (property_identifier) @name) @definition.method": 1,
	} {
		q, err := gotreesitter.NewQuery(pattern, lang)
		if err != nil {
			t.Fatalf("NewQuery(%s): %v", pattern, err)
		}
		if got := len(q.Execute(tree)); got != want {
			t.Errorf("%s: %d matches, want %d", pattern, got, want)
		}
	}
}

// Default NewQuery enforces the table-free ABI-15 supertype-child check (C/query.c:1703-1738).
func TestDefaultQueryRejectsImpossibleSupertypeChild(t *testing.T) {
	rejects := []struct {
		lang    string
		pattern string
	}{
		{"javascript", "(expression (identifier) @i)"},
		{"python", "(expression (identifier) @i)"},
		{"javascript", "(expression . (identifier) @i)"},
	}
	for _, tc := range rejects {
		lang := historicalDeadPatternLanguage(t, tc.lang)
		q, err := gotreesitter.NewQuery(tc.pattern, lang)
		if q != nil || err == nil || !strings.HasPrefix(err.Error(), "query: impossible pattern") {
			t.Errorf("%s: NewQuery(%s) = (%v, %v), want query: impossible pattern", tc.lang, tc.pattern, q, err)
		}
	}
	accepts := []struct {
		lang    string
		pattern string
	}{
		{"luau", "(expression (identifier) @i)"}, // ABI 14 has no supertype map
		{"javascript", "(expression (primary_expression) @p)"},
		{"python", "(expression (primary_expression) @p)"},
	}
	for _, tc := range accepts {
		lang := historicalDeadPatternLanguage(t, tc.lang)
		if _, err := gotreesitter.NewQuery(tc.pattern, lang); err != nil {
			t.Errorf("%s: NewQuery(%s): %v", tc.lang, tc.pattern, err)
		}
	}
}

// Every shipped highlight and tags query compiles under default NewQuery, including the
// grammars (gn, perl, squirrel) where Go carries an ABI-15 supertype map.
func TestDefaultQueryAcceptsAllShippedQueries(t *testing.T) {
	entries := grammars.AllLanguages()
	var highlights, tags int
	seen := map[string]bool{}
	for _, entry := range entries {
		lang := entry.Language()
		if lang == nil {
			t.Errorf("%s: nil Language", entry.Name)
			continue
		}
		seen[entry.Name] = true
		if strings.TrimSpace(entry.HighlightQuery) != "" {
			highlights++
			if _, err := gotreesitter.NewQuery(entry.HighlightQuery, lang); err != nil {
				t.Errorf("%s highlight: %v", entry.Name, err)
			}
		}
		if src := grammars.ResolveTagsQuery(entry); strings.TrimSpace(src) != "" {
			tags++
			if _, err := gotreesitter.NewQuery(src, lang); err != nil {
				t.Errorf("%s tags: %v", entry.Name, err)
			}
		}
	}
	for _, name := range []string{"gn", "perl", "squirrel"} {
		if !seen[name] {
			t.Errorf("expected grammar %q in AllLanguages()", name)
		}
	}
	if highlights < 206 {
		t.Errorf("checked %d highlight queries, want at least 206", highlights)
	}
	if tags < 80 {
		t.Errorf("checked %d tags queries, want at least 80", tags)
	}
}
