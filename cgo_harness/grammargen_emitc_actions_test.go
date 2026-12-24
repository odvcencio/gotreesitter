//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

func TestEmitCConflictActionsPinned(t *testing.T) {
	g := grammargen.NewGrammar("expr_test")
	g.Define("e", grammargen.Choice(
		grammargen.Seq(grammargen.Sym("e"), grammargen.Str("+"), grammargen.Sym("e")),
		grammargen.Sym("id"),
	))
	g.Define("id", grammargen.Pat(`[a-z]+`))
	g.SetExtras(grammargen.Pat(`\s`))
	g.SetConflicts([]string{"e"})
	lang, err := grammargen.GenerateLanguageForC(g)
	if err != nil {
		t.Fatalf("GenerateLanguageForC: %v", err)
	}
	// Put a real conflict group shift-first (the defect ordering), as a
	// caller-supplied language might arrive.
	flipped := false
	f := langtables.Fields(lang)
	for gi := range f.ParseActions {
		acts := f.ParseActions[gi].Actions
		hasShift, hasReduce := false, false
		for _, a := range acts {
			if a.Type == engine.ParseActionShift && !a.Repetition {
				hasShift = true
			}
			if a.Type == engine.ParseActionReduce {
				hasReduce = true
			}
		}
		if hasShift && hasReduce && len(acts) > 1 {
			// Move first terminating shift to front.
			out := []engine.ParseAction{}
			for _, a := range acts {
				if a.Type == engine.ParseActionShift && !a.Repetition {
					out = append([]engine.ParseAction{a}, out...)
				} else {
					out = append(out, a)
				}
			}
			f.ParseActions[gi].Actions = out
			flipped = true
			t.Logf("flipped group %d to shift-first: %v", gi, out)
			break
		}
	}
	if !flipped {
		t.Fatal("fixture lost its shift/reduce conflict group; choose another grammar")
	}
	code, err := grammargen.EmitC("expr_test", langtables.New(f))
	if err != nil {
		t.Fatalf("EmitC: %v", err)
	}
	main := emitcWalkerNamedMainCFor("tree_sitter_expr_test")
	artifact := emitcOracleCompile(t, code, main, nil, false)
	cases := []struct{ input, want string }{
		{"a+b", "(e (e (id)) (e (id)))"},
		// Reduction-explored (left-associative) tree: requires reducing
		// e+e before shifting the second +. Shift-first C gives right assoc.
		{"a+b+c", "(e (e (e (id)) (e (id))) (e (id)))"},
	}
	for _, tc := range cases {
		out := emitcOracleRun(t, artifact, emitcWriteInput(t, tc.input))
		t.Logf("%q -> %s", tc.input, out)
		if !strings.Contains(out, tc.want) {
			t.Errorf("input %q: got %s want %s", tc.input, out, tc.want)
		}
		if !strings.Contains(out, "has_error=0") {
			t.Errorf("input %q has error: %s", tc.input, out)
		}
	}
}
