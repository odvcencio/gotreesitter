package tablebuild

import (
	"testing"

	"github.com/odvcencio/gotreesitter/internal/engine"
)

// TestBuildLanguageMatchesOnEOF verifies that BuildLanguage takes
// LexState.EOF from the layout's exact end-of-input step, including
// ADVANCE_MAP(0, target) transitions without an explicit "if (eof)" guard. Go
// main lex state 1 has ADVANCE_MAP(0, 62, ...) in parser.c without "if (eof)",
// so C's end-of-input target is 62.
func TestBuildLanguageMatchesOnEOF(t *testing.T) {
	lang, err := BuildLanguage(readTestdataGrammar(t, "go"), "go", ABIVersionMax)
	if err != nil {
		t.Fatal(err)
	}
	if lang.LexStates[1].EOF != 62 {
		t.Fatalf("LexStates[1].EOF = %d, want 62", lang.LexStates[1].EOF)
	}
}

// TestStartStateAcceptsEndAnywhere builds a grammar whose only token comes from
// its external scanner. C starts the lexer of such a grammar in a state that
// accepts the end without "if (eof)", so it accepts the end at any place when
// the scanner finds no token.
func TestStartStateAcceptsEndAnywhere(t *testing.T) {
	build := func(rule string) *engine.LanguageFields {
		t.Helper()
		lang, err := BuildLanguage([]byte(`{"name": "marks", "rules": {"root": {"type": "REPEAT1", "content": `+rule+`}},
			"extras": [], "conflicts": [], "precedences": [], "inline": [], "supertypes": [],
			"externals": [{"type": "SYMBOL", "name": "mark"}]}`), "marks", ABIVersionMax)
		if err != nil {
			t.Fatal(err)
		}
		return lang
	}

	lang := build(`{"type": "SYMBOL", "name": "mark"}`)
	if len(lang.LexStates) != 2 || lang.LexStates[0].EOF != 1 {
		t.Fatalf("lex states: %+v, want a start state that goes to state 1 at the end", lang.LexStates)
	}
	if !lang.LexerStateAcceptsEndBeforeEOF(0) || lang.LexStates[0].AcceptEOF {
		t.Error("the start state does not accept the end at any place")
	}
	if lang.LexerStateAcceptsEndBeforeEOF(1) || !lang.LexStates[1].AcceptEOF {
		t.Error("state 1 does not accept the end where the text ends")
	}

	// With one token of its own, the lexer starts in a state that looks for it.
	lang = build(`{"type": "CHOICE", "members": [{"type": "SYMBOL", "name": "mark"}, {"type": "STRING", "value": "x"}]}`)
	for i := range lang.LexStates {
		if lang.LexerStateAcceptsEndBeforeEOF(i) {
			t.Errorf("state %d accepts the end at any place: %+v", i, lang.LexStates)
		}
	}
}
