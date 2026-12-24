//go:build !grammar_subset

package grammars

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// TestSymbolNamesAreNodeTypes checks that a grammar has one spelling for a
// name: SymbolNames, SymbolMetadata, SymbolByName and Node.Type agree. The
// grammar file spells a question mark as \?, and that spelling used to reach
// SymbolNames, so SymbolByName("?") found no symbol in any grammar.
func TestSymbolNamesAreNodeTypes(t *testing.T) {
	marks := 0
	for _, entry := range AllLanguages() {
		lang := entry.Language()
		for i, name := range lang.SymbolNames {
			if !strings.Contains(name, "?") {
				continue
			}
			marks++
			// The only token text with a backslash before a question mark.
			if strings.Contains(name, `\?`) && entry.Name != "textproto" {
				t.Errorf("%s: symbol %d has the stored spelling %q", entry.Name, i, name)
			}
			if got := lang.SymbolMetadata[i].Name; got != name {
				t.Errorf("%s: symbol %d is %q in SymbolNames and %q in SymbolMetadata", entry.Name, i, name, got)
			}
			if sym, ok := lang.SymbolByName(name); !ok || lang.SymbolNames[sym] != name {
				t.Errorf("%s: SymbolByName(%q) = %d, %v", entry.Name, name, sym, ok)
			}
		}
	}
	if marks < 190 {
		t.Fatalf("checked %d names with a question mark, want at least 190", marks)
	}
}

// TestSymbolByNameFindsParsedTokens looks up the type of parsed tokens and
// wants the symbol that the nodes have.
func TestSymbolByNameFindsParsedTokens(t *testing.T) {
	for _, tc := range []struct{ lang, source, name string }{
		{"typescript", "const a = b?.c;\n", "?."},
		{"tsx", "const a = b?.c;\n", "?."},
		{"javascript", "const a = b ? c : d ?? e;\n", "?"},
		{"javascript", "const a = b ? c : d ?? e;\n", "??"},
		{"dart", "int? a;\n", "?"},
		{"kotlin", "val a = b?.c\n", "?."},
		{"ruby", "a ? b : c\n", "?"},
		{"yaml", "? a\n: b\n", "?"},
	} {
		t.Run(tc.lang+"/"+tc.name, func(t *testing.T) {
			lang := DetectLanguageByName(tc.lang).Language()
			tree, err := gotreesitter.NewParser(lang).Parse([]byte(tc.source))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			found := 0
			gotreesitter.Walk(tree.RootNode(), func(node *gotreesitter.Node, depth int) gotreesitter.WalkAction {
				if node.Type(lang) != tc.name {
					return gotreesitter.WalkContinue
				}
				found++
				if got := lang.SymbolNames[node.Symbol()]; got != tc.name {
					t.Errorf("SymbolNames[%d] = %q, but the type of the node is %q", node.Symbol(), got, tc.name)
				}
				if sym, ok := lang.SymbolByName(tc.name); !ok || sym != node.Symbol() {
					t.Errorf("SymbolByName(%q) = %d, %v; the node has symbol %d", tc.name, sym, ok, node.Symbol())
				}
				return gotreesitter.WalkContinue
			})
			if found == 0 {
				t.Fatalf("no node of type %q in %s", tc.name, tree.RootNode().SExpr(lang))
			}
		})
	}
}

// TestNodeSymbolIsTheSymbolOfItsType checks in every grammar that the nodes of one type have
// one symbol, the one that a lookup of the type finds. Several rules of a grammar can share
// a type: the names of start and end tags in HTML are both a tag_name.
func TestNodeSymbolIsTheSymbolOfItsType(t *testing.T) {
	shared := 0
	for _, entry := range AllLanguages() {
		lang := entry.Language()
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(ParseSmokeSample(entry.Name)))
		if err != nil {
			t.Fatalf("%s: %v", entry.Name, err)
		}
		gotreesitter.Walk(tree.RootNode(), func(node *gotreesitter.Node, depth int) gotreesitter.WalkAction {
			name := node.Type(lang)
			want, ok := lang.SymbolForName(name, node.IsNamed())
			if got := node.Symbol(); !ok || got != want {
				t.Errorf("%s: the symbol of a node %q is %d, SymbolForName gives %d, %v", entry.Name, name, got, want, ok)
			}
			if node.IsNamed() {
				if sym, ok := lang.SymbolByName(name); !ok || sym != want {
					t.Errorf("%s: SymbolByName(%q) = %d, %v, the node has symbol %d", entry.Name, name, sym, ok, want)
				}
			}
			if sym := node.GrammarSymbol(); sym != want && int(sym) < len(lang.SymbolNames) && lang.SymbolNames[sym] == name {
				shared++
			}
			return gotreesitter.WalkContinue
		})
		tree.Release()
	}
	if shared < 100 {
		t.Fatalf("%d nodes of a type that several symbols share, want at least 100", shared)
	}
}

// TestLoaderAddsNoSymbols compares the names of a loaded grammar with those of
// its file. The loader used to append "?.", "?" and "null" to these grammars
// when it did not find them. No node could have such a symbol.
func TestLoaderAddsNoSymbols(t *testing.T) {
	for _, name := range []string{"dart", "javascript", "tsx", "typescript"} {
		file, err := gotreesitter.LoadLanguage(BlobByName(name))
		if err != nil {
			t.Fatal(err)
		}
		lang := DetectLanguageByName(name).Language()
		if !slices.Equal(lang.SymbolNames, file.SymbolNames) || len(lang.SymbolMetadata) != len(lang.SymbolNames) {
			t.Errorf("%s: %d names and %d metadata entries, the file has %d names", name, len(lang.SymbolNames), len(lang.SymbolMetadata), len(file.SymbolNames))
		}
	}
}

// TestSymbolNamesSurviveEncoding writes a loaded grammar with
// EncodeLanguageBlob and reads it back: the names are the same, and writing
// leaves the names of the grammar in memory alone. The grammars have no
// external scanner, because EncodeLanguageBlob refuses a grammar with one.
func TestSymbolNamesSurviveEncoding(t *testing.T) {
	for _, name := range []string{"c", "java", "textproto"} {
		t.Run(name, func(t *testing.T) {
			lang := DetectLanguageByName(name).Language()
			names, metadata := slices.Clone(lang.SymbolNames), slices.Clone(lang.SymbolMetadata)
			if !slices.ContainsFunc(names, func(s string) bool { return strings.Contains(s, "?") }) {
				t.Fatal("no name with a question mark")
			}
			blob, err := gotreesitter.EncodeLanguageBlob(lang)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(lang.SymbolNames, names) || !reflect.DeepEqual(lang.SymbolMetadata, metadata) {
				t.Error("EncodeLanguageBlob changed the names of the grammar that it wrote")
			}
			decoded, err := gotreesitter.LoadLanguage(blob)
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range names {
				if got := decoded.SymbolNames[i]; got != want {
					t.Errorf("symbol %d: name %q after encoding, want %q", i, got, want)
				}
				if got := decoded.SymbolMetadata[i]; !reflect.DeepEqual(got, metadata[i]) {
					t.Errorf("symbol %d: metadata %+v after encoding, want %+v", i, got, metadata[i])
				}
			}
		})
	}
}
