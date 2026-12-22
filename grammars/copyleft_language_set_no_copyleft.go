//go:build gotreesitter_no_copyleft

package grammars

// copyleftGrammarNames lists the grammars whose upstream tree-sitter
// repository (confirmed in licenses/grammars.json) carries a copyleft
// license -- GPL-3.0 for caddy, disassembly, and jq; MPL-2.0 for nim. See
// docs/licensing.md.
//
// The gotreesitter_no_copyleft build tag removes these four grammars from
// the public registry: Register (registry.go) checks
// compileTimeLanguageEnabled before adding any entry, so none of them ever
// appear in AllLanguages, DetectLanguage, or DetectLanguageByName under this
// tag, regardless of which registration path (the built-in ts2go registry,
// grammar_subset, or grammargen) tries to add them.
//
// Nothing else of the four grammars is in the binary either: not their
// compiled tables (blob_source_embedded_no_copyleft.go,
// blob_source_embedded_core_copyleft.go and the z_subset_blob_embed files), not
// their highlight queries (copyleftGrammarsIncluded below), and not the
// hand-ported external scanners of caddy, disassembly, and nim
// (grammars/runtime/{caddy,disassembly,nim}_scanner.go; jq has none). The tags
// query for Nim in tags_query_infer.go stays, because this project wrote it. A
// build that reads its tables from a folder (grammar_blobs_external) ignores the
// four tables there (runtime_catalog.go).
//
// A program that imports the standalone grammars/caddy, grammars/disassembly,
// grammars/jq, or grammars/nim package still links that grammar's table, without
// an external scanner. docs/licensing.md has the full accounting.
var copyleftGrammarNames = map[string]struct{}{
	"caddy":       {},
	"disassembly": {},
	"jq":          {},
	"nim":         {},
}

func copyleftLanguageAllowed(name string) bool {
	_, blocked := copyleftGrammarNames[name]
	return !blocked
}

// copyleftGrammarsIncluded: see copyleft_language_set.go.
const copyleftGrammarsIncluded = false
