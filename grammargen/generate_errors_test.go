package grammargen

import (
	"strings"
	"testing"
)

// TestGenerateRejectsWhatTablesCannotHold checks that such a grammar gives an
// error that names the rule, and not tables with a value cut off.
func TestGenerateRejectsWhatTablesCannotHold(t *testing.T) {
	sequence := func(n int, more ...*Rule) *Grammar {
		g := NewGrammar("sequence")
		var kids []*Rule
		for i := 0; i < n; i++ {
			kids = append(kids, Str("a"))
		}
		g.Define("root", Seq(append(kids, more...)...))
		return g
	}
	pattern := func(p string) *Grammar {
		g := NewGrammar("pattern")
		g.Define("root", Pat(p))
		return g
	}
	inlined := pattern("a")
	inlined.SetInline("root")
	reserved := NewGrammar("reserved")
	reserved.Define("root", Seq(Sym("word"), Str(";")))
	reserved.Define("word", Pat("[a-z]+"))
	reserved.SetWord("word")
	reserved.ReservedWordSets = []ReservedWordSet{{Name: "global", Rules: []*Rule{Str("if")}}}

	for _, tc := range []struct {
		name string
		g    *Grammar
		want string
	}{
		{"children", sequence(256), "Rule `root` has a sequence of 256 children, and a Language holds at most 255"},
		{"field", sequence(256, Field("last", Str("b"))), "Field `last` is on child 257 of a sequence"},
		{"inlined start rule", inlined, "Rule `root` cannot be inlined because it is the first rule"},
		{"reserved word that is no token", reserved, "Reserved word 'if' must be a token"},
		{"repeat count", pattern("a{5000}"), "size limit: more than 1024"},
		{"character range", pattern("[z-a]"), "invalid character class range"},
		{"code point", pattern(`\x{110000}`), "invalid Unicode scalar value"},
		{"look-around", pattern("(?=a)b"), "look-around is not supported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := GenerateLanguage(tc.g); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("GenerateLanguage: %v, want %q", err, tc.want)
			}
		})
	}

	root := mustParseClean(t, mustGenerate(t, sequence(255)), strings.Repeat("a", 255))
	if n := root.ChildCount(); n != 255 {
		t.Errorf("a sequence of 255 children has %d in the tree", n)
	}
}
