package parse_test

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestIssue1866TrailingUnicodeWhitespaceLegacyMatchesCore(t *testing.T) {
	jsLang := grammars.JavascriptLanguage()
	jsonLang := grammars.JsonLanguage()
	cssLang := grammars.CssLanguage()

	cases := []struct {
		name         string
		lang         *gts.Language
		src          string
		wantHasError bool
		wantSExpr    string
	}{
		{
			name:         "js_trailing_ascii_space",
			lang:         jsLang,
			src:          "x; ",
			wantHasError: false,
			wantSExpr:    "(program (expression_statement (identifier)))",
		},
		{
			name:         "js_nbsp_between_tokens",
			lang:         jsLang,
			src:          "x;\u00a0x;",
			wantHasError: false,
			wantSExpr:    "(program (expression_statement (identifier)) (expression_statement (identifier)))",
		},
		{
			name:         "js_trailing_nbsp",
			lang:         jsLang,
			src:          "x;\u00a0",
			wantHasError: false,
			wantSExpr:    "(program (expression_statement (identifier)))",
		},
		{
			name:         "js_trailing_newline_nbsp_newline",
			lang:         jsLang,
			src:          "x;\n\u00a0\n",
			wantHasError: false,
			wantSExpr:    "(program (expression_statement (identifier)))",
		},
		{
			name:         "js_trailing_ideographic_space",
			lang:         jsLang,
			src:          "x;\u3000",
			wantHasError: false,
			wantSExpr:    "(program (expression_statement (identifier)))",
		},
		{
			name:         "js_trailing_line_separator",
			lang:         jsLang,
			src:          "x;\u2028",
			wantHasError: false,
			wantSExpr:    "(program (expression_statement (identifier)))",
		},
		{
			name:         "js_trailing_newline_nbsp_newline_asi",
			lang:         jsLang,
			src:          "x\n\u00a0\n",
			wantHasError: false,
			wantSExpr:    "(program (expression_statement (identifier)))",
		},
		{
			name:         "js_leading_and_trailing_nbsp",
			lang:         jsLang,
			src:          "\u00a0x;\u00a0",
			wantHasError: false,
			wantSExpr:    "(program (expression_statement (identifier)))",
		},
		{
			name:         "js_between_and_trailing_nbsp",
			lang:         jsLang,
			src:          "x;\u00a0x;\u00a0",
			wantHasError: false,
			wantSExpr:    "(program (expression_statement (identifier)) (expression_statement (identifier)))",
		},
		{
			name:         "js_only_nbsp",
			lang:         jsLang,
			src:          "\u00a0",
			wantHasError: false,
			wantSExpr:    "(program)",
		},
		// JSON does not treat U+00A0 as whitespace (matches pinned C).
		{
			name:         "json_trailing_nbsp_still_errors",
			lang:         jsonLang,
			src:          "1\u00a0",
			wantHasError: true,
		},
		// CSS lexes non-ASCII >= 0xA0 as identifier/tag_name (matches pinned C).
		{
			name:         "css_trailing_nbsp_still_errors",
			lang:         cssLang,
			src:          "a{}\u00a0",
			wantHasError: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)

			// Measure certified core (default route) as the C-faithful reference.
			coreParser := gts.NewParser(tc.lang)
			coreTree, err := coreParser.Parse(src)
			if err != nil {
				t.Fatalf("core parse error: %v", err)
			}
			defer coreTree.Release()
			coreRoot := coreTree.RootNode()
			t.Logf("core   src=%q stop=%s hasError=%v span=[%d..%d] endPt=%+v sexpr=%s",
				tc.src, coreTree.ParseStopReason(), coreRoot.HasError(),
				coreRoot.StartByte(), coreRoot.EndByte(), coreRoot.EndPoint(), coreRoot.SExpr(tc.lang))
			if coreRoot.HasError() != tc.wantHasError {
				t.Fatalf("core HasError()=%v, want %v (sexpr=%s)", coreRoot.HasError(), tc.wantHasError, coreRoot.SExpr(tc.lang))
			}

			// Measure legacy route (SetAdmissionCandidateRoute(false)).
			legacyParser := gts.NewParser(tc.lang)
			legacyParser.SetAdmissionCandidateRoute(false)
			legacyTree, err := legacyParser.Parse(src)
			if err != nil {
				t.Fatalf("legacy parse error: %v", err)
			}
			defer legacyTree.Release()
			legacyRoot := legacyTree.RootNode()
			t.Logf("legacy src=%q stop=%s hasError=%v span=[%d..%d] endPt=%+v sexpr=%s",
				tc.src, legacyTree.ParseStopReason(), legacyRoot.HasError(),
				legacyRoot.StartByte(), legacyRoot.EndByte(), legacyRoot.EndPoint(), legacyRoot.SExpr(tc.lang))

			if legacyRoot.HasError() != tc.wantHasError {
				t.Fatalf("legacy HasError()=%v, want %v (stop=%s span=[%d..%d] sexpr=%s)",
					legacyRoot.HasError(), tc.wantHasError, legacyTree.ParseStopReason(),
					legacyRoot.StartByte(), legacyRoot.EndByte(), legacyRoot.SExpr(tc.lang))
			}
			if !tc.wantHasError {
				if legacyTree.ParseStopReason() != gts.ParseStopAccepted {
					t.Fatalf("legacy stop=%s, want %s", legacyTree.ParseStopReason(), gts.ParseStopAccepted)
				}
				if tc.wantSExpr != "" && legacyRoot.SExpr(tc.lang) != tc.wantSExpr {
					t.Fatalf("legacy sexpr=%s, want %s", legacyRoot.SExpr(tc.lang), tc.wantSExpr)
				}
				if legacyRoot.StartByte() != coreRoot.StartByte() || legacyRoot.EndByte() != coreRoot.EndByte() ||
					legacyRoot.StartPoint() != coreRoot.StartPoint() || legacyRoot.EndPoint() != coreRoot.EndPoint() {
					t.Fatalf("legacy root span [%d..%d] %+v..%+v != core [%d..%d] %+v..%+v",
						legacyRoot.StartByte(), legacyRoot.EndByte(), legacyRoot.StartPoint(), legacyRoot.EndPoint(),
						coreRoot.StartByte(), coreRoot.EndByte(), coreRoot.StartPoint(), coreRoot.EndPoint())
				}
			}
		})
	}
}

func TestIssue1866GrammargenTrailingUnicodeWhitespaceExtras(t *testing.T) {
	buildSQLish := func(name string, extraPattern string) *gts.Language {
		g := grammargen.NewGrammar(name)
		g.Extras = []*grammargen.Rule{grammargen.Pat(extraPattern)}
		g.Define("program", grammargen.Repeat(grammargen.Sym("statement")))
		g.Define("statement", grammargen.Seq(
			grammargen.Str("SELECT"),
			grammargen.Sym("number"),
			grammargen.Optional(grammargen.Str(";")),
		))
		g.Define("number", grammargen.Pat(`[0-9]+`))
		lang, err := grammargen.GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage(%s): %v", name, err)
		}
		return lang
	}

	unicodeWSLang := buildSQLish("issue1866_sql_unicode_ws", `[\s\p{Zs}\u2028\u2029\uFEFF]`)
	explicitNBSPLang := buildSQLish("issue1866_sql_explicit_nbsp", "[ \t\r\n\u00a0\u3000\u2028]")
	asciiOnlyLang := buildSQLish("issue1866_sql_ascii_only", "[ \t\r\n]")

	cleanInputs := []struct {
		name      string
		src       string
		wantSExpr string
	}{
		{"trailing_ascii_space", "SELECT 1 ", "(program (statement (number)))"},
		{"between_nbsp", "SELECT\u00a01;\u00a0SELECT 2;", "(program (statement (number)) (statement (number)))"},
		{"trailing_nbsp", "SELECT 1;\u00a0", "(program (statement (number)))"},
		{"trailing_newline_nbsp_newline", "SELECT 1;\n\u00a0\n", "(program (statement (number)))"},
		{"trailing_ideographic_space", "SELECT 1;\u3000", "(program (statement (number)))"},
		{"trailing_line_separator", "SELECT 1;\u2028", "(program (statement (number)))"},
		{"leading_and_trailing_nbsp", "\u00a0SELECT 1;\u00a0", "(program (statement (number)))"},
		{"only_nbsp", "\u00a0", "(program)"},
	}

	for _, suite := range []struct {
		name string
		lang *gts.Language
	}{
		{"regex_unicode_s", unicodeWSLang},
		{"explicit_nbsp_extras", explicitNBSPLang},
	} {
		t.Run(suite.name, func(t *testing.T) {
			for _, tc := range cleanInputs {
				t.Run(tc.name, func(t *testing.T) {
					p := gts.NewParser(suite.lang)
					tree, err := p.Parse([]byte(tc.src))
					if err != nil {
						t.Fatalf("parse error: %v", err)
					}
					defer tree.Release()
					root := tree.RootNode()
					if root.HasError() {
						t.Fatalf("src=%q HasError()=true (stop=%s span=[%d..%d] sexpr=%s)",
							tc.src, tree.ParseStopReason(), root.StartByte(), root.EndByte(), root.SExpr(suite.lang))
					}
					if tree.ParseStopReason() != gts.ParseStopAccepted {
						t.Fatalf("src=%q stop=%s, want accepted", tc.src, tree.ParseStopReason())
					}
					if got := root.SExpr(suite.lang); got != tc.wantSExpr {
						t.Fatalf("src=%q sexpr=%s, want %s", tc.src, got, tc.wantSExpr)
					}
				})
			}
		})
	}

	t.Run("ascii_only_extras_rejects_trailing_nbsp", func(t *testing.T) {
		for _, src := range []string{"SELECT 1;\u00a0", "SELECT 1;\u3000", "SELECT 1;\u2028"} {
			p := gts.NewParser(asciiOnlyLang)
			tree, err := p.Parse([]byte(src))
			if err != nil {
				t.Fatalf("parse error: %v", err)
			}
			defer tree.Release()
			if !tree.RootNode().HasError() {
				t.Fatalf("ascii-only grammar accepted non-extra %q cleanly: sexpr=%s span=[%d..%d]",
					src, tree.RootNode().SExpr(asciiOnlyLang), tree.RootNode().StartByte(), tree.RootNode().EndByte())
			}
		}
	})

	t.Run("included_ranges_trailing_nbsp", func(t *testing.T) {
		full := []byte("/*pad*/SELECT 1;\u00a0/*end*/")
		start := uint32(len("/*pad*/"))
		end := uint32(len("/*pad*/SELECT 1;\u00a0"))
		p := gts.NewParser(unicodeWSLang)
		p.SetIncludedRanges([]gts.Range{{
			StartByte:  start,
			EndByte:    end,
			StartPoint: gts.Point{Column: start},
			EndPoint:   gts.Point{Column: end},
		}})
		tree, err := p.Parse(full)
		if err != nil {
			t.Fatalf("included-range parse error: %v", err)
		}
		defer tree.Release()
		root := tree.RootNode()
		if root.HasError() {
			t.Fatalf("included-range trailing NBSP produced error: stop=%s span=[%d..%d] sexpr=%s",
				tree.ParseStopReason(), root.StartByte(), root.EndByte(), root.SExpr(unicodeWSLang))
		}
		if got, want := root.SExpr(unicodeWSLang), "(program (statement (number)))"; got != want {
			t.Fatalf("included-range sexpr=%s, want %s", got, want)
		}
		if root.StartByte() != start || root.EndByte() != end {
			t.Fatalf("included-range span=[%d..%d], want [%d..%d]", root.StartByte(), root.EndByte(), start, end)
		}
	})

	t.Run("legacy_forest_route_handles_unicode_ws", func(t *testing.T) {
		jsLang := grammars.JavascriptLanguage()
		for _, tc := range []struct {
			src       string
			wantStart uint32
			wantEnd   uint32
			wantSExpr string
		}{
			{"x;\u00a0", 0, 4, "(program (expression_statement (identifier)))"},
			{"x;\n\u00a0\n", 0, 6, "(program (expression_statement (identifier)))"},
			{"x;\u3000", 0, 5, "(program (expression_statement (identifier)))"},
			{"x;\u2028", 0, 5, "(program (expression_statement (identifier)))"},
			{"\u00a0x;\u00a0", 2, 6, "(program (expression_statement (identifier)))"},
			{"x;\u00a0x;\u00a0", 0, 8, "(program (expression_statement (identifier)) (expression_statement (identifier)))"},
		} {
			p := gts.NewParser(jsLang)
			p.SetAdmissionCandidateRoute(false)
			tree, ok := p.ParseForestExperimental([]byte(tc.src))
			if !ok || tree == nil {
				t.Fatalf("forest declined %q on legacy route", tc.src)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root.HasError() || root.StartByte() != tc.wantStart || root.EndByte() != tc.wantEnd || root.SExpr(jsLang) != tc.wantSExpr {
				t.Fatalf("forest %q: hasError=%v span=[%d..%d] sexpr=%s, want clean [%d..%d] %s",
					tc.src, root.HasError(), root.StartByte(), root.EndByte(), root.SExpr(jsLang),
					tc.wantStart, tc.wantEnd, tc.wantSExpr)
			}
		}
	})
}
