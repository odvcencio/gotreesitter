package grammargen

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// tree-sitter's C CLI compiles {n,} with n >= 2 as exactly {n}: in
// expand_tokens.rs the (min, None) arm builds the zero_or_more loop exiting
// to next_state_id, then builds the min-count chain ALSO exiting straight to
// next_state_id, so the loop is never wired in and stays unreachable. The C
// oracle therefore lexes `\x0000000` inside a Go interpreted string literal
// as escape_sequence `\x00` (exactly 2 hex digits) + content `00000`, while
// a faithful regex reading would consume all 7 hex digits. C oracle behavior
// wins: {n,} (n >= 2) must truncate to {n}. {0,} and {1,} hit the dedicated
// star/plus arms in the C CLI and stay unbounded.

// TestGoHexEscapeStringLiteralTreeShape locks the end-to-end tree shape for
// the corpus repro: `" \x0000000\x00"` must parse as content, \x00 escape,
// 00000 content, \x00 escape — matching the C oracle.
func TestGoHexEscapeStringLiteralTreeShape(t *testing.T) {
	g := NewGrammar("hex_escape_truncation")
	g.Define("source_file", Sym("interpreted_string_literal"))
	g.Define("interpreted_string_literal", Seq(
		Str(`"`),
		Repeat(Choice(
			Alias(
				ImmToken(Prec(1, Pat(`[^"\n\\]+`))),
				"interpreted_string_literal_content", true,
			),
			Sym("escape_sequence"),
		)),
		ImmToken(Str(`"`)),
	))
	g.Define("escape_sequence", ImmToken(Seq(
		Str(`\`),
		Choice(
			Pat(`[^xuU]`),
			Pat(`\d{2,3}`),
			Pat(`x[0-9a-fA-F]{2,}`),
			Pat(`u[0-9a-fA-F]{4}`),
			Pat(`U[0-9a-fA-F]{8}`),
		),
	)))

	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage: %v", err)
	}
	tree, err := gotreesitter.NewParser(lang).Parse([]byte(`" \x0000000\x00"`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer tree.Release()
	want := "(source_file (interpreted_string_literal (interpreted_string_literal_content) (escape_sequence) (interpreted_string_literal_content) (escape_sequence)))"
	if got := tree.RootNode().SExpr(lang); got != want {
		t.Fatalf("SExpr = %s, want %s", got, want)
	}
}
