package engine

import (
	"slices"
	"strings"
	"testing"
)

// punctuationNames are symbol names of shipped grammars, as pinned C reports
// them, and their spelling in a grammar file. Only a question mark is spelled
// differently there. Every other backslash is token text or pattern source.
var punctuationNames = []struct{ name, stored, grammar string }{
	{`?`, `\?`, "ruby/yaml/many"},
	{`defined?`, `defined\?`, "ruby"},
	{`??=`, `\?\?=`, "javascript/c_sharp"},
	{`?.`, `\?.`, "kotlin/groovy"},
	{`as?`, `as\?`, "kotlin"},
	{`.?`, `.\?`, "matlab/zig"},
	{`(?<`, `(\?<`, "regex"},
	{`?=`, `\?=`, "make/vhdl"},
	{`==?`, `==\?`, "verilog"},
	{`:?>`, `:\?>`, "fsharp"},
	{`\?`, `\\?`, "textproto"},
	{`\(`, `\(`, "pkl/swift/jq string interpolation"},
	{`\#(`, `\#(`, "pkl/cue custom-delimiter interpolation"},
	{`\######(`, `\######(`, "pkl"},
	{`\=`, `\=`, "circom/brightscript"},
	{`\;`, `\;`, "tmux/cmake"},
	{`\"`, `\"`, "twig"},
	{`\]`, `\]`, "org/mermaid"},
	{`\)`, `\)`, "org"},
	{`\/`, `\/`, "tlaplus"},
	{`/\`, `/\`, "tlaplus"},
	{`\{`, `\{`, "java/luau"},
	{`\`, `\`, "gitignore/hack/many"},
	{`\\`, `\\`, "elixir"},
	{`\.not\.`, `\.not\.`, "fortran"},
	{`\.eqv\.`, `\.eqv\.`, "fortran"},
	{`(`, `(`, "any"},
	{`module`, `module`, "any"},
}

func TestSymbolNamesInGrammarFiles(t *testing.T) {
	var names []string
	for _, c := range punctuationNames {
		if got := storedSymbolName(c.name); got != c.stored {
			t.Errorf("%s: storedSymbolName(%q) = %q, want %q", c.grammar, c.name, got, c.stored)
		}
		if got := loadedSymbolName(c.stored); got != c.name {
			t.Errorf("%s: loadedSymbolName(%q) = %q, want %q", c.grammar, c.stored, got, c.name)
		}
		names = append(names, c.name)
	}
	// Files of older generators hold some question marks as they are.
	if got := loadedSymbolName("?"); got != "?" {
		t.Errorf(`loadedSymbolName("?") = %q`, got)
	}

	fields := &LanguageFields{LanguageName: "names", SymbolCount: uint32(len(names)), SymbolNames: names}
	for i, name := range names {
		meta := SymbolMetadata{SymbolName: name, Visible: true}
		if i%2 == 1 {
			meta.SymbolName = "own?" + name // not the symbol's name: the file holds it apart
		}
		fields.SymbolMetadata = append(fields.SymbolMetadata, meta)
	}
	for _, format := range []struct {
		name   string
		encode func(*Language) ([]byte, error)
	}{
		{"gob", EncodeLanguageBlob},
		{"v3", func(l *Language) ([]byte, error) { return EncodeLanguageBlobV3(l, "test") }},
	} {
		t.Run(format.name, func(t *testing.T) {
			lang := NewLanguage(fields)
			wantNames, wantMetadata := slices.Clone(names), slices.Clone(fields.SymbolMetadata)
			blob, err := format.encode(lang)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(lang.symbolNames(), wantNames) || !slices.Equal(lang.symbolMetadata(), wantMetadata) {
				t.Error("encoding changed the names of the language")
			}
			loaded, err := LoadLanguage(blob)
			if err != nil {
				t.Fatal(err)
			}
			if got := loaded.symbolNames(); !slices.Equal(got, wantNames) {
				t.Errorf("loaded names %q, want %q", got, wantNames)
			}
			if got := loaded.symbolMetadata(); !slices.Equal(got, wantMetadata) {
				t.Errorf("loaded metadata %+v, want %+v", got, wantMetadata)
			}
		})
	}
}

// TestGrammarFileSpellsQuestionMarks reads the raw payload: the spelling in the
// file must stay, because older releases read it.
func TestGrammarFileSpellsQuestionMarks(t *testing.T) {
	raw, err := EncodeLanguageBlobV3Payload(NewLanguage(&LanguageFields{SymbolCount: 2, SymbolNames: []string{"end", "a??b"}}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `a\?\?b`) {
		t.Errorf("the payload does not hold the stored spelling: %q", raw)
	}
}

func TestCoreQueryFindsPunctuationSymbols(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName:    "test_qmark_core_query",
		LanguageVersion: 14,
		SymbolCount:     5,
		TokenCount:      4,
		StateCount:      2,
		LargeStateCount: 2,
		SymbolNames:     []string{"end", `?`, `:?>`, "comment", "root"},
		SymbolMetadata: []SymbolMetadata{
			{Visible: false, Named: true},
			{Visible: true, Named: false},
			{Visible: true, Named: false},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
		},
		ParseTable: [][]uint16{
			{0, 0, 0, 0, 0},
			{0, 0, 0, 0, 0},
		},
		ParseActions: []ParseActionEntry{{}},
		LexModes:     []LexMode{{}, {}},
		LexStates:    []LexState{{Default: -1, EOF: -1}},
	})
	q, err := NewQuery(`"?" @q ":?>" @cast`+"\n"+`(root (comment)+ @doc)`, lang)
	if err != nil {
		t.Fatalf("NewQuery failed: %v", err)
	}
	cq, _, _, ok := q.ensureCorePlan(lang)
	if !ok || cq == nil {
		t.Fatalf("ensureCorePlan declined query referencing ?/:?> tokens")
	}
	src := []byte("? :?>")
	qNode := leaf(Symbol(1), false, 0, 1)
	castNode := leaf(Symbol(2), false, 2, 5)
	root := parent(Symbol(4), true, []*Node{qNode, castNode}, []FieldID{0, 0})
	matches := q.Execute(NewTree(root, src, lang))
	if len(matches) != 2 || matches[0].Captures[0].CaptureName != "q" || matches[1].Captures[0].CaptureName != "cast" {
		t.Fatalf("unexpected matches for ?/:?> tokens: %+v", matches)
	}
}
