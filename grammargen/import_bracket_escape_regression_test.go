package grammargen

import (
	"fmt"
	"testing"
)

func TestImportGrammarJSON_CaseInsensitiveMixedRangeBeforeHyphen(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		match   []rune
	}{
		{`[Z-a-0]`, []rune{'-', '0', 'z', 'Z', 'a', 'A', '_'}},
		{`[-Z-a]`, []rune{'-', 'z', 'Z', 'a', 'A', '_'}},
		{`[Z-a-]`, []rune{'-', 'z', 'Z', 'a', 'A', '_'}},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			src := fmt.Sprintf(`{"name":"ci_hyphen_test","rules":{"source_file":{"type":"PATTERN","value":%q,"flags":"i"}}}`, tc.pattern)
			g, err := ImportGrammarJSON([]byte(src))
			if err != nil {
				t.Fatalf("ImportGrammarJSON: %v", err)
			}
			rule := g.Rules["source_file"]
			if rule == nil || rule.Kind != RulePattern {
				t.Fatalf("source_file = %#v, want a pattern", rule)
			}
			// Import keeps the pattern and its flags; the legacy fold is
			// applied explicitly here (the legacy builder does it on a copy).
			if rule.Value != tc.pattern || rule.Flags != "i" {
				t.Fatalf("source_file = %#v, want PatFlags(%q, \"i\")", rule, tc.pattern)
			}
			folded := makeCaseInsensitivePattern(rule.Value)
			node, err := parseRegex(folded)
			if err != nil {
				t.Fatalf("parseRegex(%q): %v", folded, err)
			}
			for _, r := range tc.match {
				if !classContainsRune(t, node, r) {
					t.Errorf("pattern %q must match %q, but it did not", folded, string(r))
				}
			}
			for _, r := range []rune{'B', 'b', '1'} {
				if classContainsRune(t, node, r) {
					t.Errorf("pattern %q must not match %q, but it did", folded, string(r))
				}
			}
			if _, err := GenerateLanguage(g); err != nil {
				t.Fatalf("GenerateLanguage with pattern %q: %v", rule.Value, err)
			}
		})
	}
}

func TestImportGrammarJS_TemplateStringEscapes(t *testing.T) {
	for _, tc := range []struct {
		template string
		want     string
	}{
		{"`a\\nb`", "a\nb"},
		{"`a\\${x}`", "a${x}"},
		{"`\\t\\\\\\`\\'\\\"\\0`", "\t\\`'\"\x00"},
		{"`\\x41\\u0042\\u{43}\\q`", "ABCq"},
	} {
		t.Run(tc.template, func(t *testing.T) {
			source := []byte("module.exports = grammar({\n  name: 'template_escape_test',\n  rules: {\n    source_file: $ => " + tc.template + ",\n  },\n});\n")
			g, err := ImportGrammarJS(source)
			if err != nil {
				t.Fatalf("ImportGrammarJS: %v", err)
			}
			rule := g.Rules["source_file"]
			if rule == nil || rule.Kind != RuleString || rule.Value != tc.want {
				t.Fatalf("source_file = %#v, want Str(%q)", rule, tc.want)
			}
		})
	}

	source := []byte("module.exports = grammar({\n  name: 'template_subst_test',\n  rules: {\n    source_file: $ => `a${x}`,\n  },\n});\n")
	if _, err := ImportGrammarJS(source); err == nil {
		t.Fatal("ImportGrammarJS with a real template substitution = nil error, want an error")
	}
}

func TestImportGrammarJS_SkippedMethodDoesNotLeakLocalConsts(t *testing.T) {
	source := []byte(`module.exports = grammar({
  name: 'skipped_method_test',
  rules: {
    source_file: $ => $.item,
    ignored($) { const op = '-'; return; },
    item: $ => seq('x', op),
  },
});
`)
	g, err := ImportGrammarJS(source)
	if err != nil {
		t.Fatalf("ImportGrammarJS: %v", err)
	}
	if _, ok := g.Rules["ignored"]; ok {
		t.Fatalf("rule %q was defined, want it skipped", "ignored")
	}
	item := g.Rules["item"]
	if item == nil || item.Kind != RuleSeq || len(item.Children) != 2 {
		t.Fatalf("item = %#v, want seq of 2 children", item)
	}
	if op := item.Children[1]; op.Kind != RuleSymbol || op.Value != "op" {
		t.Fatalf("item op = %#v, want Sym(%q), not the skipped method's local const", op, "op")
	}
}

func TestParseGrammarFile_UnmatchedInnerBracketInList(t *testing.T) {
	for _, src := range []string{
		"grammar supertypes_test\nsupertypes = [[node]\nrule source_file = \"x\"\n",
		"grammar extras_test\nextras = [[node]\nrule source_file = \"x\"\n",
	} {
		if _, err := ParseGrammarFile(src); err == nil {
			t.Fatalf("ParseGrammarFile(%q) = nil error, want an error for an unmatched inner bracket", src)
		}
	}

	g, err := ParseGrammarFile("grammar supertypes_ok_test\nsupertypes = [node]\nrule source_file = \"x\"\n")
	if err != nil {
		t.Fatalf("ParseGrammarFile(supertypes = [node]): %v", err)
	}
	if len(g.Supertypes) != 1 || g.Supertypes[0] != "node" {
		t.Fatalf("Supertypes = %q, want [node]", g.Supertypes)
	}

	// A bracket inside a regex literal is not a list bracket.
	g, err = ParseGrammarFile("grammar extras_ok_test\nextras = [/[ \\t]/]\nrule source_file = \"x\"\n")
	if err != nil {
		t.Fatalf("ParseGrammarFile(extras with a bracketed regex): %v", err)
	}
	if len(g.Extras) != 1 || g.Extras[0].Kind != RulePattern {
		t.Fatalf("Extras = %#v, want one pattern", g.Extras)
	}
}
