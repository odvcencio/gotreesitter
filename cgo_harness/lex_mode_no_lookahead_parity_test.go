//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
)

// TestRepairNoLookaheadLexModesMatchesPinnedC verifies that Go's
// repairNoLookaheadLexModes heuristic matches pinned C's
// ts_language_lex_mode_for_state on END_OF_NON_TERMINAL_EXTRA (0xFFFF) states
// across ordinary EOF-reduction grammars (facility, gitcommit, cooklang,
// doxygen, jsdoc) and non-terminal-extra grammars (scala, rust, rescript).
func TestRepairNoLookaheadLexModesMatchesPinnedC(t *testing.T) {
	langs := []string{
		"facility",
		"gitcommit",
		"cooklang",
		"doxygen",
		"jsdoc",
		"scala",
		"rust",
		"rescript",
	}
	totalStates := 0
	totalNoLook := 0
	for _, name := range langs {
		t.Run(name, func(t *testing.T) {
			entry := grammars.DetectLanguageByName(name)
			if entry == nil {
				t.Fatalf("missing grammar %q", name)
			}
			goLang := entry.Language()
			raw, err := cOracleRawLanguage(name)
			if err != nil {
				t.Fatalf("cOracleRawLanguage(%q): %v", name, err)
			}
			cStates := int(cOracleStateCount(raw))
			if int(goLang.StateCount) != cStates {
				t.Fatalf("%s state count Go=%d C=%d", name, goLang.StateCount, cStates)
			}
			if len(goLang.LexModes) < cStates {
				t.Fatalf("%s len(LexModes)=%d < state_count=%d", name, len(goLang.LexModes), cStates)
			}
			diffs := 0
			noLook := 0
			for s := 0; s < cStates; s++ {
				cLex, _ := cOracleLexModeForState(raw, uint16(s))
				cNoLook := cLex == 0xFFFF
				goNoLook := goLang.LexModes[s].LexStateIndex() == ^uint32(0)
				if cNoLook {
					noLook++
				}
				if cNoLook != goNoLook {
					if diffs < 10 {
						t.Errorf("%s state %d: Go noLookahead=%v (lex=%d), C noLookahead=%v (lex=%d)",
							name, s, goNoLook, goLang.LexModes[s].LexStateIndex(), cNoLook, cLex)
					}
					diffs++
				}
			}
			totalStates += cStates
			totalNoLook += noLook
			t.Logf("%s: checked=%d states, c_no_lookahead=%d, diffs=%d", name, cStates, noLook, diffs)
		})
	}
	t.Logf("total pinned lex states checked=%d, c_no_lookahead=%d", totalStates, totalNoLook)
}
