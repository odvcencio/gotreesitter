package grammargen

import (
	"strings"
	"testing"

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
