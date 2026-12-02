package engine

import "testing"

// unescapePunctuationSymbolName must be the exact inverse of grammargen's
// escapeAnonymousName (which escapes only `?` → `\?`). Every other
// backslash in a blob symbol name is literal token text or regex source
// that the C oracle reports verbatim. Cases below are real symbol names
// from the embedded grammar blobs, verified against the pinned C parsers.
func TestUnescapePunctuationSymbolName(t *testing.T) {
	cases := []struct {
		in, want string
		grammar  string
	}{
		// generator-escaped `?` — must unescape
		{`\?`, `?`, "ruby/yaml/many"},
		{`defined\?`, `defined?`, "ruby"},
		{`\?\?=`, `??=`, "javascript/c_sharp"},
		{`\?.`, `?.`, "kotlin/groovy"},
		{`as\?`, `as?`, "kotlin"},
		{`.\?`, `.?`, "matlab/zig"},
		{`(\?<`, `(?<`, "regex"},
		{`\?=`, `?=`, "make/vhdl"},
		{`==\?`, `==?`, "verilog"},
		{`:\?>`, `:?>`, "fsharp"},
		// literal `\?` token text: generator escapes it to `\\?`, and the
		// inverse must restore exactly one backslash (C displays `\?`).
		{`\\?`, `\?`, "textproto"},
		// literal backslash token text — must stay untouched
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
		// regex-source token names — C keeps pattern source verbatim
		{`\.not\.`, `\.not\.`, "fortran"},
		{`\.eqv\.`, `\.eqv\.`, "fortran"},
		// no backslash at all — fast path
		{`(`, `(`, "any"},
		{`module`, `module`, "any"},
	}
	for _, c := range cases {
		if got := unescapePunctuationSymbolName(c.in); got != c.want {
			t.Errorf("%s: unescapePunctuationSymbolName(%q) = %q, want %q", c.grammar, c.in, got, c.want)
		}
	}
}

func TestCoreQueryUnescapesPunctuationSymbolNames(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName:            "test_qmark_core_query",
		LanguageVersion: 14,
		SymbolCount:     5,
		TokenCount:      4,
		StateCount:      2,
		LargeStateCount: 2,
		SymbolNames:     []string{"end", `\?`, `:\?>`, "comment", "root"},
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
		t.Fatalf("ensureCorePlan declined query referencing unescaped ?/:?> tokens")
	}
	src := []byte("? :?>")
	qNode := leaf(Symbol(1), false, 0, 1)
	castNode := leaf(Symbol(2), false, 2, 5)
	root := parent(Symbol(4), true, []*Node{qNode, castNode}, []FieldID{0, 0})
	matches := q.Execute(NewTree(root, src, lang))
	if len(matches) != 2 || matches[0].Captures[0].CaptureName != "q" || matches[1].Captures[0].CaptureName != "cast" {
		t.Fatalf("unexpected matches for unescaped ?/:?> tokens: %+v", matches)
	}
	if lang.symbolNames()[1] != `\?` || lang.symbolNames()[2] != `:\?>` {
		t.Fatalf("lang.SymbolNames was mutated to [%q, %q], want [%q, %q]", lang.symbolNames()[1], lang.symbolNames()[2], `\?`, `:\?>`)
	}
}
