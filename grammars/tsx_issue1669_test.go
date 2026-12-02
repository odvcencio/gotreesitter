package grammars

import (
	"os"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// Issue 1669: a valid TSX file with a typed arrow function after generic
// calls came back with an ERROR node on the legacy route. The default route
// must parse it cleanly and cover the whole input.
func TestTSXIssue1669ContextDependentArrow(t *testing.T) {
	source, err := os.ReadFile("testdata/tsx_issue1669.tsx")
	if err != nil {
		t.Fatal(err)
	}
	lang := TsxLanguage()
	tree, err := gotreesitter.NewParser(lang).ParseStrict(source)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	root := tree.RootNode()
	if root.HasErrorOrMissing() || tree.ParseStoppedEarly() || int(root.EndByte()) != len(source) {
		t.Fatalf("incomplete parse: %s", root.SExpr(lang))
	}
}

// Issue 1669: ES2018 tagged templates permit invalid escape sequences (such as
// \x, \u945, or Windows paths like C:\Users\a b\.t3\x) while regular strings
// and untagged templates continue to reject them. See tree-sitter-javascript
// issue 337.
func TestStringRawInvalidEscapeUpstreamIssue337(t *testing.T) {
	bt := "`"
	validCases := []struct {
		name   string
		src    string
		tsOnly bool
	}{
		{"hex", "const a = String.raw" + bt + `\x` + bt + ";", false},
		{"uni", "const b = String.raw" + bt + `\u945` + bt + ";", false},
		{"path", "const c = String.raw" + bt + `C:\Users\a b\.t3\x` + bt + ";", false},
		{"uni_bad_brace", "const d = String.raw" + bt + `\u{bad}` + bt + ";", false},
		{"uni_unclosed_brace", "const e = String.raw" + bt + `\u{1234` + bt + ";", false},
		{"hex_one_digit", "const f = String.raw" + bt + `\x1` + bt + ";", false},
		{"interpolation", "const g = String.raw" + bt + `\x${foo + 1}\u945` + bt + ";", false},
		{"nested_tagged", "const h = String.raw" + bt + `\x ${String.raw` + bt + `\u945` + bt + `}` + bt + ";", false},
		{"escaped_backtick", "const i = String.raw" + bt + `\x\` + bt + `after` + bt + ";", false},
		{"escaped_dollar", "const j = String.raw" + bt + `\${notInterp}\x` + bt + ";", false},
		{"escaped_backslash_before_interp", "const k = String.raw" + bt + `\\${interp}\x` + bt + ";", false},
		{"valid_escapes", "const l = String.raw" + bt + `\x41\u0041` + bt + ";", false},
		{"generic_tagged", "const m = tag<string>" + bt + `\x\u945` + bt + ";", true},
	}
	errorCases := []struct {
		name string
		src  string
	}{
		{"untagged_hex", "const n = " + bt + `\x` + bt + ";"},
		{"untagged_uni", "const o = " + bt + `\u945` + bt + ";"},
		{"double_quoted_hex", `const p = "\x";`},
		{"single_quoted_uni", `const q = '\u945';`},
		{"nested_untagged_inside_tagged", "const r = String.raw" + bt + `\x ${` + bt + `\x` + bt + `}` + bt + ";"},
		{"unterminated_escaped_backtick", "const s = String.raw" + bt + `\` + bt},
		{"unterminated_eof_backslash", "const t = String.raw" + bt + `abc\`},
	}
	langs := []struct {
		name string
		load func() *gotreesitter.Language
		isTS bool
	}{
		{"javascript", JavascriptLanguage, false},
		{"typescript", TypescriptLanguage, true},
		{"tsx", TsxLanguage, true},
	}
	for _, lg := range langs {
		lang := lg.load()
		for _, tc := range validCases {
			if tc.tsOnly && !lg.isTS {
				continue
			}
			t.Run(lg.name+"/"+tc.name, func(t *testing.T) {
				tree, err := gotreesitter.NewParser(lang).ParseStrict([]byte(tc.src))
				if err != nil {
					t.Fatal(err)
				}
				defer tree.Release()
				root := tree.RootNode()
				if root.HasErrorOrMissing() || tree.ParseStoppedEarly() || int(root.EndByte()) != len(tc.src) {
					t.Fatalf("expected clean full-span parse for %q, got %s", tc.src, root.SExpr(lang))
				}
			})
		}
		for _, tc := range errorCases {
			t.Run(lg.name+"/error_"+tc.name, func(t *testing.T) {
				tree, err := gotreesitter.NewParser(lang).Parse([]byte(tc.src))
				if err != nil {
					t.Fatal(err)
				}
				defer tree.Release()
				if !tree.RootNode().HasErrorOrMissing() {
					t.Fatalf("expected syntax error for %q, got clean tree %s", tc.src, tree.RootNode().SExpr(lang))
				}
			})
		}
	}
}
