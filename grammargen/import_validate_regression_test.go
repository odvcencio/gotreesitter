package grammargen

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func TestValidate_ExtrasUndefinedSymbol(t *testing.T) {
	g := NewGrammar("extras_undefined_test")
	g.Define("source_file", Str("x"))
	g.Extras = []*Rule{Sym("missing_extra_rule")}

	warnings := Validate(g)
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "missing_extra_rule") && strings.Contains(w, "undefined") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Validate() = %v, want a warning about undefined symbol %q from extras", warnings, "missing_extra_rule")
	}
}

func TestImportGrammarJS_MethodRuleLocalConsts(t *testing.T) {
	methodSource := []byte(`
module.exports = grammar({
  name: 'method_const_test',
  rules: {
    source_file($) {
      const op = choice('+', '-');
      return seq($.a, op, $.b);
    },
    a: $ => 'a',
    b: $ => 'b',
  },
});
`)
	arrowSource := []byte(`
module.exports = grammar({
  name: 'method_const_test',
  rules: {
    source_file: $ => {
      const op = choice('+', '-');
      return seq($.a, op, $.b);
    },
    a: $ => 'a',
    b: $ => 'b',
  },
});
`)

	for name, source := range map[string][]byte{"method": methodSource, "arrow": arrowSource} {
		g, err := ImportGrammarJS(source)
		if err != nil {
			t.Fatalf("%s: ImportGrammarJS: %v", name, err)
		}
		rule := g.Rules["source_file"]
		if rule == nil || rule.Kind != RuleSeq || len(rule.Children) != 3 {
			t.Fatalf("%s: source_file = %#v, want seq of 3 children", name, rule)
		}
		op := rule.Children[1]
		if op.Kind == RuleSymbol && op.Value == "op" {
			t.Fatalf("%s: local const op was not expanded, got Sym(%q)", name, op.Value)
		}
		if op.Kind != RuleChoice || len(op.Children) != 2 {
			t.Fatalf("%s: op = %#v, want choice of 2 children", name, op)
		}
		if op.Children[0].Kind != RuleString || op.Children[0].Value != "+" ||
			op.Children[1].Kind != RuleString || op.Children[1].Value != "-" {
			t.Fatalf("%s: op children = %#v, want Str(%q), Str(%q)", name, op.Children, "+", "-")
		}
	}
}

func TestImportGrammarJS_TemplateStringPlain(t *testing.T) {
	source := []byte("module.exports = grammar({\n  name: 'template_plain_test',\n  rules: {\n    source_file: $ => `a.b`,\n  },\n});\n")
	g, err := ImportGrammarJS(source)
	if err != nil {
		t.Fatalf("ImportGrammarJS: %v", err)
	}
	rule := g.Rules["source_file"]
	if rule == nil || rule.Kind != RuleString || rule.Value != "a.b" {
		t.Fatalf("source_file = %#v, want Str(%q)", rule, "a.b")
	}
}

func TestImportGrammarJS_TemplateStringSubstitutionError(t *testing.T) {
	source := []byte("module.exports = grammar({\n  name: 'template_subst_test',\n  rules: {\n    source_file: $ => `a${x}`,\n  },\n});\n")
	_, err := ImportGrammarJS(source)
	if err == nil {
		t.Fatal("ImportGrammarJS with template substitution = nil error, want an error naming the rule")
	}
	if !strings.Contains(err.Error(), "source_file") {
		t.Fatalf("error = %q, want it to name rule %q", err.Error(), "source_file")
	}
	if !strings.Contains(err.Error(), "template") {
		t.Fatalf("error = %q, want it to mention a template string", err.Error())
	}
}

func TestMakeCaseInsensitivePattern_MixedRangeZtoA(t *testing.T) {
	got := makeCaseInsensitivePattern("[Z-a]")
	if want := "[Z-azA]"; got != want {
		t.Fatalf("makeCaseInsensitivePattern(%q) = %q, want %q", "[Z-a]", got, want)
	}
	node, err := parseRegex(got)
	if err != nil {
		t.Fatalf("parseRegex(%q) failed: %v", got, err)
	}
	for _, r := range []rune{'z', 'Z', 'a', 'A', '[', '\\', ']', '^', '_', '`'} {
		if !classContainsRune(t, node, r) {
			t.Errorf("pattern %q must match %q, but it did not", got, string(r))
		}
	}
	for _, r := range []rune{'B', 'b', 'Y', 'y'} {
		if classContainsRune(t, node, r) {
			t.Errorf("pattern %q must not match %q, but it did", got, string(r))
		}
	}

	if got := makeCaseInsensitivePattern("[A-z]"); got != "[A-z]" {
		t.Fatalf("makeCaseInsensitivePattern(%q) = %q, want %q (unchanged)", "[A-z]", got, "[A-z]")
	}
}

func TestParseGrammarFile_WordingNotWordDirective(t *testing.T) {
	src := "grammar wording_test\nwording = x\nrule source_file = \"x\"\n"
	g, err := ParseGrammarFile(src)
	if err == nil {
		t.Fatalf("ParseGrammarFile(%q) = grammar %v with Word=%q, want an error (wording is not the word directive)", src, g, g.Word)
	}
	if g != nil && g.Word == "ing = x" {
		t.Fatalf("Word = %q, want wording not treated as the word directive", g.Word)
	}

	// Positive control: the real directive still works.
	g, err = ParseGrammarFile("grammar word_test\nword = my_word\nrule source_file = \"x\"\n")
	if err != nil {
		t.Fatalf("ParseGrammarFile(word directive): %v", err)
	}
	if g.Word != "my_word" {
		t.Fatalf("Word = %q, want %q", g.Word, "my_word")
	}
}

func TestParseGrammarFile_UnbalancedBracketList(t *testing.T) {
	for _, src := range []string{
		"grammar extras_test\nextras = [a\nrule source_file = \"x\"\n",
		"grammar supertypes_test\nsupertypes = [a\nrule source_file = \"x\"\n",
	} {
		if _, err := ParseGrammarFile(src); err == nil {
			t.Fatalf("ParseGrammarFile(%q) = nil error, want an error for an unbalanced bracket list", src)
		}
	}

	g, err := ParseGrammarFile("grammar extras_ok_test\nextras = [a]\nrule source_file = \"x\"\n")
	if err != nil {
		t.Fatalf("ParseGrammarFile(balanced extras): %v", err)
	}
	if len(g.Extras) != 1 {
		t.Fatalf("len(Extras) = %d, want 1", len(g.Extras))
	}
}

func TestParseGrammarFile_FieldInnerQuote(t *testing.T) {
	if _, err := ParseGrammarFile("grammar field_bad_test\nrule source_file = field(\"one\" \"two\", x)\n"); err == nil {
		t.Fatal("ParseGrammarFile(field with inner quote) = nil error, want an error")
	}

	g, err := ParseGrammarFile("grammar field_ok_test\nrule source_file = field(\"name\", x)\n")
	if err != nil {
		t.Fatalf("ParseGrammarFile(field ok): %v", err)
	}
	rule := g.Rules["source_file"]
	if rule == nil || rule.Kind != RuleField || rule.Value != "name" {
		t.Fatalf("source_file = %#v, want field %q", rule, "name")
	}
}

func TestEmitEffectiveFields_ChildIndex256Rejected(t *testing.T) {
	ng := &NormalizedGrammar{
		GrammarName: "lane6_effective_test",
		FieldNames:  []string{"", "name"},
		effectiveInfos: []effectiveProductionInfo{
			{},
			{Fields: []effectiveField{{Name: "name", Child: 256}}},
		},
	}
	lang := &gotreesitter.Language{}
	err := ng.emitEffectiveFields(lang)
	if err == nil {
		t.Fatal("emitEffectiveFields with child index 256 = nil error, want rejection")
	}
	if !strings.Contains(err.Error(), "256") || !strings.Contains(err.Error(), "child index") {
		t.Fatalf("error = %q, want it to report child index 256 via checkFieldChildIndex", err.Error())
	}
}

// --- A7-28: JavaScript lexical environments after helper calls ---

func TestImportGrammarJSHelperLexicalScope(t *testing.T) {
	cases := []struct {
		name      string
		source    []byte
		rule      string
		want      *Rule
		wantOther *Rule
	}{
		{
			name: "block arrow helper shadows caller const",
			source: []byte(`
const h = () => { const x = 'b'; return x; };
module.exports = grammar({
  name: 'lexical_scope_test',
  rules: {
    source_file: $ => { const x = 'a'; return seq(h(), x); },
    other: $ => x,
  },
});
`),
			rule:      "source_file",
			want:      Seq(Str("b"), Str("a")),
			wantOther: Sym("x"),
		},
		{
			name: "function helper shadows caller const",
			source: []byte(`
function h() { const x = 'b'; return x; }
module.exports = grammar({
  name: 'lexical_scope_test',
  rules: {
    source_file: $ => { const x = 'a'; return seq(h(), x); },
  },
});
`),
			rule: "source_file",
			want: Seq(Str("b"), Str("a")),
		},
		{
			name: "helper does not capture caller local",
			source: []byte(`
const h = () => x;
module.exports = grammar({
  name: 'lexical_scope_test',
  rules: {
    source_file: $ => { const x = 'a'; return seq(h(), x); },
  },
});
`),
			rule: "source_file",
			want: Seq(Sym("x"), Str("a")),
		},
		{
			name: "arguments evaluated in caller frame",
			source: []byte(`
const h = (x) => x;
const id = (v) => v;
module.exports = grammar({
  name: 'lexical_scope_test',
  rules: {
    source_file: $ => { const x = 'a'; return seq(h('b'), id(id(x)), x); },
  },
});
`),
			rule: "source_file",
			want: Seq(Str("b"), Str("a"), Str("a")),
		},
		{
			name: "nested helpers restore each frame",
			source: []byte(`
const inner = () => { const x = 'c'; return x; };
const outer = () => { const x = 'b'; return seq(inner(), x); };
module.exports = grammar({
  name: 'lexical_scope_test',
  rules: {
    source_file: $ => { const x = 'a'; return seq(outer(), x); },
  },
});
`),
			rule: "source_file",
			want: Seq(Seq(Str("c"), Str("b")), Str("a")),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := ImportGrammarJS(tc.source)
			if err != nil {
				t.Fatalf("ImportGrammarJS: %v", err)
			}
			got := g.Rules[tc.rule]
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("%s = %#v, want %#v", tc.rule, got, tc.want)
			}
			if tc.wantOther != nil {
				other := g.Rules["other"]
				if !reflect.DeepEqual(other, tc.wantOther) {
					t.Fatalf("other = %#v, want %#v (independent following rule)", other, tc.wantOther)
				}
			}
		})
	}

	t.Run("mapped helper does not leak locals", func(t *testing.T) {
		source := []byte(`
const KEYS = ['one'];
const h = ($, key) => { const leaked = 'q'; return $[` + "`item_${key}`" + `]; };
module.exports = grammar({
  name: 'map_scope_test',
  externals: $ => [...KEYS.map(key => h($, key))],
  rules: {
    source_file: $ => leaked,
    item_one: $ => 'o',
  },
});
`)
		g, err := ImportGrammarJS(source)
		if err != nil {
			t.Fatalf("ImportGrammarJS: %v", err)
		}
		if got := g.Rules["source_file"]; !reflect.DeepEqual(got, Sym("leaked")) {
			t.Fatalf("source_file = %#v, want Sym(%q), not the mapped helper's local", got, "leaked")
		}
		if len(g.Externals) != 1 || !reflect.DeepEqual(g.Externals[0], Sym("item_one")) {
			t.Fatalf("externals = %#v, want [Sym(item_one)]", g.Externals)
		}
	})

	t.Run("block-bodied grammar keys do not leak locals", func(t *testing.T) {
		// Each grammar key below is a block-bodied arrow that binds a local
		// named ws. The first rule references ws as a rule symbol; if the
		// key's locals leak into the rule environment, ws resolves to the
		// local pattern/string instead of Sym("ws").
		keySnippets := []struct {
			name    string
			snippet string
		}{
			{"extras", `extras: $ => { const ws = /\s/; return [ws]; },`},
			{"externals", `externals: $ => { const ws = /\s/; return [ws]; },`},
			{"conflicts", `conflicts: $ => { const ws = 'polluted'; return [[$.a, $.b]]; },`},
			{"inline", `inline: $ => { const ws = 'polluted'; return ['_ws_inline']; },`},
			{"word", `word: $ => { const ws = 'polluted'; return $.identifier; },`},
			{"supertypes", `supertypes: $ => { const ws = 'polluted'; return ['_ws_super']; },`},
			{"precedences", `precedences: $ => { const ws = 'polluted'; return [['high']]; },`},
		}
		for _, ks := range keySnippets {
			t.Run(ks.name, func(t *testing.T) {
				source := []byte(`
module.exports = grammar({
  name: 'key_scope_test',
  ` + ks.snippet + `
  rules: {
    source_file: $ => ws,
  },
});
`)
				g, err := ImportGrammarJS(source)
				if err != nil {
					t.Fatalf("ImportGrammarJS: %v", err)
				}
				if got := g.Rules["source_file"]; !reflect.DeepEqual(got, Sym("ws")) {
					t.Fatalf("source_file = %#v, want Sym(%q), not the %s arrow's local", got, "ws", ks.name)
				}
				if ks.name == "extras" {
					if len(g.Extras) != 1 || !reflect.DeepEqual(g.Extras[0], Pat(`\s`)) {
						t.Fatalf("extras = %#v, want [Pat(%q)] (the arrow's own local must still resolve inside it)", g.Extras, `\s`)
					}
				}
				if ks.name == "precedences" {
					want := [][]PrecEntry{{{Name: "high"}}}
					if !reflect.DeepEqual(g.Precedences, want) {
						t.Fatalf("Precedences = %#v, want %#v", g.Precedences, want)
					}
				}
			})
		}
	})

	t.Run("helper error is contextual", func(t *testing.T) {
		source := []byte(`
const h = () => { const x = 'b'; return nosuchfn(x); };
module.exports = grammar({
  name: 'lexical_error_test',
  rules: {
    source_file: $ => { const x = 'a'; return seq(h(), x); },
  },
});
`)
		_, err := ImportGrammarJS(source)
		if err == nil {
			t.Fatal("ImportGrammarJS with failing helper = nil error, want an error")
		}
		if !strings.Contains(err.Error(), "source_file") {
			t.Fatalf("error = %q, want it to name rule source_file", err.Error())
		}
	})
}

// TestResolveMapSymbolRestoresEnvFrame pins the frame restore inside
// resolveMapSymbol directly: through ImportGrammarJS the only caller is
// resolveSpreadMapSymbols, whose own restore masks a missing restore in
// resolveMapSymbol, so a black-box import cannot tell the two apart.
func TestResolveMapSymbolRestoresEnvFrame(t *testing.T) {
	if jsGrammarProvider == nil {
		t.Fatal("jsGrammarProvider is nil; test binary must register the JavaScript grammar")
	}
	lang := jsGrammarProvider()
	source := []byte("const probe = 'mine';\n" +
		"const h = ($, key) => { const marker = 'polluted'; return $[`_ext_${key}`]; };\n" +
		"const call = h($, 'one');\n" +
		"module.exports = grammar({ name: 'map_frame_test', rules: { source_file: $ => 'x' } });\n")
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse source: %v", err)
	}
	root := tree.RootNode()
	imp := &jsImporter{source: source, lang: lang}
	imp.collectArrowConstHelpers(root)

	var mineNode, callNode *gotreesitter.Node
	var walk func(n *gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if n == nil {
			return
		}
		text := imp.nodeText(n)
		if imp.nodeType(n) == "string" && text == "'mine'" {
			mineNode = n
		}
		if imp.nodeType(n) == "call_expression" && text == "h($, 'one')" {
			callNode = n
		}
		for i := 0; i < int(n.ChildCount()); i++ {
			walk(n.Child(i))
		}
	}
	walk(root)
	if mineNode == nil || callNode == nil {
		t.Fatalf("test source nodes not found: mineNode=%v callNode=%v", mineNode, callNode)
	}

	imp.localConsts = map[string]*gotreesitter.Node{"marker": mineNode}
	rule, err := imp.resolveMapSymbol(callNode, map[string]string{})
	if err != nil {
		t.Fatalf("resolveMapSymbol: %v", err)
	}
	if !reflect.DeepEqual(rule, Sym("_ext_one")) {
		t.Fatalf("resolveMapSymbol = %#v, want Sym(%q)", rule, "_ext_one")
	}
	if got := imp.localConsts["marker"]; got != mineNode {
		gotText := "<nil>"
		if got != nil {
			gotText = imp.nodeText(got)
		}
		t.Fatalf("localConsts[marker] after resolveMapSymbol = %s, want the caller's 'mine' node restored", gotText)
	}
}

// --- A7-02: bounded JavaScript helper expansion ---

const a702ExpansionCaseEnv = "GOTREESITTER_A7_L2_EXPANSION_CASE"

func a702CaseSource(caseName string) []byte {
	switch caseName {
	case "direct":
		return []byte(`
const loop = x => loop(x);
module.exports = grammar({
  name: 'a702_direct',
  rules: { source_file: $ => loop('x') },
});
`)
	case "mutual":
		return []byte(`
function a(x) { return b(x); }
function b(x) { return a(x); }
module.exports = grammar({
  name: 'a702_mutual',
  rules: { source_file: $ => a('x') },
});
`)
	case "cyclic_const":
		return []byte(`
module.exports = grammar({
  name: 'a702_cyclic_const',
  rules: {
    source_file: $ => { const a = b; const b = a; return a; },
  },
});
`)
	case "mapped_recursive":
		return []byte(`
const KEYS = ['one'];
const m = ($, key) => m($, key);
module.exports = grammar({
  name: 'a702_mapped',
  externals: $ => [...KEYS.map(key => m($, key))],
  rules: { source_file: $ => 'x' },
});
`)
	case "budget":
		var b strings.Builder
		b.WriteString("module.exports = grammar({\n  name: 'a702_budget',\n  rules: {\n    source_file: $ => {\n      const a0 = 'x';\n")
		for i := 1; i <= 18; i++ {
			fmt.Fprintf(&b, "      const a%d = seq(a%d, a%d);\n", i, i-1, i-1)
		}
		b.WriteString("      return a18;\n    },\n  },\n});\n")
		return []byte(b.String())
	}
	return nil
}

func TestImportGrammarJSRejectsRecursiveExpansion(t *testing.T) {
	if caseName := os.Getenv(a702ExpansionCaseEnv); caseName != "" {
		debug.SetMaxStack(32 << 20)
		source := a702CaseSource(caseName)
		if source == nil {
			fmt.Printf("A7-02 UNKNOWN_CASE %s\n", caseName)
			os.Exit(2)
		}
		_, err := ImportGrammarJS(source)
		if err == nil {
			fmt.Printf("A7-02 UNEXPECTED_SUCCESS case=%s\n", caseName)
			os.Exit(2)
		}
		msg := err.Error()
		// Pin the exact guard each case must hit, so the cycle check, the
		// depth limit and the work budget cannot cover for one another.
		wantSub := "recursive expansion"
		if caseName == "budget" {
			wantSub = "expansion work budget exceeded (limit 100000 visits)"
		}
		if !strings.Contains(msg, wantSub) {
			fmt.Printf("A7-02 WRONG_ERROR case=%s err=%s\n", caseName, msg)
			os.Exit(3)
		}
		fmt.Printf("A7-02 IMPORT_ERROR case=%s err=%s\n", caseName, msg)
		os.Exit(0)
	}

	t.Run("finite nested and sibling calls", func(t *testing.T) {
		source := []byte(`
const id = x => x;
function twice(x) { return seq(x, x); }
module.exports = grammar({
  name: 'a702_finite',
  rules: {
    source_file: $ => seq(id(id('x')), id('y'), twice(id('z'))),
  },
});
`)
		g, err := ImportGrammarJS(source)
		if err != nil {
			t.Fatalf("ImportGrammarJS: %v", err)
		}
		want := Seq(Str("x"), Str("y"), Seq(Str("z"), Str("z")))
		if got := g.Rules["source_file"]; !reflect.DeepEqual(got, want) {
			t.Fatalf("source_file = %#v, want %#v", got, want)
		}
	})

	t.Run("repeated sibling local const", func(t *testing.T) {
		source := []byte(`
module.exports = grammar({
  name: 'a702_sibling_local',
  rules: {
    source_file: $ => { const op = '+'; return seq(op, op); },
  },
});
`)
		g, err := ImportGrammarJS(source)
		if err != nil {
			t.Fatalf("ImportGrammarJS: %v", err)
		}
		want := Seq(Str("+"), Str("+"))
		if got := g.Rules["source_file"]; !reflect.DeepEqual(got, want) {
			t.Fatalf("source_file = %#v, want %#v", got, want)
		}
	})

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	for _, caseName := range []string{"direct", "mutual", "cyclic_const", "mapped_recursive", "budget"} {
		t.Run("child/"+caseName, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestImportGrammarJSRejectsRecursiveExpansion$", "-test.v")
			cmd.Env = append(os.Environ(), a702ExpansionCaseEnv+"="+caseName)
			out, runErr := cmd.CombinedOutput()
			text := string(out)
			if ctx.Err() != nil {
				t.Fatalf("child case %s timed out: %v\n%s", caseName, ctx.Err(), a702Tail(text, 2048))
			}
			if runErr != nil {
				t.Fatalf("child case %s failed (%v):\n%s", caseName, runErr, a702Tail(text, 2048))
			}
			if !strings.Contains(text, "A7-02 IMPORT_ERROR") {
				t.Fatalf("child case %s output = %q, want an IMPORT_ERROR marker", caseName, a702Tail(text, 2048))
			}
		})
	}
}

func a702Tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
