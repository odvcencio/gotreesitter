package gotreesitter

import "testing"

func TestLexerFailedErrorAttemptEOFAndMultiline(t *testing.T) {
	states := []LexState{
		{Default: -1, EOF: -1, Transitions: []LexTransition{{Lo: '\'', Hi: '\'', NextState: 1}}},
		{Default: -1, EOF: -1, Transitions: []LexTransition{
			{Lo: '}', Hi: '}', NextState: 1},
			{Lo: '\n', Hi: '\n', NextState: 1},
		}},
	}
	for _, source := range []string{"'}", "'\n}"} {
		t.Run(source, func(t *testing.T) {
			lex := NewLexer(states, []byte(source))
			lex.hasErrorRunLexState, lex.errorModeRetry = true, true
			wantPoint := Point{Column: 2}
			if len(source) == 3 {
				wantPoint = Point{Row: 1, Column: 1}
			}
			token := lex.NextWithErrorRuns(0)
			if token.Symbol != errorSymbol || token.Text != source || token.StartByte != 0 || token.EndByte != uint32(len(source)) || token.EndPoint != wantPoint {
				t.Fatalf("failed EOF attempt=%+v", token)
			}
			eof := lex.NextWithErrorRuns(0)
			if eof.Symbol != 0 || eof.StartByte != uint32(len(source)) || eof.EndByte != eof.StartByte || eof.StartPoint != wantPoint {
				t.Fatalf("EOF=%+v", eof)
			}
		})
	}
}

func TestLexerErrorRunPreservesFailedAttemptBytes(t *testing.T) {
	states := []LexState{
		{Default: -1, EOF: -1, Transitions: []LexTransition{
			{Lo: '\'', Hi: '\'', NextState: 1},
			{Lo: '}', Hi: '}', NextState: 3},
			{Lo: 'a', Hi: 'a', NextState: 3},
		}},
		{Default: -1, EOF: -1, Transitions: []LexTransition{{Lo: '}', Hi: '}', NextState: 2}}},
		{Default: -1, EOF: -1},
		{AcceptToken: 1, Default: -1, EOF: -1},
	}
	source, end := "'}a", uint32(2)
	lex := NewLexer(states, []byte(source))
	lex.hasErrorRunLexState = true
	lex.errorModeRetry = true
	token := lex.NextWithErrorRuns(0)
	if token.Symbol != errorSymbol || token.Text != "'}" || token.StartByte != 0 || token.EndByte != end || token.EndPoint != (Point{Column: end}) {
		t.Fatalf("failed attempt lost consumed bytes: %+v", token)
	}
	next := lex.NextWithErrorRuns(0)
	if next.Symbol != 1 || next.Text != "a" || next.StartByte != end || next.EndByte != end+1 {
		t.Fatalf("next token=%+v", next)
	}
}
