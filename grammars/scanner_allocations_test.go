//go:build !race && !grammar_subset

package grammars

import (
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// TestScannersAllocateNothingPerCall parses about 8 KB in each language that has an external
// scanner. A parse of that size calls the scanner hundreds or thousands of times, so a scanner that
// allocates in each call is far above the limit. A scanner reads its list of valid tokens from the
// Language, which all parsers share, so the test also checks that the lists stay as they were.
func TestScannersAllocateNothingPerCall(t *testing.T) {
	const limit = 40
	// The start, the repeated part and the end of the input, where the repeated sample is not valid.
	inputs := map[string][3]string{
		"dhall":      {"[\n", "  {- a -} \"b${c}\",\n", "  \"d\"\n]\n"},
		"doxygen":    {"/**\n", " * @param a the value\n", " */\n"},
		"fsharp":     {"module A\n\n", "let f x =\n    let y = x\n    y + 1\n\n", ""},
		"haskell":    {"module Main where\n", "f x = do\n  let y = x\n  print (y + 1)\n", ""},
		"jsdoc":      {"/**\n", " * @param {string} a the value\n", " */\n"},
		"nix":        {"[\n", "''a ${b} c''\n", "]\n"},
		"php":        {"<?php\n$a = <<<X\nb {$c} d\nX;\n", "$a = f(\"b {$c}\");\n", ""},
		"purescript": {"module Main where\n\n", "f x = do\n  y <- g x\n  pure y\n\n", ""},
		"ron":        {"[\n", "  (a: \"b\", c: 1.5),\n", "]\n"},
		"xml":        {"<a>\n", "<b c=\"d\">e<!-- f --><g/></b>\n", "</a>\n"},
	}
	measured := 0
	for _, entry := range AllLanguages() {
		lang := entry.Language()
		if lang == nil || lang.ExternalScanner == nil {
			continue
		}
		in, ok := inputs[entry.Name]
		if !ok {
			in[1] = ParseSmokeSample(entry.Name) + "\n"
		}
		source := []byte(in[0] + strings.Repeat(in[1], 8192/len(in[1])+1) + in[2])
		parser := gotreesitter.NewParser(lang)
		var rows [][]bool
		for _, row := range lang.ExternalLexStates {
			rows = append(rows, slices.Clone(row))
		}
		valid := true
		parse := func() {
			tree, err := parser.Parse(source)
			if err != nil {
				t.Fatalf("%s: %v", entry.Name, err)
			}
			valid = valid && !tree.RootNode().HasError()
			tree.Release()
		}
		parse()
		if !valid { // recovery allocates for reasons of its own
			t.Errorf("%s: the input has errors, so its scanner is not measured", entry.Name)
			continue
		}
		measured++
		if got := testing.AllocsPerRun(5, parse); got > limit {
			t.Errorf("%s: a parse of %d bytes makes %.0f allocations, want at most %d", entry.Name, len(source), got, limit)
		}
		if !slices.EqualFunc(rows, lang.ExternalLexStates, slices.Equal[[]bool]) {
			t.Errorf("%s: the scanner wrote into the lists of valid tokens of its Language", entry.Name)
		}
	}
	if measured < 118 {
		t.Errorf("measured %d scanners, want at least the 118 of the shipped grammars", measured)
	}
}
