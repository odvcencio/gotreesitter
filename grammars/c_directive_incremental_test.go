package grammars_test

import (
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
)

// TestCDirectiveReuseMatchesFresh covers reparses that stop to reuse the old tree inside
// a preprocessor line, where the newline has a meaning (issue #454), and edits next to an
// error region. Each case is a text and the texts that one edit each makes of it.
func TestCDirectiveReuseMatchesFresh(t *testing.T) {
	const define, include = "#define N 1\n\nint f() { return N; }\n", "#include <iostream>\n\nint f() { return N; }\n"
	for _, name := range []string{"c", "cpp"} {
		entry := grammars.DetectLanguageByName(name)
		if entry == nil || entry.Language() == nil {
			continue // not in this build
		}
		for _, tc := range []struct {
			name  string
			texts []string
		}{
			{"directive inside a block", []string{" f{#T\n}", "x f{#T\n}"}},
			{"define, then a space at the end", []string{define, define + " "}},
			{"define, then a function at the end", []string{define, define + "int g() { return 1; }\n"}},
			{"include, then a space at the end", []string{include, include + " "}},
			{"token before a directive", []string{"m#d", "x#d"}},
			{"edits across an error region", []string{"}#e", "x}#e", "xx#e", "x#e"}},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				var next [][]byte
				for _, text := range tc.texts[1:] {
					next = append(next, []byte(text))
				}
				requireIncrementalMatchesFresh(t, entry.Language(), []byte(tc.texts[0]), next...)
			})
		}
	}
}
