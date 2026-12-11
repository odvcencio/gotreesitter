//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/query"
)

// Alias-chain settlement (analyze.go derived-alias merge loop vs C
// query.c ts_language_aliases_for_symbol): the Go loop ranges over the
// derived map while reading c.endNodes/c.startStates, so a chain (an alias
// target that is itself another symbol's public symbol with its own alias
// targets) could in principle propagate differently depending on map order.
//
// Candidate grammar found by probing every registered language's
// AliasSequences against SymbolNames: javascript's blob has no
// NonTerminalAliasMap (so the derived-alias fallback in analyze.go is
// active), and its alias sequences use symbol 1, named "identifier", while
// symbol 46 is also named "identifier" -- an alias target colliding with
// another symbol's name. The queries below name that target. Go
// (internal/query CompileWithOptions, which runs the same analysis as C's
// ts_query_new, including impossible-pattern rejection) and the pinned C
// compiler are compared over repeated fresh compiles; agreement over all
// iterations pins that no chain effect is observable for this grammar.
func TestQueryAliasChainLockedC(t *testing.T) {
	src := []byte("const x = obj.prop;\n")
	cases := []struct {
		query      string
		cRejected  bool // pinned C returns an impossible-pattern error
		goRejected bool // internal/query returns a structure error
	}{
		{query: "(identifier) @id\n"},
		{query: "(member_expression (identifier) @prop)\n"},
		// With the property: field constraint both compilers reject as an
		// impossible pattern (C at 1:20, Go structure error at byte 19 in
		// exploration).
		{query: "(member_expression property: (identifier) @prop)\n", cRejected: true, goRejected: true},
	}
	for _, tc := range cases {
		_, _, cMatches, cCaps, _, cErr := runPinnedCQueryRecords(t, "javascript", tc.query, src, nil)
		if (cErr != nil) != tc.cRejected {
			t.Fatalf("q=%q C rejected=%v want %v (err=%v)", tc.query, cErr != nil, tc.cRejected, cErr)
		}
		// Ten fresh internal/query compiles: each rebuilds the language
		// analysis cache, so map iteration order varies between runs.
		for i := 0; i < 10; i++ {
			_, gMatches, gCaps, _, gErr, skip := runInternalQueryOverCcore(t, "javascript", tc.query, src, query.CompileOptions{}, nil)
			if skip != "" {
				t.Fatalf("internal/query route unavailable for javascript: %s (required to compare internal/query against pinned C for the alias-chain cases)", skip)
			}
			if (gErr != nil) != tc.goRejected {
				t.Fatalf("q=%q iter=%d Go rejected=%v want %v (err=%v)", tc.query, i, gErr != nil, tc.goRejected, gErr)
			}
			if tc.goRejected {
				if gErr.Kind != query.ErrorStructure {
					t.Fatalf("q=%q iter=%d Go error kind=%v want structure", tc.query, i, gErr.Kind)
				}
				continue
			}
			if strings.Join(gMatches, "|") != strings.Join(cMatches, "|") || strings.Join(gCaps, "|") != strings.Join(cCaps, "|") {
				t.Fatalf("q=%q iter=%d Go/C records differ\nGo matches=%v caps=%v\nC matches=%v caps=%v", tc.query, i, gMatches, gCaps, cMatches, cCaps)
			}
		}
	}
}
