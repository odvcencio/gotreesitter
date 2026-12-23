//go:build (!grammar_subset || grammar_subset_caddy) && !gotreesitter_no_copyleft

package grammarruntime

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// TestCaddyDeserializeCapsIndentDepth pins tree-sitter-caddy commit f784fd1
// (MAX_INDENT_DEPTH): a serialized checkpoint that claims more indent levels
// than caddyMaxIndentDepth must restore at most caddyMaxIndentDepth-1
// entries, matching tree_sitter_caddy_external_scanner_deserialize's capped
// loop. Before the port this loop pushed every byte of buf unconditionally,
// so a crafted incremental-edit checkpoint could grow the in-memory stack
// without bound.
func TestCaddyDeserializeCapsIndentDepth(t *testing.T) {
	scanner := caddyExternalScanner{}
	state := &caddyScannerState{}

	buf := make([]byte, caddyMaxIndentDepth*2)
	for i := range buf {
		buf[i] = byte(i%250 + 1)
	}

	scanner.Deserialize(state, buf)

	if got, want := len(state.indents), caddyMaxIndentDepth; got != want {
		t.Fatalf("len(state.indents) = %d, want %d (base level 0 plus %d restored levels)", got, want, caddyMaxIndentDepth-1)
	}
	if state.indents[0] != 0 {
		t.Fatalf("state.indents[0] = %d, want 0 (base level)", state.indents[0])
	}

	// A buffer within the cap restores every byte, unaffected by the guard.
	small := &caddyScannerState{}
	scanner.Deserialize(small, []byte{1, 2, 3})
	if got, want := len(small.indents), 4; got != want {
		t.Fatalf("len(small.indents) = %d, want %d", got, want)
	}
}

// caddyIndentProbeLanguage is a minimal hand-built grammar used only to
// drive caddyExternalScanner.Scan through the real gotreesitter.Parser and
// ExternalLexer machinery. tree-sitter-caddy's shipped grammar.json declares
// _newline/_indent/_dedent as externals but no production ever references
// them (verified against src/grammar.json and src/parser.c at both
// 9b3fde99d3d7 and 2b0dd9066900), so valid_symbols[INDENT] and
// valid_symbols[DEDENT] are always false for the real caddy.bin: the
// MAX_INDENT_DEPTH cap this file ports is unreachable through the shipped
// grammar for any input. This probe grammar accepts an arbitrary run of
// newline/indent/dedent tokens (list -> token | list token) purely so the
// port's cap logic can be exercised end to end with a real ExternalLexer.
func caddyIndentProbeLanguage() *gotreesitter.Language {
	const (
		symNewline gotreesitter.Symbol = 1
		symIndent  gotreesitter.Symbol = 2
		symDedent  gotreesitter.Symbol = 3
		symSpaces  gotreesitter.Symbol = 4
		symList    gotreesitter.Symbol = 5
	)
	return &gotreesitter.Language{
		Name:               "caddy_indent_probe",
		SymbolCount:        6,
		TokenCount:         5,
		ExternalTokenCount: 3,
		StateCount:         5,
		ProductionIDCount:  2,
		InitialState:       1,

		SymbolNames: []string{"EOF", "_newline", "_indent", "_dedent", "spaces", "list"},
		SymbolMetadata: []gotreesitter.SymbolMetadata{
			{Name: "EOF", Visible: false, Named: false},
			{Name: "_newline", Visible: true, Named: false},
			{Name: "_indent", Visible: true, Named: false},
			{Name: "_dedent", Visible: true, Named: false},
			{Name: "spaces", Visible: false, Named: false},
			{Name: "list", Visible: true, Named: true},
		},
		FieldNames: []string{""},

		ExternalSymbols: []gotreesitter.Symbol{symNewline, symIndent, symDedent},
		ExternalLexStates: [][]bool{
			nil,
			{true, true, true},
		},

		ParseActions: []gotreesitter.ParseActionEntry{
			{Actions: nil}, // 0: error
			{Actions: []gotreesitter.ParseAction{{Type: gotreesitter.ParseActionShift, State: 2}}},                                         // 1: shift token -> S2
			{Actions: []gotreesitter.ParseAction{{Type: gotreesitter.ParseActionReduce, Symbol: symList, ChildCount: 1, ProductionID: 0}}}, // 2: reduce list -> token
			{Actions: []gotreesitter.ParseAction{{Type: gotreesitter.ParseActionShift, State: 4}}},                                         // 3: shift token -> S4
			{Actions: []gotreesitter.ParseAction{{Type: gotreesitter.ParseActionAccept}}},                                                  // 4: accept
			{Actions: []gotreesitter.ParseAction{{Type: gotreesitter.ParseActionReduce, Symbol: symList, ChildCount: 2, ProductionID: 1}}}, // 5: reduce list -> list token
		},

		// Columns: EOF, _newline, _indent, _dedent, spaces, list (goto target state).
		ParseTable: [][]uint16{
			{0, 0, 0, 0, 0, 0}, // S0: error state
			{0, 1, 1, 1, 1, 3}, // S1 (initial): shift token->S2; goto list->S3
			{2, 2, 2, 2, 2, 0}, // S2: reduce list->token on any lookahead
			{4, 3, 3, 3, 3, 0}, // S3: accept on EOF; shift token->S4
			{5, 5, 5, 5, 5, 0}, // S4: reduce list->list token on any lookahead
		},

		LexModes: []gotreesitter.LexMode{
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 1},
			{LexState: 0, ExternalLexState: 1},
			{LexState: 0, ExternalLexState: 1},
			{LexState: 0, ExternalLexState: 1},
		},
		LexStates: []gotreesitter.LexState{
			// Consume runs of spaces as a regular token after the zero-width
			// _indent/_dedent external tokens (C/src/scanner.c:119-120).
			{
				AcceptToken: 0,
				Default:     -1,
				EOF:         -1,
				Transitions: []gotreesitter.LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 1},
				},
			},
			{
				AcceptToken: symSpaces,
				Default:     -1,
				EOF:         -1,
				Transitions: []gotreesitter.LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 1},
				},
			},
		},
	}
}

// TestCaddyScanCapsIndentDepthUnderProbeGrammar verifies both:
//  1. Through caddyIndentProbeLanguage and gotreesitter.Parser, the 1-byte
//     checkpoint format admits 255 strictly-increasing indent levels (1..255
//     spaces) cleanly, and fails closed with "external scanner checkpoint
//     incomplete" at 256 spaces where the high byte would be lost.
//  2. Directly driving caddyExternalScanner.Scan across caddyMaxIndentDepth+200
//     strictly-increasing levels (without checkpoint wrap-around masking it)
//     enforces tree-sitter-caddy commit f784fd1's MAX_INDENT_DEPTH cap at
//     caddyMaxIndentDepth, and serializing the capped stack reports
//     CheckpointIncomplete() == true.
//
// See caddyIndentProbeLanguage's doc comment for why this cannot be driven
// through the real, shipped caddy grammar: _indent/_dedent are declared
// externals with no referencing production, so valid_symbols[INDENT] is
// always false there.
func TestCaddyScanCapsIndentDepthUnderProbeGrammar(t *testing.T) {
	lang := caddyIndentProbeLanguage()

	bound := caddyExternalScanner{}.ExternalScannerForLanguage(lang)
	var peakIndentsLen int
	lang.ExternalScanner = peakTrackingCaddyScanner{inner: bound, peak: &peakIndentsLen}

	var src strings.Builder
	for i := 1; i <= 255; i++ {
		src.WriteString(strings.Repeat(" ", i))
		src.WriteString("\n")
	}

	tree, err := gotreesitter.NewParser(lang).Parse([]byte(src.String()))
	if err != nil {
		t.Fatalf("parse 255 indents: %v", err)
	}
	if tree == nil {
		t.Fatal("parse 255 indents returned nil tree")
	}
	defer tree.Release()
	if tree.RootNode().HasError() {
		t.Fatal("probe grammar parse of 255 indents unexpectedly produced an error tree")
	}
	if got, want := peakIndentsLen, 256; got != want {
		t.Fatalf("peak len(state.indents) for 255 indents = %d, want %d", got, want)
	}

	src.WriteString(strings.Repeat(" ", 256))
	src.WriteString("\n")
	overflowTree, overflowErr := gotreesitter.NewParser(lang).Parse([]byte(src.String()))
	if overflowTree != nil {
		overflowTree.Release()
		t.Fatal("parse 256 indents unexpectedly returned a tree")
	}
	if overflowErr == nil || !strings.Contains(overflowErr.Error(), "external scanner checkpoint incomplete") {
		t.Fatalf("parse 256 indents err = %v, want external scanner checkpoint incomplete", overflowErr)
	}

	// Direct Scan cap check (upstream commit f784fd1: MAX_INDENT_DEPTH).
	payload := bound.Create()
	defer bound.Destroy(payload)
	valid := []bool{true, true, true}
	for i := 1; i <= caddyMaxIndentDepth+200; i++ {
		lexer := newPortParityLexer([]byte(strings.Repeat(" ", i)+"\n"), 0, 0, 0)
		got := bound.Scan(payload, lexer, valid)
		want := i < caddyMaxIndentDepth
		if got != want {
			t.Fatalf("Scan(indent=%d) = %t, want %t (len=%d)", i, got, want, len(payload.(*caddyScannerState).indents))
		}
	}
	state := payload.(*caddyScannerState)
	if got, want := len(state.indents), caddyMaxIndentDepth; got != want {
		t.Fatalf("len(state.indents) = %d, want exactly %d (MAX_INDENT_DEPTH cap reached, not exceeded)", got, want)
	}
	bound.Serialize(payload, make([]byte, 1024))
	if !state.CheckpointIncomplete() {
		t.Fatal("serializing capped caddy indent stack did not set CheckpointIncomplete() = true")
	}
}

// peakTrackingCaddyScanner wraps a bound caddyExternalScanner and records the
// largest len(state.indents) observed across every live payload during a
// parse, so the test above can assert the cap holds even across an internal
// restart-from-scratch attempt.
type peakTrackingCaddyScanner struct {
	inner gotreesitter.ExternalScanner
	peak  *int
}

func (c peakTrackingCaddyScanner) Create() any         { return c.inner.Create() }
func (c peakTrackingCaddyScanner) Destroy(payload any) { c.inner.Destroy(payload) }
func (c peakTrackingCaddyScanner) Serialize(payload any, buf []byte) int {
	return c.inner.Serialize(payload, buf)
}
func (c peakTrackingCaddyScanner) Deserialize(payload any, buf []byte) {
	c.inner.Deserialize(payload, buf)
}
func (c peakTrackingCaddyScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	ok := c.inner.Scan(payload, lexer, validSymbols)
	if s, isState := payload.(*caddyScannerState); isState && len(s.indents) > *c.peak {
		*c.peak = len(s.indents)
	}
	return ok
}
