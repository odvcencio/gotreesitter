//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestTaggedTemplateInvalidEscapesLockedC verifies ES2018 tagged-template
// invalid backslash escapes (issue #1669 / tree-sitter-javascript#337) parse
// identically between the grammargen/tablebuild Go runtime and patched C
// tree-sitter 0.27.1 across javascript, typescript, and tsx.
func TestTaggedTemplateInvalidEscapesLockedC(t *testing.T) {
	langs := []struct {
		name      string
		goLang    func() *gotreesitter.Language
		tsGeneric bool
	}{
		{name: "javascript", goLang: grammars.JavascriptLanguage},
		{name: "typescript", goLang: grammars.TypescriptLanguage, tsGeneric: true},
		{name: "tsx", goLang: grammars.TsxLanguage, tsGeneric: true},
	}

	validCases := []struct {
		name   string
		source string
		tsOnly bool
	}{
		{name: "string_raw_x", source: "const a = String.raw`\\x`;\n"},
		{name: "string_raw_u945", source: "const a = String.raw`\\u945`;\n"},
		{name: "string_raw_windows_path", source: "const a = String.raw`C:\\Users\\a b\\.t3\\x`;\n"},
		{name: "tag_x_single_hex", source: "const a = tag`\\x1`;\n"},
		{name: "tag_u_incomplete", source: "const a = tag`\\u12`;\n"},
		{name: "tag_u_bad_brace", source: "const a = tag`\\u{zzzz}`;\n"},
		{name: "tag_u_overflow_brace", source: "const a = tag`\\u{110000}`;\n"},
		{name: "tag_octal", source: "const a = tag`\\077`;\n"},
		{name: "tag_with_substitution", source: "const a = tag`a\\xb${v}\\u945c`;\n"},
		{name: "tag_valid_escapes_preserved", source: "const a = tag`\\x41\\u0041\\n\\\\\\``;\n"},
		{name: "generic_tag_invalid_escape", source: "const a = tag<string>`\\x\\u945`;\n", tsOnly: true},
	}

	untaggedCases := []struct {
		name   string
		source string
	}{
		{name: "untagged_bad_x", source: "const a = `\\x`;\n"},
		{name: "untagged_bad_u", source: "const a = `\\u945`;\n"},
	}

	for _, lang := range langs {
		t.Run(lang.name, func(t *testing.T) {
			cLang, err := COracleLanguage(lang.name)
			if err != nil {
				t.Fatal(err)
			}
			goLang := lang.goLang()

			runCase := func(t *testing.T, src string, expectClean bool) {
				t.Helper()
				source := []byte(src)
				cParser := sitter.NewParser()
				defer cParser.Close()
				if err := cParser.SetLanguage(cLang); err != nil {
					t.Fatal(err)
				}
				cTree := cParser.Parse(source, nil)
				if cTree == nil || cTree.RootNode() == nil {
					t.Fatal("locked C parse returned no root")
				}
				defer cTree.Close()
				cRoot := cTree.RootNode()

				goTree, err := gotreesitter.NewParser(goLang).Parse(source)
				if err != nil {
					t.Fatal(err)
				}
				defer goTree.Release()
				goRoot := goTree.RootNode()
				if goRoot == nil {
					t.Fatal("Go parse returned no root")
				}

				if expectClean {
					if cRoot.HasError() || cRoot.EndByte() != uint(len(source)) {
						t.Fatalf("locked C parse has error: %s", dumpCTree(cRoot, 0))
					}
					if goRoot.HasError() || goRoot.EndByte() != uint32(len(source)) {
						t.Fatalf("Go parse has error: %s", goRoot.SExpr(goLang))
					}
				} else {
					if !cRoot.HasError() || !goRoot.HasError() {
						t.Fatalf("expected error on untagged template: cHasError=%v goHasError=%v", cRoot.HasError(), goRoot.HasError())
					}
				}

				var mismatches []string
				compareNodes(goRoot, goLang, cRoot, "root", &mismatches)
				if len(mismatches) != 0 {
					t.Fatalf("Go and locked C trees differ:\n%s", strings.Join(mismatches, "\n"))
				}
			}

			for _, tc := range validCases {
				if tc.tsOnly && !lang.tsGeneric {
					continue
				}
				t.Run(tc.name, func(t *testing.T) {
					runCase(t, tc.source, true)
				})
			}
			for _, tc := range untaggedCases {
				t.Run(tc.name, func(t *testing.T) {
					runCase(t, tc.source, false)
				})
			}
		})
	}
}
