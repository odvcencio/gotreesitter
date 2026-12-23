package grammargen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/tablebuild/ref"
)

// The Go grammar is built by internal/tablebuild from goUpstreamCoreGrammar
// (the unmodified pinned upstream baseline) before GoCoreGrammar applies the
// local method, const group, empty initializer and new argument overlays. These tests check its two
// ends against tree-sitter-go's pinned files, whose records
// internal/tablebuild/testdata/go holds:
//
//	L0: the exported grammar.json equals the pinned grammar.json, rule for
//	    rule and member for member, and in the same order.
//	L6: the blob that the build encodes decodes to a Language equal to the one
//	    the pinned parser.c gives, field by field (the L6 records), and its
//	    counts and parse and lex tables equal that parser.c's (the L1, L4 and
//	    L5 records, which are written from the same Language).

const goTablebuildDir = "../internal/tablebuild/testdata/go"

// goCoreDroppedSections are the sections that the comparison leaves out. A Language
// cannot give the first four: they read data that the pinned parser.c holds beside
// the tables (the symbol map, the longest alias sequence) or the node types file.
//
// The reference holds the last two in another form with the same content. The
// reference Language comes from cmd/ts2go, which reads the ranges of a lex
// function in the order of the C text, overlapping, with the last range as the
// fallback. The build writes disjoint ranges in ascending order. Layer L5
// compares both in one canonical form (every state's accept token, end-of-input
// edge and the step on each range, in internal/tablebuild's TestL5), and its
// reference mode reads the lex functions of parser.c with internal/lexexact and
// compares the step on every code point where a range starts or ends.
var goCoreDroppedSections = map[string]bool{
	"L1 node-type":                 true,
	"L2 max-alias-sequence-length": true,
	"L4 symbol-map":                true,
	"L4 primary-states":            true, // dropped from the blob; tablebuild's L4 test covers it
	"L6 field LexStates":           true,
	"L6 field KeywordLexStates":    true,
}

func goCoreDigests(t *testing.T, keep func(section string) bool) map[string]ref.SectionDigest {
	t.Helper()
	f, _, err := ref.ReadDigestDir(goTablebuildDir)
	if err != nil {
		t.Fatal(err)
	}
	return f.Select(keep)
}

func goCoreExport(t *testing.T) []byte {
	t.Helper()
	text, err := ExportGrammarJSON(goUpstreamCoreGrammar())
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// TestGoCoreGrammarEqualsPinnedGrammarJSON is layer L0 for Go.
func TestGoCoreGrammarEqualsPinnedGrammarJSON(t *testing.T) {
	lines, err := ref.GrammarRecords(goCoreExport(t))
	if err != nil {
		t.Fatal(err)
	}
	want := goCoreDigests(t, func(s string) bool { return strings.HasPrefix(s, "L0 ") })
	if len(want) == 0 {
		t.Fatal("the digest file has no L0 sections")
	}
	if d := ref.CompareDigests(lines, want); d != nil {
		t.Fatalf("GoCoreGrammar differs from the pinned grammar.json:\n%s", d)
	}

	// The records hide nothing that a reader of the text sees: also compare
	// the parsed documents, which includes every key the records skip.
	pinned, err := os.ReadFile(filepath.Join(goTablebuildDir, "grammar.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got, wantDoc map[string]any
	if err := json.Unmarshal(goCoreExport(t), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(pinned, &wantDoc); err != nil {
		t.Fatal(err)
	}
	delete(wantDoc, "$schema")
	if !reflect.DeepEqual(got, wantDoc) {
		var gk, wk []string
		for k := range got {
			gk = append(gk, k)
		}
		for k := range wantDoc {
			wk = append(wk, k)
		}
		sort.Strings(gk)
		sort.Strings(wk)
		t.Fatalf("the exported document differs from the pinned grammar.json (keys %v against %v)", gk, wk)
	}
}

// TestGoCoreBlobEqualsPinnedTables is layer L6 for the pinned upstream Go
// baseline, through the blob.
func TestGoCoreBlobEqualsPinnedTables(t *testing.T) {
	g := goUpstreamCoreGrammar()
	if g.TableBuilder != TableBuilderTreeSitter {
		t.Fatalf("goUpstreamCoreGrammar().TableBuilder = %q, want %q", g.TableBuilder, TableBuilderTreeSitter)
	}
	_, blob, err := GenerateLanguageAndBlob(g)
	if err != nil {
		t.Fatal(err)
	}
	lang, err := decodeLanguageBlob(blob)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("go: %d states, %d symbols, %d tokens, %d production ids, %d fields; blob %d bytes",
		lang.StateCount, lang.SymbolCount, lang.TokenCount, lang.ProductionIDCount, lang.FieldCount, len(blob))
	lines, err := ref.LanguageRecords(lang, ref.NoExtra, "L4")
	if err != nil {
		t.Fatal(err)
	}
	drop := func(s string) bool { return goCoreDroppedSections[s] }
	want := goCoreDigests(t, func(s string) bool {
		return !drop(s) && !strings.HasPrefix(s, "L0 ") && !strings.HasPrefix(s, "L3 ")
	})
	if d := ref.CompareDigests(ref.Without(lines, drop), want); d != nil {
		t.Fatalf("the Go blob differs from the pinned parser.c:\n%s", d)
	}
}
