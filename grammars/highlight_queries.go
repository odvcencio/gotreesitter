package grammars

import (
	"embed"
	"strings"
	"sync"

	"github.com/odvcencio/gotreesitter/internal/highlightquery"
)

// highlightQueryFiles holds highlight queries that replace the text in the
// generated registry entries. Each file is named <language>.scm. The generated
// entries come from the single queries/highlights.scm that ts2go finds in the
// pinned grammar repository. That file is empty or a stub for some grammars and
// misses the parent layers (html_tags) that editors resolve at run time. A file
// here wins over the generated text, so a ts2go run does not undo it. Every
// file that inherits starts with the `; inherits:` line, and the
// `; Source:` and `; Change:` header follows it; every other file starts
// with the header. The header is one "; Source:" line per upstream file
// (repository, path, commit, license) and a "; Change:" line that says what
// differs from upstream, or "none". An `; inherits:` line is read only on
// the first non-blank line. Record each file in
// licenses/highlight_queries.json too. `go run ./cmd/gen_license_notices -check`
// fails when a header and that audit disagree, and THIRD_PARTY_NOTICES takes its
// attribution for these files from the audit.
//
//go:embed highlight_queries/*.scm
var highlightQueryFiles embed.FS

var (
	highlightQueryOverridesOnce sync.Once
	highlightQueryOverrideNames map[string]struct{}
)

func loadHighlightQueryOverrideNames() map[string]struct{} {
	highlightQueryOverridesOnce.Do(func() {
		entries, err := highlightQueryFiles.ReadDir("highlight_queries")
		if err != nil {
			return
		}
		names := make(map[string]struct{}, len(entries))
		for _, e := range entries {
			if name, ok := strings.CutSuffix(e.Name(), ".scm"); ok {
				names[name] = struct{}{}
			}
		}
		highlightQueryOverrideNames = names
	})
	return highlightQueryOverrideNames
}

// applyHighlightQueryFile swaps in the embedded query for a freshly generated
// entry. Entries that already carry captured raw-query state are copies of
// registered entries (see Register); their query stays as the caller set it.
func applyHighlightQueryFile(entry *LangEntry) {
	if entry.highlightRawCaptured || (entry.GrammarSource != GrammarSourceTS2GoBlob && entry.GrammarSource != GrammarSourceGrammargenBlob) {
		return
	}
	if _, ok := loadHighlightQueryOverrideNames()[entry.Name]; !ok {
		return
	}
	if data, err := highlightQueryFiles.ReadFile("highlight_queries/" + entry.Name + ".scm"); err == nil {
		entry.HighlightQuery = string(data)
	}
}

// The query-composition helpers below delegate to
// internal/highlightquery, which is shared with the grammar-package
// generator; this package supplies its own defaultHighlightInherits table.
func highlightInheritsFromQuery(query string) []string {
	return highlightquery.InheritsFromQuery(query)
}

func highlightParents(name, explicit, raw string) []string {
	return highlightquery.Parents(name, explicit, raw, defaultHighlightInherits)
}

func dropQueryPatterns(query string, nodes []string) string {
	return highlightquery.DropQueryPatterns(query, nodes)
}

func endOfQueryPattern(query string, i int) int {
	return highlightquery.EndOfQueryPattern(query, i)
}
