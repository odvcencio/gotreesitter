package gotreesitter

import "testing"

func TestLexerAcceptEOFOnlyAtEnd(t *testing.T) {
	states := []LexState{{AcceptEOF: true, Default: -1, EOF: -1}}
	lex := NewLexer(states, []byte("x"))
	if token, ok := lex.scanContiguous(0, 0, 0, 0); ok {
		t.Fatalf("accepted end before input ended: %+v", token)
	}
	if token, ok := lex.scanContiguous(0, 1, 0, 1); !ok || token.Symbol != 0 || token.EndByte != 1 {
		t.Fatalf("missing end acceptance: token=%+v ok=%v", token, ok)
	}
}

func TestLexerEOFAcceptReplacesEqualWidthToken(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  LexState
		want Symbol
	}{
		{"end", LexState{AcceptEOF: true, Default: -1, EOF: -1}, 0},
		{"token", LexState{AcceptToken: 2, Default: -1, EOF: -1}, 2},
		{"nonaccepting", LexState{Default: -1, EOF: -1}, 1},
		{"lower_priority", LexState{AcceptEOF: true, AcceptPriority: 1, Default: -1, EOF: -1}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			states := []LexState{
				{Default: -1, EOF: -1, Transitions: []LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
				{AcceptToken: 1, Default: -1, EOF: 2},
				tc.end,
			}
			lex := NewLexer(states, []byte("a"))
			token, ok := lex.scanContiguous(0, 0, 0, 0)
			if !ok || token.Symbol != tc.want || token.StartByte != 0 || token.EndByte != 1 {
				t.Fatalf("token=%+v ok=%v, want symbol %d", token, ok, tc.want)
			}
		})
	}
}
