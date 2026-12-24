package grammargen

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// nulTerminatorGrammar ends a statement with a newline, a semicolon or the
// bare NUL string, as tree-sitter-go's terminator choice("\n", ";", "\0")
// does. The last statement may omit its terminator, so the end token is
// valid after a statement as after a terminator.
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
// add_character_range_conditions: "(!eof && lookahead == 00)").
func TestBareNULTerminatorKeepsEndOfInput(t *testing.T) {
	const one = "(source_file (statement (identifier)))"
	const two = "(source_file (statement (identifier)) (statement (identifier)))"
	checkTrees(t, nulTerminatorGrammar, []builderTreeCase{
		{"", "(source_file)"},
		{"a", one},
		{"a\n", one},
		{"a;", one},
		{"a\nb", two},
		{"a;b\n", two},
		{"a\x00b", two},
	})
}

// TestBareNULTerminatorIsNotEmpty checks that the NUL terminal cannot stand
// between two statements without a byte.
func TestBareNULTerminatorIsNotEmpty(t *testing.T) {
	lang, err := GenerateLanguage(nulTerminatorGrammar())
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

// TestNulTerminatorCRLF checks the two-byte "\r\n" terminator, including a
// CRLF-terminated statement followed by a final statement that ends at EOF
// with no trailing newline, and CRLF at EOF.
func TestNulTerminatorCRLF(t *testing.T) {
	const one = "(source_file (statement (identifier)))"
	const two = "(source_file (statement (identifier)) (statement (identifier)))"
	const three = "(source_file (statement (identifier)) (statement (identifier)) (statement (identifier)))"
	const four = "(source_file (statement (identifier)) (statement (identifier)) (statement (identifier)) (statement (identifier)))"
	checkTrees(t, nulTerminatorCRLFGrammar, []builderTreeCase{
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
// and NUL inside an identifier pattern: a string/pattern terminator consumes
// one NUL byte and still lexes a real end of input, while a NUL inside a
// pattern is ordinary token content.
func TestNulTerminatorPatternVsString(t *testing.T) {
	const empty = "(source_file)"
	const one = "(source_file (statement (identifier)))"
	const two = "(source_file (statement (identifier)) (statement (identifier)))"

	// Str("\x00") terminator.
	checkTrees(t, nulTerminatorGrammar, []builderTreeCase{
		{"", empty},
		{"a", one},
		{"a\x00b", two},
		{"a\x00", one},
	})
	// Pat(`[\x00]`) terminator (bare NUL inside the pattern): same behavior.
	checkTrees(t, nulTerminatorPatternGrammar, []builderTreeCase{
		{"", empty},
		{"a", one},
		{"a\x00b", two},
		{"a\x00", one},
		{"a\nb", two},
		{"a;b", two},
	})
	// NUL inside the identifier pattern: the NUL is part of the token, so
	// "a\x00b" is a single identifier, and a lone NUL at EOF is a statement.
	checkTrees(t, nulInIdentifierGrammar, []builderTreeCase{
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
// an identifier after a '\n', ';', NUL, or CRLF terminator -- for the
// string-NUL, CRLF, and pattern-NUL grammars.
func TestNulTerminatorEOFWithoutTrailingNewline(t *testing.T) {
	const empty = "(source_file)"
	const one = "(source_file (statement (identifier)))"
	const two = "(source_file (statement (identifier)) (statement (identifier)))"

	checkTrees(t, nulTerminatorGrammar, []builderTreeCase{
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
	checkTrees(t, nulTerminatorCRLFGrammar, []builderTreeCase{
		{"", empty},
		{"a", one},
		{"a\r\nb", two},
		{"a\r\n", one},
	})
	checkTrees(t, nulInIdentifierGrammar, []builderTreeCase{
		{"\x00", one},
		{"a\x00", one},
		{"ab\x00cd", one},
	})
}
