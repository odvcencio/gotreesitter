package parse_test

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestGoFullParseBenchmarkSourceStaysWithinDefaultNodeBudget(t *testing.T) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	src := makeGoBenchmarkSource(400)

	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	defer tree.Release()

	requireCompleteParse(t, tree, src, lang, "full dfa")
}
