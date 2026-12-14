package grammargen

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestPrecedenceImportPreservesTypedLevels(t *testing.T) {
	jsSource := []byte(`
module.exports = grammar({
  name: 'prec_import_test',
  precedences: $ => [
    [$.update, $.logical, 'high_prec'],
    ['low_prec', $.assign],
    [$.only_symbol],
  ],
  rules: {
    source_file: $ => prec.left('high_prec', $.x),
    other: $ => prec.right('low_prec', $.x),
    x: $ => 'x',
  },
});
`)
	wantLevels := [][]PrecEntry{
		{{IsSymbol: true, Name: "update"}, {IsSymbol: true, Name: "logical"}, {Name: "high_prec"}},
		{{Name: "low_prec"}, {IsSymbol: true, Name: "assign"}},
		{{IsSymbol: true, Name: "only_symbol"}},
	}

	g, err := ImportGrammarJS(jsSource)
	if err != nil {
		t.Fatalf("ImportGrammarJS: %v", err)
	}
	if !reflect.DeepEqual(g.Precedences, wantLevels) {
		t.Fatalf("JS Precedences = %#v, want %#v", g.Precedences, wantLevels)
	}

	// STRING entries derive numeric ranks in declaration order across the
	// table (high_prec first, low_prec second); the name spelling is kept
	// on the rule node so export can reconstruct the declaration.
	rule := g.Rules["source_file"]
	if rule == nil || rule.Kind != RulePrecLeft || rule.Value != "high_prec" || rule.Prec != 1 {
		t.Fatalf("source_file = %#v, want PrecLeft named high_prec with numeric prec 1", rule)
	}
	other := g.Rules["other"]
	if other == nil || other.Kind != RulePrecRight || other.Value != "low_prec" || other.Prec != 0 {
		t.Fatalf("other = %#v, want PrecRight named low_prec with numeric prec 0", other)
	}

	jsonSource := []byte(`{"name":"prec_import_test","precedences":[
		[{"type":"SYMBOL","name":"update"},{"type":"SYMBOL","name":"logical"},{"type":"STRING","value":"high_prec"}],
		[{"type":"STRING","value":"low_prec"},{"type":"SYMBOL","name":"assign"}],
		[{"type":"SYMBOL","name":"only_symbol"}]
	],"rules":{"source_file":{"type":"PREC_LEFT","value":"high_prec","content":{"type":"SYMBOL","name":"x"}},"other":{"type":"PREC_RIGHT","value":"low_prec","content":{"type":"SYMBOL","name":"x"}},"x":{"type":"STRING","value":"x"}}}`)
	jg, err := ImportGrammarJSON(jsonSource)
	if err != nil {
		t.Fatalf("ImportGrammarJSON: %v", err)
	}
	if !reflect.DeepEqual(jg.Precedences, wantLevels) {
		t.Fatalf("JSON Precedences = %#v, want %#v", jg.Precedences, wantLevels)
	}
	if !reflect.DeepEqual(g.Precedences, jg.Precedences) {
		t.Fatalf("JS and JSON precedences differ: JS %#v, JSON %#v", g.Precedences, jg.Precedences)
	}
	if !reflect.DeepEqual(rule, jg.Rules["source_file"]) {
		t.Fatalf("JS source_file rule %#v != JSON rule %#v", rule, jg.Rules["source_file"])
	}

	// The normalized resolver sees update outranking logical within their
	// shared level.
	table := buildPrecOrderTable(g.Precedences, buildNamedPrecMapFromLevels(g.Precedences))
	if table == nil {
		t.Fatal("buildPrecOrderTable = nil, want a table for symbol precedences")
	}
	if got := table.resolveSymbolVsSymbol("update", "logical"); got != 1 {
		t.Fatalf("resolveSymbolVsSymbol(update, logical) = %d, want 1", got)
	}

	// Repeated STRING names keep the highest (first) numeric rank.
	t.Run("repeated names", func(t *testing.T) {
		src := []byte(`
module.exports = grammar({
  name: 'prec_repeat_test',
  precedences: $ => [['dup', 'other_prec'], ['dup']],
  rules: {
    source_file: $ => prec.left('dup', $.x),
    x: $ => 'x',
  },
});
`)
		g, err := ImportGrammarJS(src)
		if err != nil {
			t.Fatalf("ImportGrammarJS: %v", err)
		}
		want := [][]PrecEntry{{{Name: "dup"}, {Name: "other_prec"}}, {{Name: "dup"}}}
		if !reflect.DeepEqual(g.Precedences, want) {
			t.Fatalf("Precedences = %#v, want %#v", g.Precedences, want)
		}
		if rule := g.Rules["source_file"]; rule == nil || rule.Value != "dup" || rule.Prec != 2 {
			t.Fatalf("source_file = %#v, want named dup with highest numeric prec 2", rule)
		}
	})

	// Malformed JSON precedence data fails with context instead of being
	// silently dropped.
	for _, tc := range []struct {
		name        string
		precedences string
		wantSub     string
	}{
		{"level not array", `"oops"`, "level 0"},
		{"entry not object", `["name"]`, "entry 0"},
		{"string missing value", `[{"type":"STRING"}]`, "missing value"},
		{"symbol missing name", `[{"type":"SYMBOL"}]`, "missing name"},
		{"unsupported entry type", `[{"type":"NUMBER","value":"1"}]`, "unsupported"},
	} {
		t.Run("json/"+tc.name, func(t *testing.T) {
			src := `{"name":"prec_bad_test","precedences":[` + tc.precedences + `],"rules":{"source_file":{"type":"STRING","value":"x"}}}`
			if _, err := ImportGrammarJSON([]byte(src)); err == nil {
				t.Fatalf("ImportGrammarJSON with %s = nil error, want a precedences error", tc.name)
			} else if !strings.Contains(err.Error(), "precedences") || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want it to mention precedences and %q", err.Error(), tc.wantSub)
			}
		})
	}

	// Malformed JavaScript precedence declarations fail with context.
	for _, tc := range []struct {
		name        string
		precedences string
	}{
		{"not an array", `$ => 'name'`},
		{"group not array", `$ => ['name']`},
		{"numeric entry", `$ => [[42]]`},
		{"identifier entry", `$ => [[someName]]`},
		{"call entry", `$ => [[makeName('x')]]`},
	} {
		t.Run("js/"+tc.name, func(t *testing.T) {
			src := []byte(`
module.exports = grammar({
  name: 'prec_bad_js_test',
  precedences: ` + tc.precedences + `,
  rules: { source_file: $ => 'x' },
});
`)
			if _, err := ImportGrammarJS(src); err == nil {
				t.Fatalf("ImportGrammarJS with %s precedences = nil error, want an error", tc.name)
			} else if !strings.Contains(err.Error(), "precedences") {
				t.Fatalf("error = %q, want it to mention precedences", err.Error())
			}
		})
	}

	// An empty precedence name '' is accepted by the tree-sitter CLI, in
	// both the precedences table and prec('', ...), but both importers
	// reject it: the precedence order pass cannot represent an empty
	// name, so accepting it would silently compile as "no precedence".
	// (A grammar.json STRING entry with no value field at all remains an
	// error; see "string missing value" above.)
	t.Run("empty string name js", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			src  []byte
		}{
			{"precedences list", []byte(`
module.exports = grammar({
  name: 'prec_empty_js_test',
  precedences: $ => [['', 'a']],
  rules: {
    source_file: $ => 'x',
  },
});
`)},
			{"prec call", []byte(`
module.exports = grammar({
  name: 'prec_empty_js_test',
  rules: {
    source_file: $ => prec('', $.x),
    x: $ => 'x',
  },
});
`)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := ImportGrammarJS(tc.src)
				if err == nil {
					t.Fatalf("ImportGrammarJS with empty precedence name in %s = nil error, want a rejection", tc.name)
				}
				if !strings.Contains(err.Error(), "empty precedence name") || !strings.Contains(err.Error(), "not supported") {
					t.Fatalf("error = %q, want an empty precedence name 'not supported' rejection", err.Error())
				}
			})
		}
	})

	t.Run("empty string name json", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			src  string
		}{
			{"precedences list", `{"name":"prec_empty_json_test","precedences":[[{"type":"STRING","value":""},{"type":"STRING","value":"a"}]],"rules":{"source_file":{"type":"STRING","value":"x"}}}`},
			{"prec call", `{"name":"prec_empty_json_test","rules":{"source_file":{"type":"PREC","value":"","content":{"type":"SYMBOL","name":"x"}},"x":{"type":"STRING","value":"x"}}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := ImportGrammarJSON([]byte(tc.src))
				if err == nil {
					t.Fatalf("ImportGrammarJSON with empty precedence name in %s = nil error, want a rejection", tc.name)
				}
				if !strings.Contains(err.Error(), "empty precedence name") || !strings.Contains(err.Error(), "not supported") {
					t.Fatalf("error = %q, want an empty precedence name 'not supported' rejection", err.Error())
				}
			})
		}
	})
}

// TestImportGrammarJSExtrasExpansionBudgetReset pins that the per-rule
// expansion work counter is reset before a top-level list such as extras:
// the last rule below uses 14 doubling levels (98,300 visits, just under
// the 100,000 per-rule budget), so the 9-level extras that follow would
// exceed the budget if the count carried over, but import on their own.
func TestImportGrammarJSExtrasExpansionBudgetReset(t *testing.T) {
	var b strings.Builder
	b.WriteString("module.exports = grammar({\n  name: 'prec_budget_reset_test',\n  rules: {\n    source_file: $ => {\n      const a0 = 'x';\n")
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(&b, "      const a%d = seq(a%d, a%d);\n", i, i-1, i-1)
	}
	b.WriteString("      return a14;\n    },\n  },\n  extras: $ => {\n    const b0 = 'y';\n")
	for i := 1; i <= 9; i++ {
		fmt.Fprintf(&b, "    const b%d = seq(b%d, b%d);\n", i, i-1, i-1)
	}
	b.WriteString("    return [b9];\n  },\n});\n")

	g, err := ImportGrammarJS([]byte(b.String()))
	if err != nil {
		t.Fatalf("ImportGrammarJS: %v", err)
	}
	if len(g.Extras) != 1 {
		t.Fatalf("len(Extras) = %d, want 1", len(g.Extras))
	}
}
