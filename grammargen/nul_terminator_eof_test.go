package grammargen

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// nulTerminatorGrammar ends a statement with a newline, a semicolon or the
// bare NUL string, as tree-sitter-go's terminator choice("\n", ";", "\0")
// does. The last statement may omit its terminator, so the end token is
// valid after a statement as after a terminator. SeparateErrorLexMode puts
// every fixed string, NUL included, into the error-recovery lex mode.
func nulTerminatorGrammar() *Grammar {
	g := NewGrammar("nul_terminator")
	g.Define("source_file", Seq(
		Repeat(Seq(Sym("statement"), Sym("_terminator"))),
		Optional(Sym("statement")),
	))
	g.Define("statement", Sym("identifier"))
	g.Define("_terminator", Choice(Str("\n"), Str(";"), Str("\x00")))
	g.Define("identifier", Pat(`[a-z]+`))
	g.SetExtras(Pat(`[ \t]`))
	g.SeparateErrorLexMode = true
	return g
}

// TestBareNULTerminatorKeepsEndOfInput checks that a bare "\x00" terminal
// matches a NUL byte and that the end of input still lexes as the end token.
// The tree-sitter generator gives every lex state where the end token is
// valid an end-of-input arm (build_lex_table.rs populate_state; render.rs
// add_lex_state renders it as "if (eof) ADVANCE(n)") and renders a '\0'
// transition outside an ADVANCE_MAP as a test on a NUL byte (render.rs
// add_character_range_conditions: "(!eof && lookahead == 00)"). Each
// expected tree is also checked against the port of the tree-sitter table
// builder for the same grammar.
func TestBareNULTerminatorKeepsEndOfInput(t *testing.T) {
	lang, err := GenerateLanguage(nulTerminatorGrammar())
	if err != nil {
		t.Fatal(err)
	}
	ref := nulTerminatorGrammar()
	ref.TableBuilder = TableBuilderTreeSitter
	refLang, err := GenerateLanguage(ref)
	if err != nil {
		t.Fatal(err)
	}
	const one = "(source_file (statement (identifier)))"
	const two = "(source_file (statement (identifier)) (statement (identifier)))"
	for _, tc := range []struct {
		src, want string
	}{
		{"", "(source_file)"},
		{"a", one},
		{"a\n", one},
		{"a;", one},
		{"a\nb", two},
		{"a;b\n", two},
		{"a\x00b", two},
	} {
		p := gotreesitter.NewParser(lang)
		// A zero-width token in the error-recovery mode repeats without end;
		// the limits make that failure finish quickly.
		p.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: 10000})
		p.SetTimeoutMicros(10_000_000)
		tree, err := p.Parse([]byte(tc.src))
		if err != nil {
			t.Fatalf("%q: %v", tc.src, err)
		}
		if stop := tree.ParseStopReason(); stop != gotreesitter.ParseStopAccepted {
			t.Errorf("%q: parse stopped: %s", tc.src, stop)
			continue
		}
		root := tree.RootNode()
		if got := root.SExpr(lang); root.HasError() || got != tc.want {
			t.Errorf("%q: got %s (hasError=%t), want %s", tc.src, got, root.HasError(), tc.want)
		}
		if root.EndByte() != uint32(len(tc.src)) {
			t.Errorf("%q: root ends at byte %d, want %d", tc.src, root.EndByte(), len(tc.src))
		}
		refTree, err := gotreesitter.NewParser(refLang).Parse([]byte(tc.src))
		if err != nil {
			t.Fatalf("%q: table builder parse: %v", tc.src, err)
		}
		if r := refTree.RootNode(); r.HasError() || r.SExpr(refLang) != tc.want {
			t.Errorf("%q: tree-sitter table builder gives %s, want %s", tc.src, r.SExpr(refLang), tc.want)
		}
	}
}

// TestBareNULTerminatorIsNotEmpty checks that the NUL terminal cannot stand
// between two statements without a byte. Before the fix, without
// SeparateErrorLexMode, "a b" parsed as two statements with no error.
func TestBareNULTerminatorIsNotEmpty(t *testing.T) {
	g := nulTerminatorGrammar()
	g.SeparateErrorLexMode = false
	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatal(err)
	}
	p := gotreesitter.NewParser(lang)
	p.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: 10000})
	p.SetTimeoutMicros(10_000_000)
	tree, err := p.Parse([]byte("a b"))
	if err != nil {
		t.Fatal(err)
	}
	if stop := tree.ParseStopReason(); stop != gotreesitter.ParseStopAccepted {
		t.Fatalf("parse stopped: %s", stop)
	}
	if root := tree.RootNode(); !root.HasError() {
		t.Fatalf("got %s without an error; a terminator must separate two statements", root.SExpr(lang))
	}
}
