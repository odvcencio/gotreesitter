package engine_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
	"github.com/odvcencio/gotreesitter/internal/tablebuild"
)

// Files that ts2go wrote do not say which states read no token.
// LoadLanguage finds them: the same ones that the table builder marks.
func TestLoadLanguageFindsTheEndsOfExtras(t *testing.T) {
	const (
		none  = ^uint32(0)
		space = `{"type": "PATTERN", "value": "\\s"}`
		note  = `{"type": "SYMBOL", "name": "note"}`
		// note: "(" "x"* ")"
		plain = `{"type": "SEQ", "members": [{"type": "STRING", "value": "("},
			{"type": "REPEAT", "content": {"type": "STRING", "value": "x"}}, {"type": "STRING", "value": ")"}]}`
		// note: "(" use, where use: "use" word
		nested = `{"type": "SEQ", "members": [{"type": "STRING", "value": "("}, {"type": "SYMBOL", "name": "use"}]}`
		token  = `{"type": "TOKEN", "content": ` + plain + `}`
	)
	for _, tc := range []struct {
		name, extras, note string
		marked             int
	}{
		{"no extra", ``, plain, 0},
		{"a token", space + `,` + note, token, 0},
		{"a rule", space + `,` + note, plain, 2},
		{"a rule and no token", note, plain, 2},
		{"a rule that ends with a rule", space + `,` + note, nested, 2},
	} {
		lang, err := tablebuild.BuildLanguage([]byte(fmt.Sprintf(`{"name": "words", "extras": [%s], "rules": {
			"file": {"type": "SEQ", "members": [{"type": "SYMBOL", "name": "word"}, {"type": "CHOICE", "members": [{"type": "SYMBOL", "name": "use"}, {"type": "SYMBOL", "name": "note"}, {"type": "BLANK"}]}]},
			"use": {"type": "SEQ", "members": [{"type": "STRING", "value": "use"}, {"type": "SYMBOL", "name": "word"}]},
			"word": {"type": "PATTERN", "value": "[a-z]+"},
			"note": %s}}`, tc.extras, tc.note)), "words", 15)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		load := func() []engine.LexMode {
			file, err := gotreesitter.EncodeLanguageBlob(langtables.New(lang))
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := gotreesitter.LoadLanguage(file)
			if err != nil {
				t.Fatal(err)
			}
			return langtables.Fields(loaded).LexModes
		}
		if !slices.Equal(load(), lang.LexModes) {
			t.Errorf("%s: loading changes a file that has the marks", tc.name)
		}
		want, marked := make([]uint32, len(lang.LexModes)), 0
		for i := range want {
			if want[i] = lang.LexModes[i].LexStateIndex(); want[i] == none {
				lang.LexModes[i].SetLexStateIndex(0)
				marked++
			}
		}
		if marked != tc.marked {
			t.Fatalf("%s: the builder marks %d states, want %d", tc.name, marked, tc.marked)
		}
		for i, mode := range load() {
			if got := mode.LexStateIndex(); got != want[i] {
				t.Errorf("%s: state %d has the lexer state %d, want %d", tc.name, i, int32(got), int32(want[i]))
			}
		}
	}
}
