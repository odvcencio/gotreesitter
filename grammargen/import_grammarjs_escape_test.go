package grammargen

import "testing"

// TestImportGrammarJSUnescapesQuotedStringRules checks that single- and
// double-quoted strings in grammar.js are decoded as JavaScript strings:
// '\n' is a newline, '\\' a backslash, '\” a single quote and "\"" a
// double quote, not the two-character escape spellings.
func TestImportGrammarJSUnescapesQuotedStringRules(t *testing.T) {
	source := []byte(`
module.exports = grammar({
  name: 'escape_test',
  rules: {
    source_file: $ => choice($.nl, $.bs, $.sq, $.dq),
    nl: $ => '\n',
    bs: $ => '\\',
    sq: $ => '\'',
    dq: $ => "\"",
  },
});
`)
	g, err := ImportGrammarJS(source)
	if err != nil {
		t.Fatalf("ImportGrammarJS: %v", err)
	}
	cases := []struct {
		rule string
		want string
	}{
		{"nl", "\n"},
		{"bs", "\\"},
		{"sq", "'"},
		{"dq", "\""},
	}
	for _, tc := range cases {
		rule := g.Rules[tc.rule]
		if rule == nil || rule.Kind != RuleString || rule.Value != tc.want {
			t.Fatalf("rule %q = %#v, want Str(%q)", tc.rule, rule, tc.want)
		}
	}
}
