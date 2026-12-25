package grammargen

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

func TestCCodegenPreservesEOFAccept(t *testing.T) {
	states := []gts.LexState{
		{Default: -1, EOF: 1},
		{AcceptEOF: true, Default: -1, EOF: -1},
	}
	var output strings.Builder
	emitLexFunction(&output, "ts_lex", states, []string{"ts_builtin_sym_end"}, map[int]bool{0: true}, nil, lexEmitOptions{})
	if !strings.Contains(output.String(), "case 1:\n      if (eof) {\n        ACCEPT_TOKEN(ts_builtin_sym_end);\n      }") {
		t.Fatalf("C lexer lost end acceptance:\n%s", output.String())
	}
}
