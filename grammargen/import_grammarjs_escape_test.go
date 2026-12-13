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

func TestDecodeJSStringEscapes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		// Single-character escapes.
		{`\b`, "\b"},
		{`\t`, "\t"},
		{`\n`, "\n"},
		{`\v`, "\v"},
		{`\f`, "\f"},
		{`\r`, "\r"},
		{`\"`, `"`},
		{`\'`, `'`},
		{`\\`, `\`},
		{"\\`", "`"},
		{`\$`, "$"},

		// \0 not followed by a decimal digit, and \xHH.
		{"\\0", "\x00"},
		{"\\0a", "\x00a"},
		{`\x41`, "A"},
		{`\xff`, "\u00ff"},

		// \uHHHH, \u{H...}, surrogate pairs and lone surrogates.
		{`\u0041`, "A"},
		{`\u00e9`, "\u00e9"},
		{`\u{41}`, "A"},
		{`\u{0000041}`, "A"},
		{`\u{00000000000041}`, "A"},
		{`\u{0}`, "\x00"},
		{`\u{1F600}`, "\U0001F600"},
		{`\uD83D\uDE00`, "\U0001F600"},
		{`\uD83D\u{DE00}`, "\U0001F600"},
		{`\u{D83D}\uDE00`, "\U0001F600"},
		{`\u{D83D}\u{DE00}`, "\U0001F600"},
		{`\u{D83D}\u0041`, "\uFFFDA"},
		{`\uD83D\u{0041}`, "\uFFFDA"},
		{`\uD83D`, "\uFFFD"},
		{`\uDE00`, "\uFFFD"},
		{`\u{DE00}`, "\uFFFD"},
		{`\uD83D\u0041`, "\uFFFDA"},
		{`\uD83Dx`, "\uFFFDx"},
		{`\uD83Dx\uDE00`, "\uFFFDx\uFFFD"},
		{`\u{D800}`, "\uFFFD"},

		// Line continuations produce nothing.
		{"a\\\nb", "ab"},
		{"a\\\rb", "ab"},
		{"a\\\r\nb", "ab"},
		{"a\\\u2028b", "ab"},
		{"a\\\u2029b", "ab"},

		// A surrogate pair split by a line continuation still combines:
		// the continuation produces nothing, so the two code units are
		// adjacent. A continuation followed by a non-low-surrogate leaves
		// the high surrogate lone.
		{"\\uD83D\\\n\\uDE00", "\U0001F600"},
		{"\\uD83D\\\r\\uDE00", "\U0001F600"},
		{"\\uD83D\\\r\n\\uDE00", "\U0001F600"},
		{"\\u{D83D}\\\n\\u{DE00}", "\U0001F600"},
		{"\\uD83D\\\u2028\\uDE00", "\U0001F600"},
		{"\\uD83D\\\n\\\n\\uDE00", "\U0001F600"},
		{"\\uD83D\\\nx", "\uFFFDx"},

		// Legacy octal escapes (sloppy-mode quoted strings) and \8, \9.
		{`\00`, "\x00"},
		{`\01`, "\x01"},
		{`\07`, "\x07"},
		{`\012`, "\n"},
		{`\1`, "\x01"},
		{`\12`, "\n"},
		{`\123`, "S"},
		{`\377`, "\u00ff"},
		{`\400`, " 0"},
		{`\777`, "?7"},
		{`\0777`, "?7"},
		{`\08`, "\x008"},
		{`\09`, "\x009"},
		{`\8`, "8"},
		{`\9`, "9"},

		// NonEscapeCharacter: any other escaped character is itself.
		{`\a`, "a"},
		{`\e`, "e"},
		{`\q`, "q"},
		{`\/`, "/"},
		{`\ `, " "},
		{"\\\U0001F600", "\U0001F600"},

		// No escape, and a trailing backslash kept as-is.
		{"", ""},
		{"abc", "abc"},
		{"\U0001F600", "\U0001F600"},
		{`a\`, `a\`},

		// Malformed \x and \u escapes: decodeJSStringEscapes cannot
		// return an error, so it keeps the 'x'/'u' and processes the
		// following characters literally.
		{`\x4`, "x4"},
		{`\x4g`, "x4g"},
		{`\xZZ`, "xZZ"},
		{`\u12`, "u12"},
		{`\u12G4`, "u12G4"},
		{`\u{}`, "u{}"},
		{`\u{ZZ}`, "u{ZZ}"},
		{`\u{110000}`, "u{110000}"},
		{`\u{000110000}`, "u{000110000}"},
	}
	for _, tc := range cases {
		if got := decodeJSStringEscapes(tc.in); got != tc.want {
			t.Errorf("decodeJSStringEscapes(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestImportGrammarJSFormFeedExtra(t *testing.T) {
	source := []byte(`
module.exports = grammar({
  name: 'ff_extra_test',
  extras: $ => ["\f"],
  rules: {
    source_file: $ => 'a',
  },
});
`)
	g, err := ImportGrammarJS(source)
	if err != nil {
		t.Fatalf("ImportGrammarJS: %v", err)
	}
	if len(g.Extras) != 1 {
		t.Fatalf("Extras = %#v, want exactly one extra", g.Extras)
	}
	extra := g.Extras[0]
	if extra == nil || extra.Kind != RuleString || extra.Value != "\f" || len(extra.Value) != 1 || extra.Value[0] != 0x0c {
		t.Fatalf("extra = %#v, want Str(%q) (the single byte 0x0c)", extra, "\f")
	}
}
