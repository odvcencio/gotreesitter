package grammargen

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// importJSWithDeadline runs ImportGrammarJS in a goroutine so a regression
// that removes a bound fails by timeout instead of hanging the test binary.
func importJSWithDeadline(t *testing.T, source []byte, timeout time.Duration) (*Grammar, error) {
	t.Helper()
	type outcome struct {
		g   *Grammar
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		g, err := ImportGrammarJS(source)
		ch <- outcome{g, err}
	}()
	select {
	case out := <-ch:
		return out.g, out.err
	case <-time.After(timeout):
		t.Fatalf("ImportGrammarJS did not finish within %s", timeout)
		return nil, nil
	}
}

// doublingLocalsSource builds one rule whose local consts double at each
// level: a0 = 'x', a(i) = seq(a(i-1), a(i-1)). At 14 levels the expansion
// charges 98,300 visits (just under the 100,000 per-rule budget); at 15 it
// exceeds the budget.
func doublingLocalsSource(levels int) []byte {
	var b strings.Builder
	b.WriteString("module.exports = grammar({\n  name: 'a702_budget_boundary',\n  rules: {\n    source_file: $ => {\n      const a0 = 'x';\n")
	for i := 1; i <= levels; i++ {
		fmt.Fprintf(&b, "      const a%d = seq(a%d, a%d);\n", i, i-1, i-1)
	}
	fmt.Fprintf(&b, "      return a%d;\n    },\n  },\n});\n", levels)
	return []byte(b.String())
}

// helperChainSource builds n distinct helper functions h0..h(n-1) where each
// hi calls h(i-1), and a rule that calls the outermost helper. Importing it
// holds n active expansions at the deepest point.
func helperChainSource(n int) []byte {
	var b strings.Builder
	b.WriteString("function h0(x) { return x; }\n")
	for i := 1; i < n; i++ {
		fmt.Fprintf(&b, "function h%d(x) { return h%d(x); }\n", i, i-1)
	}
	fmt.Fprintf(&b, "module.exports = grammar({\n  name: 'a702_depth',\n  rules: { source_file: $ => h%d('x') },\n});\n", n-1)
	return []byte(b.String())
}

func TestImportGrammarJSExpansionDepthLimitBoundary(t *testing.T) {
	t.Run("256 nested helpers import", func(t *testing.T) {
		g, err := importJSWithDeadline(t, helperChainSource(256), 10*time.Second)
		if err != nil {
			t.Fatalf("ImportGrammarJS with 256 nested helpers: %v", err)
		}
		if got := g.Rules["source_file"]; got == nil || got.Kind != RuleString || got.Value != "x" {
			t.Fatalf("source_file = %#v, want Str(%q)", got, "x")
		}
	})
	t.Run("257 nested helpers fail with depth limit", func(t *testing.T) {
		_, err := importJSWithDeadline(t, helperChainSource(257), 10*time.Second)
		if err == nil {
			t.Fatal("ImportGrammarJS with 257 nested helpers = nil error, want depth-limit error")
		}
		if !strings.Contains(err.Error(), "expansion depth limit exceeded") || !strings.Contains(err.Error(), "256") {
			t.Fatalf("error = %q, want expansion depth limit (256) error", err.Error())
		}
		if strings.Contains(err.Error(), "work budget") {
			t.Fatalf("error = %q, must be the depth limit, not the work budget", err.Error())
		}
	})
}

func TestImportGrammarJSExpansionWorkBudgetBoundary(t *testing.T) {
	t.Run("14 doubling levels import", func(t *testing.T) {
		if _, err := importJSWithDeadline(t, doublingLocalsSource(14), 10*time.Second); err != nil {
			t.Fatalf("ImportGrammarJS with 14 doubling levels: %v", err)
		}
	})
	t.Run("15 doubling levels fail with work budget", func(t *testing.T) {
		_, err := importJSWithDeadline(t, doublingLocalsSource(15), 10*time.Second)
		if err == nil {
			t.Fatal("ImportGrammarJS with 15 doubling levels = nil error, want work-budget error")
		}
		if !strings.Contains(err.Error(), "expansion work budget exceeded (limit 100000 visits)") {
			t.Fatalf("error = %q, want per-rule work budget (100000) error", err.Error())
		}
		if strings.Contains(err.Error(), "per-import") || strings.Contains(err.Error(), "depth limit") {
			t.Fatalf("error = %q, must be the per-rule work budget, not the per-import cap or depth limit", err.Error())
		}
	})
}

func TestImportGrammarJSPerImportExpansionWorkCap(t *testing.T) {
	t.Run("many under-budget rules fail with per-import cap", func(t *testing.T) {
		// 60 rules, each a 14-level doubling just under the per-rule budget
		// (~98,300 visits each, ~5.9M total): only the per-import cap can
		// reject this import.
		var b strings.Builder
		b.WriteString("module.exports = grammar({\n  name: 'a702_per_import_cap',\n  rules: {\n")
		for r := 0; r < 60; r++ {
			name := fmt.Sprintf("rule_%d", r)
			if r == 0 {
				name = "source_file"
			}
			b.WriteString("    " + name + ": $ => {\n      const a0 = 'x';\n")
			for i := 1; i <= 14; i++ {
				fmt.Fprintf(&b, "      const a%d = seq(a%d, a%d);\n", i, i-1, i-1)
			}
			b.WriteString("      return a14;\n    },\n")
		}
		b.WriteString("  },\n});\n")
		// This import charges ~5M expansion visits before the per-import
		// cap stops it: about 1.1 s without the race detector (1.14 s
		// measured) but more than 10 s with it (13.2 s in the reviewer's
		// -race probe, where the old 10 s deadline failed). Allow 120 s
		// under -race; the deadline only separates "stopped by the cap"
		// from "ran away", and the assertions below still require the
		// per-import cap error.
		deadline := 10 * time.Second
		if raceEnabled {
			deadline = 120 * time.Second
		}
		_, err := importJSWithDeadline(t, []byte(b.String()), deadline)
		if err == nil {
			t.Fatal("ImportGrammarJS with 60 under-budget rules = nil error, want per-import cap error")
		}
		if !strings.Contains(err.Error(), "per-import") || !strings.Contains(err.Error(), "5000000") {
			t.Fatalf("error = %q, want per-import cap (5000000) error", err.Error())
		}
	})
	t.Run("1000 small rules import", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("const id = x => x;\nmodule.exports = grammar({\n  name: 'a702_small_rules',\n  rules: {\n")
		for r := 0; r < 1000; r++ {
			name := fmt.Sprintf("rule_%d", r)
			if r == 0 {
				name = "source_file"
			}
			fmt.Fprintf(&b, "    %s: $ => id('x'),\n", name)
		}
		b.WriteString("  },\n});\n")
		g, err := importJSWithDeadline(t, []byte(b.String()), 10*time.Second)
		if err != nil {
			t.Fatalf("ImportGrammarJS with 1000 small rules: %v", err)
		}
		if len(g.Rules) != 1000 {
			t.Fatalf("len(Rules) = %d, want 1000", len(g.Rules))
		}
	})
}
