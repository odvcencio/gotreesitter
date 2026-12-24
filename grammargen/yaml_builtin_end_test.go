package grammargen

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

// All tokens of YAML come from its external scanner. The lexer of the pinned
// parser.c starts in a state that accepts the end anywhere, which decides what
// a syntax error becomes.
func TestYAMLLexerAcceptsEndAnywhere(t *testing.T) {
	g := YAMLGrammar()
	lang, blob, err := GenerateLanguageAndBlob(g)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := gts.LoadLanguage(blob)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []*engine.LanguageFields{langtables.Fields(lang), langtables.Fields(loaded)} {
		if len(f.LexStates) != 2 || !f.LexerStateAcceptsEndBeforeEOF(0) || f.LexStates[0].EOF != 1 || len(f.LexStates[0].Transitions) != 0 {
			t.Fatalf("lex states %+v, want a start state that accepts the end anywhere and reads nothing", f.LexStates)
		}
	}
	c, err := GenerateC(g)
	if err != nil {
		t.Fatal(err)
	}
	_, lexer, _ := strings.Cut(c, "static bool ts_lex(")
	lexer, _, _ = strings.Cut(lexer, "static const")
	const want = "    case 0:\n      ACCEPT_TOKEN(ts_builtin_sym_end);\n      if (eof) ADVANCE(1);\n      END_STATE();\n"
	if !strings.Contains(lexer, want) {
		t.Fatalf("the start state in C is not that of the pinned parser.c:\n%s", lexer)
	}
}
