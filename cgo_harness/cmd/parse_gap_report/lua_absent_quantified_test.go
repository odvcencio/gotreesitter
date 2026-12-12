//go:build cgo && treesitter_c_parity

package main

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	cgoharness "github.com/odvcencio/gotreesitter/cgo_harness"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestLuaMatchAbsentAndQuantifiedCapturesMatchProduction(t *testing.T) {
	t.Chdir("../..")
	language := grammars.GoLanguage()
	cLanguage, err := cgoharness.COracleLanguage("go")
	if err != nil {
		t.Fatal(err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLanguage); err != nil {
		t.Fatal(err)
	}
	r := &runner{name: "go", goLang: language, cLang: cLanguage, c: cParser}

	for _, tc := range []struct {
		name   string
		source string
		query  string
		want   int
	}{
		{
			name:   "absent optional capture satisfies",
			source: "package p\nfunc f() { g() }\n",
			query:  `((call_expression function: (identifier) @f arguments: (argument_list (identifier)? @a)) (#lua-match? @a "^x"))`,
			want:   1,
		},
		{
			name:   "present optional capture must match",
			source: "package p\nfunc f() { g(xa) }\n",
			query:  `((call_expression function: (identifier) @f arguments: (argument_list (identifier)? @a)) (#lua-match? @a "^x"))`,
			want:   1,
		},
		{
			name:   "present optional capture failing drops match",
			source: "package p\nfunc f() { g(b) }\n",
			query:  `((call_expression function: (identifier) @f arguments: (argument_list (identifier)? @a)) (#lua-match? @a "^x"))`,
			want:   0,
		},
		{
			name:   "quantified capture steps are per-match",
			source: "package p\nfunc f() { g(xa, b) }\n",
			query:  `((call_expression arguments: (argument_list (identifier)+ @a)) (#lua-match? @a "^x"))`,
			want:   1,
		},
		{
			name:   "quantified capture all matching steps keep matches",
			source: "package p\nfunc f() { g(xa, xb) }\n",
			query:  `((call_expression arguments: (argument_list (identifier)+ @a)) (#lua-match? @a "^x"))`,
			want:   2,
		},
		{
			name:   "multi-bound capture every node must match",
			source: "package p\nfunc f() { g(xa, b) }\n",
			query:  `((call_expression arguments: (argument_list (identifier) @a (identifier) @a)) (#lua-match? @a "^x"))`,
			want:   0,
		},
		{
			name:   "multi-bound capture all matching keeps match",
			source: "package p\nfunc f() { g(xa, xb) }\n",
			query:  `((call_expression arguments: (argument_list (identifier) @a (identifier) @a)) (#lua-match? @a "^x"))`,
			want:   1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := []byte(tc.source)
			goTree, err := gotreesitter.NewParser(language).Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			defer goTree.Release()
			cTree := cParser.Parse(source, nil)
			if cTree == nil {
				t.Fatal("C returned no tree")
			}
			defer cTree.Close()

			goMatches, err := collectGoQueryMatches(r, goTree, source, tc.query)
			if err != nil {
				t.Fatal(err)
			}
			cMatches, err := collectCQueryMatches(r, cTree, source, tc.query)
			if err != nil {
				t.Fatalf("collectCQueryMatches: %v", err)
			}
			if len(goMatches) != tc.want || len(cMatches) != tc.want {
				t.Fatalf("matches Go=%d C=%d, want %d each (go=%v c=%v)", len(goMatches), len(cMatches), tc.want, goMatches, cMatches)
			}
			ok, err := queryParity(r, goTree, cTree, source, tc.query)
			if err != nil {
				t.Fatalf("queryParity: %v", err)
			}
			if !ok {
				t.Fatalf("queryParity = false, want true (go=%v c=%v)", goMatches, cMatches)
			}
		})
	}
}
