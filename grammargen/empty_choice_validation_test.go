package grammargen

import (
	"strings"
	"testing"
)

func blankChoiceWarnings(warnings []string) []string {
	var out []string
	for _, w := range warnings {
		if strings.Contains(w, "blank") {
			out = append(out, w)
		}
	}
	return out
}

func TestValidateExplicitBlankChoice(t *testing.T) {
	cases := []struct {
		name string
		rule *Rule
		want int
	}{
		{"optional shape Choice(x, Blank)", Choice(Str("x"), Blank()), 0},
		{"ordinary optional", Seq(Str("x"), Optional(Str("y"))), 0},
		{"optional alone", Optional(Str("x")), 0},
		{"all blank choice", Choice(Blank()), 1},
		{"choice with two blanks and x", Choice(Str("x"), Blank(), Blank()), 1},
		{"nested optional shape", Choice(Seq(Str("x"), Choice(Str("y"), Blank())), Str("z")), 0},
		{"two blank children", Choice(Blank(), Blank(), Str("x")), 1},
		{"all blank multiple children", Choice(Blank(), Blank()), 1},
		{"normal choice", Choice(Str("x"), Str("y")), 0},
		{"optional wrapping a choice with blank", Optional(Choice(Str("x"), Blank())), 0},
		{"blank outside any choice", Seq(Str("x"), Blank()), 0},
		{"empty choice", Choice(), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGrammar("blank_choice_test")
			g.Define("start", tc.rule)
			got := blankChoiceWarnings(Validate(g))
			if len(got) != tc.want {
				t.Fatalf("blank-choice warnings = %v (%d), want %d", got, len(got), tc.want)
			}
			for _, w := range got {
				if !strings.Contains(w, `"start"`) {
					t.Errorf("warning %q does not identify rule \"start\"", w)
				}
			}
		})
	}
	var markdownBlank []string
	for _, w := range Validate(MarkdownGrammar()) {
		if strings.Contains(w, "blank choice") {
			markdownBlank = append(markdownBlank, w)
		}
	}
	if len(markdownBlank) != 0 {
		t.Fatalf("markdown blank-choice warnings = %v (%d), want 0", markdownBlank, len(markdownBlank))
	}
}
