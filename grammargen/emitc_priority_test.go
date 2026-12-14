package grammargen

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// emitcMinimalLang builds a small caller-supplied Language that EmitC can
// emit, for direct-DFA fixtures that do not come from a Grammar.
func emitcMinimalLang(names []string, tokenCount uint32, states []gotreesitter.LexState) *gotreesitter.Language {
	meta := make([]gotreesitter.SymbolMetadata, len(names))
	for i := range meta {
		meta[i] = gotreesitter.SymbolMetadata{Visible: true, Named: i > 0}
	}
	lang := &gotreesitter.Language{
		LanguageVersion:    14,
		SymbolCount:        uint32(len(names)),
		TokenCount:         tokenCount,
		StateCount:         2,
		LargeStateCount:    1,
		InitialState:       1,
		SymbolNames:        names,
		SymbolMetadata:     meta,
		FieldNames:         []string{""},
		ParseTable:         [][]uint16{make([]uint16, len(names))},
		SmallParseTable:    []uint16{0},
		SmallParseTableMap: []uint32{0},
		ParseActions:       []gotreesitter.ParseActionEntry{{}},
		LexStates:          states,
		ProductionIDCount:  0,
		ExternalTokenCount: 0,
	}
	lang.LexModes = make([]gotreesitter.LexMode, lang.StateCount)
	for i := range lang.LexModes {
		lang.LexModes[i].SetLexStateIndex(0)
	}
	return lang
}

// A conditional ACCEPT_TOKEN must be braced; the pinned macro's
// statements after the first run unconditionally otherwise.
func TestEmitCConditionalAcceptTokenIsScoped(t *testing.T) {
	names := []string{"", "a_tok", "root"}
	// Explicit AcceptEOF branch.
	lang := emitcMinimalLang(names, 2, []gotreesitter.LexState{
		{Default: -1, EOF: -1},
		{AcceptEOF: true, Default: -1, EOF: -1},
	})
	code, err := EmitC("scoped_test", lang)
	if err != nil {
		t.Fatalf("EmitC explicit: %v", err)
	}
	if strings.Contains(code, "if (eof) ACCEPT_TOKEN") {
		t.Fatalf("unscoped conditional ACCEPT_TOKEN in explicit branch:\n%s", code)
	}
	if !strings.Contains(code, "      if (eof) {\n        ACCEPT_TOKEN(ts_builtin_sym_end);\n      }") {
		t.Fatalf("explicit EOF acceptance not braced:\n%s", code)
	}
	// Fallback synthesis branch (no explicit EOF anywhere).
	lang2 := emitcMinimalLang(names, 2, []gotreesitter.LexState{
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
		{AcceptToken: 1, Default: -1, EOF: -1},
	})
	code2, err := EmitC("scoped_test", lang2)
	if err != nil {
		t.Fatalf("EmitC fallback: %v", err)
	}
	if strings.Contains(code2, "if (eof) ACCEPT_TOKEN") {
		t.Fatalf("unscoped conditional ACCEPT_TOKEN in fallback branch:\n%s", code2)
	}
	if !strings.Contains(code2, "      if (eof) {\n        ACCEPT_TOKEN(ts_builtin_sym_end);\n      }") {
		t.Fatalf("fallback EOF acceptance not braced:\n%s", code2)
	}
}

// A later worse-priority acceptance must not overwrite an earlier
// better one in emitted C.
func TestEmitCLexicalPrecedence(t *testing.T) {
	names := []string{"", "a_tok", "ab_tok", "root"}
	build := func(prioA, prioAB int16) *gotreesitter.Language {
		return emitcMinimalLang(names, 3, []gotreesitter.LexState{
			{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
			{AcceptToken: 1, AcceptPriority: prioA, Default: -1, EOF: -1,
				Transitions: []gotreesitter.LexTransition{{Lo: 'b', Hi: 'b', NextState: 2}}},
			{AcceptToken: 2, AcceptPriority: prioAB, Default: -1, EOF: -1},
		})
	}
	for _, tc := range []struct {
		name       string
		prioA      int16
		prioAB     int16
		wantPrioA  string
		wantPrioAB string
	}{
		{"short wins on priority", 0, 1, "0", "1"},
		{"long wins on priority", 1, 0, "1", "0"},
		{"negative priority", -5, 0, "-5", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, err := EmitC("prio_test", build(tc.prioA, tc.prioAB))
			if err != nil {
				t.Fatalf("EmitC: %v", err)
			}
			for _, want := range []string{
				"emitc_best_priority",
				"emitc_have_accept",
				"emitc_best_pos",
				"ACCEPT_TOKEN(sym_a_tok);",
				"ACCEPT_TOKEN(sym_ab_tok);",
			} {
				if !strings.Contains(code, want) {
					t.Errorf("missing %q in emitted lexer", want)
				}
			}
			// Each accept must be guarded by a priority comparison mentioning
			// its own priority literal before the ACCEPT_TOKEN line.
			lines := strings.Split(code, "\n")
			for li, line := range lines {
				if strings.Contains(line, "ACCEPT_TOKEN(sym_a_tok)") || strings.Contains(line, "ACCEPT_TOKEN(sym_ab_tok)") {
					ctx := strings.Join(lines[max(0, li-3):li+1], "\n")
					want := tc.wantPrioA
					if strings.Contains(line, "ab_tok") {
						want = tc.wantPrioAB
					}
					if !strings.Contains(ctx, "< emitc_best_priority") && !strings.Contains(ctx, "== emitc_best_priority") {
						t.Errorf("acceptance %q not priority-guarded (want prio %s nearby):\n%s", line, want, ctx)
					}
					if !strings.Contains(ctx, want) {
						t.Errorf("acceptance %q guard lacks priority literal %s:\n%s", line, want, ctx)
					}
				}
			}
		})
	}
	// Empty-span clause: a zero-width acceptance at the start state must
	// yield to a later, worse-priority acceptance that consumed input
	// (mirrors internal/ccore/lexdfa.go:420). The behavioural proof is
	// the pinned C test in cgo_harness; this checks the emitted guard
	// carries the clause.
	t.Run("empty span yields to consumed token", func(t *testing.T) {
		lang := emitcMinimalLang(names, 3, []gotreesitter.LexState{
			{AcceptToken: 1, AcceptPriority: 0, Default: -1, EOF: -1,
				Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
			{AcceptToken: 2, AcceptPriority: 1, Default: -1, EOF: -1},
		})
		code, err := EmitC("prio_test", lang)
		if err != nil {
			t.Fatalf("EmitC: %v", err)
		}
		if !strings.Contains(code, "(emitc_best_pos == emitc_best_start_pos && emitc_pos > emitc_token_start_pos)") {
			t.Errorf("emitted guard lacks the empty-span clause")
		}
	})
	// Skip reset: after a SKIP the earlier acceptance is treated as empty
	// (mirrors internal/ccore/lexdfa.go:571-580), so a worse-priority
	// token after the skip wins.
	t.Run("skip reset yields to token after skip", func(t *testing.T) {
		lang := emitcMinimalLang(names, 3, []gotreesitter.LexState{
			{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
			{AcceptToken: 1, AcceptPriority: 0, Default: -1, EOF: -1,
				Transitions: []gotreesitter.LexTransition{{Lo: ' ', Hi: ' ', NextState: 2, Skip: true}}},
			{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'b', Hi: 'b', NextState: 3}}},
			{AcceptToken: 2, AcceptPriority: 1, Default: -1, EOF: -1},
		})
		code, err := EmitC("prio_test", lang)
		if err != nil {
			t.Fatalf("EmitC: %v", err)
		}
		for _, want := range []string{
			"emitc_token_start_pos = emitc_pos + 1;",
			"if (emitc_have_accept) emitc_best_start_pos = emitc_best_pos;",
		} {
			if !strings.Contains(code, want) {
				t.Errorf("emitted lexer lacks skip-reset %q", want)
			}
		}
	})
}

// Host checks: after-whitespace routing for SKIP targets and rejection
// of a skip acceptance with a viable real-token continuation.
func TestEmitCImmediateAndSkipPrefixes(t *testing.T) {
	names := []string{"", "x_tok", "y_tok", "root"}

	t.Run("skip routes to after-whitespace start", func(t *testing.T) {
		// Ordinary block states 0-2, after-whitespace block states 3-4.
		states := []gotreesitter.LexState{
			{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{
				{Lo: ' ', Hi: ' ', NextState: 0, Skip: true},
				{Lo: 'x', Hi: 'x', NextState: 1},
				{Lo: '\r', Hi: '\r', NextState: 2},
			}},
			{AcceptToken: 1, Default: -1, EOF: -1},
			{Skip: true, Default: -1, EOF: -1}, // terminal skip accept (CRLF-like), sink
			{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{
				{Lo: ' ', Hi: ' ', NextState: 3, Skip: true},
				{Lo: 'y', Hi: 'y', NextState: 4},
			}},
			{AcceptToken: 2, Default: -1, EOF: -1},
		}
		lang := emitcMinimalLang(names, 3, states)
		lang.LexModes[0].SetLexStateIndex(0)
		lang.LexModes[0].SetAfterWhitespaceLexStateIndex(3)
		lang.LexModes[1].SetLexStateIndex(0)
		lang.LexModes[1].SetAfterWhitespaceLexStateIndex(3)
		code, err := EmitC("imm_test", lang)
		if err != nil {
			t.Fatalf("EmitC: %v", err)
		}
		if strings.Contains(code, "SKIP(0)") {
			t.Errorf("explicit skip still targets ordinary start 0:\n%s", code)
		}
		if !strings.Contains(code, "SKIP(3)") && !strings.Contains(code, "SKIP(emitc_skip_start)") {
			t.Errorf("skip does not route through after-whitespace start 3:\n%s", code)
		}
		if !strings.Contains(code, "emitc_skip_start = 3") {
			t.Errorf("entry-state skip-start mapping to 3 missing:\n%s", code)
		}
	})

	t.Run("ambiguous skip prefix rejected", func(t *testing.T) {
		// Trivia 'a' (state 1 accepts as skip) is also the prefix of real
		// token "ab" (state 2).
		states := []gotreesitter.LexState{
			{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
			{Skip: true, Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'b', Hi: 'b', NextState: 2}}},
			{AcceptToken: 2, Default: -1, EOF: -1},
		}
		lang := emitcMinimalLang(names, 3, states)
		code, err := EmitC("amb_test", lang)
		if err == nil {
			t.Fatalf("EmitC accepted ambiguous skip prefix; emitted:\n%s", code)
		}
		if !strings.Contains(err.Error(), "skip") || !strings.Contains(err.Error(), "1") {
			t.Errorf("error should name skip state 1, got: %v", err)
		}
		if code != "" {
			t.Errorf("rejected EmitC returned source (%d bytes)", len(code))
		}
	})

	t.Run("terminal skip without continuation accepted", func(t *testing.T) {
		states := []gotreesitter.LexState{
			{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: '\r', Hi: '\r', NextState: 1}}},
			{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: '\n', Hi: '\n', NextState: 2}}},
			{Skip: true, Default: -1, EOF: -1},
		}
		lang := emitcMinimalLang(names, 3, states)
		if _, err := EmitC("crlf_test", lang); err != nil {
			t.Fatalf("EmitC CRLF-like skip: %v", err)
		}
	})
}
