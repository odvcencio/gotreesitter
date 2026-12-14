package grammargen

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// emitcValidateBase builds a minimal Language that EmitC accepts, for
// mutating one table at a time in the validation tests below.
func emitcValidateBase() *gotreesitter.Language {
	names := []string{"", "a_tok", "root"}
	return emitcMinimalLang(names, 2, []gotreesitter.LexState{
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
		{AcceptToken: 1, Default: -1, EOF: -1},
	})
}

func emitcBlankLexStates(n int) []gotreesitter.LexState {
	states := make([]gotreesitter.LexState, n)
	for i := range states {
		states[i] = gotreesitter.LexState{Default: -1, EOF: -1}
	}
	return states
}

// A real main lex state 65535 collides with the C runtime's
// (uint16_t)-1 "no lex state" sentinel (C/parser.c:485,511): it must be
// rejected, while a main table of 65535 states naming index 65534 (the
// largest real index) is accepted.
func TestEmitCRejectsLexStateSentinel(t *testing.T) {
	lang := emitcValidateBase()
	lang.LexStates = emitcBlankLexStates(65535)
	lang.LexModes[0].SetLexStateIndex(65534)
	if err := validateCRuntimeTables(lang); err != nil {
		t.Errorf("lex state 65534 in a 65535-state main table rejected: %v", err)
	}

	lang = emitcValidateBase()
	lang.LexStates = emitcBlankLexStates(65536)
	lang.LexModes[0].SetLexStateIndex(65535)
	code, err := EmitC("lex_sentinel_test", lang)
	if err == nil {
		t.Fatalf("EmitC accepted real lex state 65535 (the no-lex-state sentinel), emitted %d bytes", len(code))
	}
	if !strings.Contains(err.Error(), "lex mode 0 lex state index 65535") || !strings.Contains(err.Error(), "is the C no-lex-state sentinel") {
		t.Errorf("error should name lex state 65535 as the sentinel, got: %v", err)
	}
	if code != "" {
		t.Errorf("EmitC returned %d bytes of source on rejection", len(code))
	}

	// Only 65535 itself is the sentinel; larger indices do not fit the
	// 16-bit TSStateId field and must be reported as such, not as the sentinel.
	lang = emitcValidateBase()
	lang.LexModes[0].SetLexStateIndex(70000)
	code, err = EmitC("lex_sentinel_test", lang)
	if err == nil {
		t.Fatalf("EmitC accepted real lex state 70000, emitted %d bytes", len(code))
	}
	if !strings.Contains(err.Error(), "lex mode 0 lex state index 70000") || !strings.Contains(err.Error(), "does not fit in uint16_t") || strings.Contains(err.Error(), "is the C no-lex-state sentinel") {
		t.Errorf("error should say lex state 70000 does not fit in uint16_t (not the sentinel), got: %v", err)
	}
	if code != "" {
		t.Errorf("EmitC returned %d bytes of source on rejection", len(code))
	}

	lang = emitcValidateBase()
	lang.LexStates = emitcBlankLexStates(65536)
	lang.LexModes[0].SetLexStateIndex(0)
	if err := validateCRuntimeTables(lang); err == nil || !strings.Contains(err.Error(), "lex") || !strings.Contains(err.Error(), "65536") {
		t.Errorf("65536 main lex states not rejected by name: %v", err)
	}
}

// Tables that would emit C the runtime misreads, that does not compile, or
// that panics the emitter must be rejected by name instead. One case per
// invalid table.
func TestEmitCRejectsInvalidRuntimeTables(t *testing.T) {
	if _, err := EmitC("validate_test", emitcValidateBase()); err != nil {
		t.Fatalf("base lang must emit: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*gotreesitter.Language)
		want   string
	}{
		{"field map slices beyond production ids", func(l *gotreesitter.Language) {
			l.FieldNames = []string{"", "f"}
			l.FieldMapEntries = []gotreesitter.FieldMapEntry{{FieldID: 1}}
			l.FieldMapSlices = [][2]uint16{{0, 0}, {0, 0}, {0, 1}}
			l.ProductionIDCount = 1
		}, "field map slices"},
		{"small parse table map short", func(l *gotreesitter.Language) {
			l.StateCount = 4
			l.LexModes = make([]gotreesitter.LexMode, l.StateCount)
			for i := range l.LexModes {
				l.LexModes[i].SetLexStateIndex(0)
			}
			l.SmallParseTable = []uint16{0}
			l.SmallParseTableMap = []uint32{0}
		}, "small parse table map"},
		{"parse table empty for large states", func(l *gotreesitter.Language) {
			l.ParseTable = nil
		}, "parse table"},
		{"symbol metadata longer than names", func(l *gotreesitter.Language) {
			l.SymbolMetadata = append(l.SymbolMetadata, gotreesitter.SymbolMetadata{})
		}, "symbol metadata"},
		{"symbol metadata shorter than names", func(l *gotreesitter.Language) {
			l.SymbolMetadata = l.SymbolMetadata[:len(l.SymbolMetadata)-1]
		}, "symbol metadata"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lang := emitcValidateBase()
			tc.mutate(lang)
			code, err := EmitC("validate_test", lang) // must not panic
			if err == nil {
				t.Fatalf("EmitC accepted %s, emitted %d bytes", tc.name, len(code))
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error should name %q, got: %v", tc.want, err)
			}
			if code != "" {
				t.Errorf("EmitC returned %d bytes of source on rejection", len(code))
			}
		})
	}
}

// LargeStateCount == 0 with states present is a valid table (every state
// is small, and C/language.h:86-100 reads parse_table only for a state
// below large_state_count): EmitC must emit it without referencing the
// undefined ts_parse_table, not reject it.
func TestEmitCNoLargeStatesOmitsParseTableReference(t *testing.T) {
	lang := emitcValidateBase()
	lang.LargeStateCount = 0
	lang.ParseTable = nil
	lang.SmallParseTable = []uint16{0, 0}
	lang.SmallParseTableMap = []uint32{0, 1}
	code, err := EmitC("no_large_test", lang)
	if err != nil {
		t.Fatalf("EmitC rejected LargeStateCount=0 all-small table: %v", err)
	}
	if strings.Contains(code, "&ts_parse_table[0][0]") {
		t.Errorf("output references undefined ts_parse_table with no large states")
	}
	if strings.Contains(code, "static const uint16_t ts_parse_table[") {
		t.Errorf("output defines ts_parse_table with no large states")
	}
	if !strings.Contains(code, ".small_parse_table = ts_small_parse_table,") {
		t.Errorf("output should reference the small parse table")
	}
}

// Two lex modes sharing an ordinary start state must agree on the
// after-whitespace start, including one mode having none: the explicit
// and terminal skip routes would otherwise restart in different modes.
func TestEmitCRejectsSharedStartAfterWhitespaceDisagreement(t *testing.T) {
	names := []string{"", "x_tok", "y_tok", "root"}
	states := []gotreesitter.LexState{
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{
			{Lo: ' ', Hi: ' ', NextState: 0, Skip: true},
			{Lo: 'x', Hi: 'x', NextState: 1},
			{Lo: '\r', Hi: '\r', NextState: 2},
		}},
		{AcceptToken: 1, Default: -1, EOF: -1},
		{Skip: true, Default: -1, EOF: -1},
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{
			{Lo: ' ', Hi: ' ', NextState: 3, Skip: true},
			{Lo: 'y', Hi: 'y', NextState: 4},
		}},
		{AcceptToken: 2, Default: -1, EOF: -1},
	}
	build := func(firstAfterWS, secondAfterWS bool) *gotreesitter.Language {
		lang := emitcMinimalLang(names, 3, states)
		lang.LexModes[0].SetLexStateIndex(0)
		lang.LexModes[1].SetLexStateIndex(0)
		if firstAfterWS {
			lang.LexModes[0].SetAfterWhitespaceLexStateIndex(3)
		}
		if secondAfterWS {
			lang.LexModes[1].SetAfterWhitespaceLexStateIndex(3)
		}
		return lang
	}
	if _, err := EmitC("shared_start_test", build(false, false)); err != nil {
		t.Fatalf("modes sharing a start with no after-whitespace start must emit: %v", err)
	}
	for _, tc := range []struct {
		name   string
		first  bool
		second bool
	}{
		{"none then some", false, true},
		{"some then none", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, err := EmitC("shared_start_test", build(tc.first, tc.second))
			if err == nil {
				t.Fatalf("EmitC accepted shared ordinary start 0 with after-whitespace disagreement, emitted %d bytes", len(code))
			}
			if !strings.Contains(err.Error(), "sharing ordinary start 0") || !strings.Contains(err.Error(), "after-whitespace") {
				t.Errorf("error should name the shared start disagreement, got: %v", err)
			}
			if code != "" {
				t.Errorf("EmitC returned %d bytes of source on rejection", len(code))
			}
		})
	}
}
