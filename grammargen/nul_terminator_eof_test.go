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
	return nulTerminatorStmtGrammar("nul_terminator", Choice(Str("\n"), Str(";"), Str("\x00")), Pat(`[a-z]+`))
}

// nulTerminatorStmtGrammar builds the statement/terminator grammar above
// with the given terminator choice and identifier pattern.
func nulTerminatorStmtGrammar(name string, terminator, identifier *Rule) *Grammar {
	g := NewGrammar(name)
	g.Define("source_file", Seq(
		Repeat(Seq(Sym("statement"), Sym("_terminator"))),
		Optional(Sym("statement")),
	))
	g.Define("statement", Sym("identifier"))
	g.Define("_terminator", terminator)
	g.Define("identifier", identifier)
	g.SetExtras(Pat(`[ \t]`))
	g.SeparateErrorLexMode = true
	return g
}

// nulTerminatorCRLFGrammar adds the two-byte CRLF string terminator to the
// choice. The lexer must take the longest match, so "\r\n" is a single
// terminator rather than a stray '\r' followed by the "\n" terminator.
func nulTerminatorCRLFGrammar() *Grammar {
	return nulTerminatorStmtGrammar("nul_terminator_crlf", Choice(Str("\r\n"), Str("\n"), Str(";"), Str("\x00")), Pat(`[a-z]+`))
}

// nulTerminatorPatternGrammar replaces the bare-NUL string terminator with
// a pattern whose character class holds the bare NUL (Pat `[\x00]`). A
// pattern NUL matches a real NUL byte; it is not the end-of-input sentinel
// and must not match empty at EOF.
func nulTerminatorPatternGrammar() *Grammar {
	return nulTerminatorStmtGrammar("nul_terminator_pattern", Choice(Str("\n"), Str(";"), Pat(`[\x00]`)), Pat(`[a-z]+`))
}

// nulInIdentifierGrammar puts NUL inside the identifier pattern itself, so
// a NUL byte is identifier content rather than a terminator or EOF.
func nulInIdentifierGrammar() *Grammar {
	return nulTerminatorStmtGrammar("nul_in_identifier", Choice(Str("\n"), Str(";")), Pat(`[a-z\x00]+`))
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

// nulTermCase is one source/want pair for the table-driven checks below.
type nulTermCase struct {
	src  string
	want string
}

// assertNulTerminatorCases parses each src with both the legacy builder and
// the TableBuilderTreeSitter port for build's grammar. Every parse must be
// accepted and error-free, produce want, consume every input byte, and the
// two builders must agree.
func assertNulTerminatorCases(t *testing.T, build func() *Grammar, cases []nulTermCase) {
	t.Helper()

	legacy, err := GenerateLanguage(build())
	if err != nil {
		t.Fatal(err)
	}
	refGrammar := build()
	refGrammar.TableBuilder = TableBuilderTreeSitter
	ref, err := GenerateLanguage(refGrammar)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range cases {
		for _, cand := range []struct {
			name string
			lang *gotreesitter.Language
		}{
			{"legacy", legacy},
			{"tree-sitter-table", ref},
		} {
			p := gotreesitter.NewParser(cand.lang)
			// A zero-width token in the error-recovery mode repeats without
			// end; the limits make that failure finish quickly (see
			// TestBareNULTerminatorKeepsEndOfInput).
			p.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: 10000})
			p.SetTimeoutMicros(10_000_000)
			tree, err := p.Parse([]byte(tc.src))
			if err != nil {
				t.Errorf("%s %q: %v", cand.name, tc.src, err)
				continue
			}
			if stop := tree.ParseStopReason(); stop != gotreesitter.ParseStopAccepted {
				t.Errorf("%s %q: parse stopped: %s", cand.name, tc.src, stop)
				continue
			}
			root := tree.RootNode()
			if got := root.SExpr(cand.lang); root.HasError() || got != tc.want {
				t.Errorf("%s %q: got %s (hasError=%t), want %s", cand.name, tc.src, got, root.HasError(), tc.want)
			}
			if root.EndByte() != uint32(len(tc.src)) {
				t.Errorf("%s %q: root ends at byte %d, want %d (all input consumed)", cand.name, tc.src, root.EndByte(), len(tc.src))
			}
		}
	}
}

// TestNulTerminatorCRLF checks the two-byte "\r\n" terminator in both
// builders, including a CRLF-terminated statement followed by a final
// statement that ends at EOF with no trailing newline, and CRLF at EOF.
func TestNulTerminatorCRLF(t *testing.T) {
	const one = "(source_file (statement (identifier)))"
	const two = "(source_file (statement (identifier)) (statement (identifier)))"
	const three = "(source_file (statement (identifier)) (statement (identifier)) (statement (identifier)))"
	const four = "(source_file (statement (identifier)) (statement (identifier)) (statement (identifier)) (statement (identifier)))"
	assertNulTerminatorCases(t, nulTerminatorCRLFGrammar, []nulTermCase{
		{"a\r\n", one},
		{"a\r\nb", two},
		{"a\r\nb\r\n", two},
		{"a\nb", two},
		{"a;b\r\nc", three},
		{"a\x00b", two},
		{"a\r\nb\nc;d", four},
	})
}

// TestNulTerminatorPatternVsString checks bare NUL as a string terminal
// (Str("\x00")) against bare NUL inside a pattern terminal (Pat `[\x00]`),
// and NUL inside an identifier pattern. Both builders must agree: a
// string/pattern terminator consumes one NUL byte and still lexes a real
// end of input, while a NUL inside a pattern is ordinary token content.
func TestNulTerminatorPatternVsString(t *testing.T) {
	const empty = "(source_file)"
	const one = "(source_file (statement (identifier)))"
	const two = "(source_file (statement (identifier)) (statement (identifier)))"

	// Str("\x00") terminator.
	assertNulTerminatorCases(t, nulTerminatorGrammar, []nulTermCase{
		{"", empty},
		{"a", one},
		{"a\x00b", two},
		{"a\x00", one},
	})
	// Pat(`[\x00]`) terminator (bare NUL inside the pattern): same behavior.
	assertNulTerminatorCases(t, nulTerminatorPatternGrammar, []nulTermCase{
		{"", empty},
		{"a", one},
		{"a\x00b", two},
		{"a\x00", one},
		{"a\nb", two},
		{"a;b", two},
	})
	// NUL inside the identifier pattern: the NUL is part of the token, so
	// "a\x00b" is a single identifier, and a lone NUL at EOF is a statement.
	assertNulTerminatorCases(t, nulInIdentifierGrammar, []nulTermCase{
		{"\x00", one},
		{"a\x00", one},
		{"a\x00b", one},
		{"a\x00b\nc", two},
		{"a\x00b;c\x00d", two},
		{"ab\ncd", two},
	})
}

// TestNulTerminatorEOFWithoutTrailingNewline checks that the final
// statement may end exactly at EOF -- empty input, a bare identifier, or
// an identifier after a '\n', ';', NUL, or CRLF terminator -- in both
// builders, for the string-NUL, CRLF, and pattern-NUL grammars.
func TestNulTerminatorEOFWithoutTrailingNewline(t *testing.T) {
	const empty = "(source_file)"
	const one = "(source_file (statement (identifier)))"
	const two = "(source_file (statement (identifier)) (statement (identifier)))"

	assertNulTerminatorCases(t, nulTerminatorGrammar, []nulTermCase{
		{"", empty},
		{"a", one},
		{"ab", one},
		{"a;b", two},
		{"a\nb", two},
		{"a\x00b", two},
		// Trailing terminator then EOF, for contrast.
		{"a\n", one},
		{"a;", one},
		{"a\x00", one},
	})
	assertNulTerminatorCases(t, nulTerminatorCRLFGrammar, []nulTermCase{
		{"", empty},
		{"a", one},
		{"a\r\nb", two},
		{"a\r\n", one},
	})
	assertNulTerminatorCases(t, nulInIdentifierGrammar, []nulTermCase{
		{"\x00", one},
		{"a\x00", one},
		{"ab\x00cd", one},
	})
}
