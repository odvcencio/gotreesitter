package grammars

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/highlightquery"
)

// highlightColorFloor is the fewest distinct color captures that a composed
// highlight query must define.
const highlightColorFloor = 3

// highlightColorFloorExempt names the languages that stay below the floor, with
// the reason. The list may only shrink: TestHighlightQueryColorFloor fails for
// an entry that now meets the floor, so the entry must be deleted.
//
// Most of these ship the only query that their upstream repository has, or no
// query at all, and no MIT, Apache-2.0 or BSD replacement compiles against the
// locked grammar. A query for them would have to be written here, as the ones
// under "own" in licenses/highlight_queries.json were.
var highlightColorFloorExempt = map[string]string{
	"cobol":             "upstream ships no highlight query; one-line stub",
	"jinja2":            "upstream ships no highlight query; one-line stub",
	"eex":               "upstream and nvim queries are two patterns",
	"embedded_template": "upstream and nvim queries are two color captures",
}

// highlightColorCaptures counts the distinct capture names of a compiled query
// that color text. It mirrors the rule in highlight.go (isNonHighlightCapture)
// and also leaves out @none, which only resets earlier captures.
func highlightColorCaptures(q *gotreesitter.Query) int {
	colors := map[string]bool{}
	for _, name := range q.CaptureNames() {
		switch name {
		case "spell", "nospell", "conceal", "none",
			"local.scope", "local.reference", "local.definition", "local.definition-value":
			continue
		}
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, "local.definition.") {
			continue
		}
		colors[name] = true
	}
	return len(colors)
}

func TestHighlightQueryColorFloor(t *testing.T) {
	entries := AllLanguages()
	t.Cleanup(func() { PurgeEmbeddedLanguageCache() })

	seen := map[string]bool{}
	for _, entry := range entries {
		seen[entry.Name] = true
		if strings.TrimSpace(entry.HighlightQuery) == "" {
			continue
		}
		q, err := gotreesitter.NewQuery(entry.HighlightQuery, entry.Language())
		UnloadEmbeddedLanguage(entry.Name + ".bin")
		if err != nil {
			t.Errorf("%s: highlight query does not compile: %v", entry.Name, err)
			continue
		}
		got := highlightColorCaptures(q)
		reason, exempt := highlightColorFloorExempt[entry.Name]
		switch {
		case exempt && got >= highlightColorFloor:
			t.Errorf("%s: has %d color captures (floor %d); remove it from highlightColorFloorExempt (%s)",
				entry.Name, got, highlightColorFloor, reason)
		case !exempt && got < highlightColorFloor:
			t.Errorf("%s: has %d color captures, want at least %d", entry.Name, got, highlightColorFloor)
		}
	}
	for name := range highlightColorFloorExempt {
		if !seen[name] && languageEnabled(name) && len(entries) > 150 {
			t.Errorf("highlightColorFloorExempt names %q, which is not a registered language", name)
		}
	}
}

// TestHighlightInheritanceEdgesResolve fails when a "; inherits:" directive
// names a language that exists but whose query did not end up ahead of the
// child's own text. Angular once looked inherited and was not.
func TestHighlightInheritanceEdgesResolve(t *testing.T) {
	for _, entry := range AllLanguages() {
		for _, parent := range highlightquery.InheritsFromQuery(entry.rawHighlightQuery) {
			parentEntry := DetectLanguageByName(parent)
			if parentEntry == nil || strings.TrimSpace(parentEntry.HighlightQuery) == "" {
				continue
			}
			want := highlightquery.DropQueryPatterns(parentEntry.HighlightQuery, highlightInheritDropNodes[entry.Name])
			if !strings.Contains(entry.HighlightQuery, want) {
				t.Errorf("%s inherits %s, but the composed query lacks the %s query", entry.Name, parent, parent)
			}
		}
	}
}

// TestHighlightCompositionFixes pins the three defects of the old name table:
// angular never got its html parent, cuda was blocked from its cpp parent, and
// glsl composed the C query a second time on top of the copy in the query of
// its repository.
func TestHighlightCompositionFixes(t *testing.T) {
	get := func(name string) *LangEntry {
		entry := DetectLanguageByName(name)
		if entry == nil {
			t.Skipf("%s is not registered in this build", name)
		}
		return entry
	}
	if html, angular := get("html"), get("angular"); !strings.HasPrefix(angular.HighlightQuery, html.HighlightQuery) {
		t.Error("angular must compose the html query ahead of its own")
	}
	cpp, cuda := get("cpp"), get("cuda")
	if strings.Contains(cuda.HighlightQuery, "module_name") || strings.Contains(cuda.HighlightQuery, `"import"`) {
		t.Error("cuda must drop the C++ module syntax its grammar lacks")
	}
	if want := highlightquery.DropQueryPatterns(cpp.HighlightQuery, highlightInheritDropNodes["cuda"]); !strings.HasPrefix(cuda.HighlightQuery, want) {
		t.Error("cuda must compose the rest of the cpp query ahead of its own")
	}
	c, glsl := get("c"), get("glsl")
	if !strings.HasPrefix(glsl.HighlightQuery, c.HighlightQuery) {
		t.Error("glsl must compose the c query ahead of its own")
	}
	if n := strings.Count(glsl.HighlightQuery, `"sizeof"`); n != 1 {
		t.Errorf("the glsl query has the C keyword sizeof %d times, want 1: the C patterns must be there once", n)
	}
}

// TestRegistryEntriesUseTheirQueryFile compares the query of each registered
// language with the file of its name in internal/highlightqueries. Two lists name
// those files, registry_builtin_gen.go and the grammar_subset files.
func TestRegistryEntriesUseTheirQueryFile(t *testing.T) {
	compared := 0
	for _, pattern := range []string{"*.scm", "upstream/*.scm"} {
		paths, err := filepath.Glob(filepath.Join("internal", "highlightqueries", filepath.FromSlash(pattern)))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			name := strings.TrimSuffix(filepath.Base(path), ".scm")
			entry := DetectLanguageByName(name)
			if entry == nil {
				if len(AllLanguages()) >= 150 && languageEnabled(name) {
					t.Errorf("%s names a language that is not registered", path)
				}
				continue // left out by grammar_subset or gotreesitter_no_copyleft
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if entry.rawHighlightQuery != string(want) {
				t.Errorf("the registered query of %s is not %s", name, path)
			}
			compared++
		}
	}
	if compared == 0 {
		t.Fatal("compared no query")
	}
}
