package grammars

import (
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

func TestBlobByName_Go(t *testing.T) {
	blob := BlobByName("go")
	if len(blob) == 0 {
		t.Fatal("expected non-empty blob for go")
	}
}

func TestBlobByName_Unknown(t *testing.T) {
	blob := BlobByName("nonexistent")
	if blob != nil {
		t.Fatal("expected nil for unknown language")
	}
}

func TestBlobByName_Alias(t *testing.T) {
	blob := BlobByName("golang")
	if len(blob) == 0 {
		t.Fatal("expected non-empty blob for golang alias")
	}
}

func TestBlobByName_CaseInsensitive(t *testing.T) {
	blob := BlobByName("Go")
	if len(blob) == 0 {
		t.Fatal("expected non-empty blob for Go (capitalized)")
	}
}

func TestBlobByName_ConsistentBytes(t *testing.T) {
	a := BlobByName("go")
	b := BlobByName("go")
	if len(a) != len(b) {
		t.Fatalf("expected same length, got %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("byte mismatch at offset %d", i)
			break
		}
	}
}

func TestLoadLanguageAttachesExternalScannerSupport(t *testing.T) {
	blob := BlobByName("python")
	if len(blob) == 0 {
		t.Fatal("expected python blob")
	}
	lang, err := LoadLanguage("python", blob)
	if err != nil {
		t.Fatalf("LoadLanguage(python) error = %v", err)
	}
	if lang.ExternalScanner == nil {
		t.Fatal("LoadLanguage(python) did not attach external scanner")
	}
	if len(lang.ExternalLexStates) == 0 {
		t.Fatal("LoadLanguage(python) did not attach external lex states")
	}
}

func TestLoadLanguageAcceptsAliases(t *testing.T) {
	blob := BlobByName("golang")
	if len(blob) == 0 {
		t.Fatal("expected go blob")
	}
	lang, err := LoadLanguage("golang", blob)
	if err != nil {
		t.Fatalf("LoadLanguage(golang) error = %v", err)
	}
	if lang.Name != "go" {
		t.Fatalf("LoadLanguage(golang).Name = %q, want %q", lang.Name, "go")
	}
}

func TestLuaBlobCarriesNonTerminalAliasMap(t *testing.T) {
	blob := BlobByName("lua")
	if len(blob) == 0 {
		t.Fatal("expected lua blob")
	}
	lang, err := gotreesitter.LoadLanguage(blob)
	if err != nil {
		t.Fatalf("LoadLanguage(lua) error = %v", err)
	}

	for _, name := range []string{"_doublequote_string_content", "_singlequote_string_content"} {
		sym := -1
		for i, got := range lang.SymbolNames {
			if got == name {
				sym = i
				break
			}
		}
		if sym < 0 {
			t.Fatalf("lua symbol %q not found", name)
		}
		if aliases := langtables.Fields(lang).NonTerminalAliasMap; sym >= len(aliases) || len(aliases[sym]) == 0 {
			t.Fatalf("lua alias map row for %q is missing or empty", name)
		}
	}
}

func TestTealBlobPreservesAliasedStringContentWrappers(t *testing.T) {
	lang, err := gotreesitter.LoadLanguage(BlobByName("teal"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"_short_string_content_repeat1", "_long_string_content_repeat1"} {
		sym := -1
		for i, got := range lang.SymbolNames {
			if got == name {
				sym = i
				break
			}
		}
		aliasMap := langtables.Fields(lang).NonTerminalAliasMap
		if sym < 0 || sym >= len(aliasMap) {
			t.Fatalf("missing alias map for %q", name)
		}
		aliases := aliasMap[sym]
		if len(aliases) != 2 || int(aliases[0]) != sym || lang.SymbolNames[aliases[1]] != "string_content" {
			t.Fatalf("alias map for %q = %v, want self and string_content", name, aliases)
		}
	}
}

func TestOrgBlobPreservesAliasedExpressionWrappers(t *testing.T) {
	lang, err := gotreesitter.LoadLanguage(BlobByName("org"))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{
		"_expr_line":      {"_expr_line", "value", "contents"},
		"_multiline_text": {"_multiline_text", "description"},
		"_immediate_expr": {"_immediate_expr", "expr"},
		"_noc_expr":       {"_noc_expr", "tag", "expr"},
	} {
		sym := -1
		for i, got := range lang.SymbolNames {
			if got == name {
				sym = i
				break
			}
		}
		aliasMap := langtables.Fields(lang).NonTerminalAliasMap
		if sym < 0 || sym >= len(aliasMap) {
			t.Fatalf("missing alias map for %q", name)
		}
		aliases := aliasMap[sym]
		if len(aliases) != len(want) {
			t.Fatalf("alias map for %q = %v, want %v", name, aliases, want)
		}
		for i, alias := range aliases {
			if got := lang.SymbolNames[alias]; got != want[i] {
				t.Fatalf("alias map for %q at %d = %q, want %q", name, i, got, want[i])
			}
		}
	}
}

// After a comment that is a rule of its own, the parser must reduce before it reads
// the next token. Without that knowledge the next token is a syntax error.
func TestLoadedFileReadsComments(t *testing.T) {
	for name, src := range map[string]string{
		"ini":  "; note\n[a]\nb = c\n",
		"lua":  "-- note\nlocal x = 1\n",
		"rust": "// note\nfn main() {}\n",
		"wat":  "(module (; note ;) (func))\n",
	} {
		lang, err := gotreesitter.LoadLanguage(BlobByName(name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		AttachLanguageSupport(name, lang)
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if root := tree.RootNode(); root.HasError() {
			t.Errorf("%s: %s", name, root.SExpr(lang))
		}
		tree.Release()
	}
}

// TestLoadedFileReusesTheTree: a program that loads a grammar file with
// gotreesitter.LoadLanguage gets the certified tables, so an edit reuses the
// old tree. A grammar with an external scanner needs LoadLanguage of this
// package, which attaches it.
func TestLoadedFileReusesTheTree(t *testing.T) {
	compared := 0
	for _, entry := range AllLanguages() {
		lang, err := gotreesitter.LoadLanguage(BlobByName(entry.Name))
		if err != nil {
			t.Fatalf("%s: %v", entry.Name, err)
		}
		if lang.ExternalTokenCount > 0 {
			continue
		}
		compared++
		src := []byte(ParseSmokeSample(entry.Name))
		parser := gotreesitter.NewParser(lang)
		tree, err := parser.Parse(src)
		if err != nil {
			t.Fatalf("%s: %v", entry.Name, err)
		}
		end, at := uint32(len(src)), tree.RootNode().EndPoint()
		tree.Edit(gotreesitter.InputEdit{
			StartByte: end, OldEndByte: end, NewEndByte: end + 1,
			StartPoint: at, OldEndPoint: at, NewEndPoint: gotreesitter.Point{Row: at.Row + 1},
		})
		edited, profile, err := parser.ParseIncrementalProfiled(append(slices.Clone(src), '\n'), tree)
		if err != nil {
			t.Fatalf("%s: %v", entry.Name, err)
		}
		if profile.ReuseUnsupported {
			t.Errorf("%s: an edit parses the whole text: %s", entry.Name, profile.ReuseUnsupportedReason)
		}
		edited.Release()
		tree.Release()
	}
	if compared == 0 {
		t.Fatal("no grammar without an external scanner")
	}
}
