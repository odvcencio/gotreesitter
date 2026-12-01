package grammargen

import (
	"fmt"
	"sort"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/tablebuild"
)

// TableBuilderTreeSitter selects internal/tablebuild, which builds the tables
// the way the tree-sitter generator (release v0.27.1) builds them, in place
// of the legacy passes (Normalize, the LR builder and the lexer builder).
// The grammar's JSON text (ExportGrammarJSON) is the whole input: the
// builder reads no other field of Grammar, and a build never falls back to the
// legacy passes.
const TableBuilderTreeSitter = "tree-sitter"

// tableBuilderABI is the language ABI that the tree-sitter builder writes.
const tableBuilderABI = tablebuild.ABIVersionMax

// generateWithTableBuilder is generateWithReportCtx for a grammar whose
// TableBuilder is set. It fails on a builder that it does not know.
func generateWithTableBuilder(g *Grammar, opts reportBuildOptions) (*GenerateReport, error) {
	if g.TableBuilder != TableBuilderTreeSitter {
		return nil, fmt.Errorf("unknown table builder %q", g.TableBuilder)
	}
	if g.EnableLRSplitting {
		return nil, fmt.Errorf("the tree-sitter table builder has no LR split option; drop -lr-split")
	}
	text, err := ExportGrammarJSON(g)
	if err != nil {
		return nil, fmt.Errorf("export grammar.json: %w", err)
	}
	var lang *gotreesitter.Language
	if g.TableBuilderExactEOF {
		lang, err = tablebuild.BuildLanguageExactEOF(text, g.Name, tableBuilderABI)
	} else {
		lang, err = tablebuild.BuildLanguage(text, g.Name, tableBuilderABI)
	}
	if err != nil {
		return nil, fmt.Errorf("tablebuild: %w", err)
	}
	lang.WantsForest = g.WantsForest
	lang.Metadata = gotreesitter.LanguageMetadata{MajorVersion: g.Version[0], MinorVersion: g.Version[1], PatchVersion: g.Version[2]}
	finishBlobLanguage(lang)
	// The runtime's recovery gate reads the tables. The blob records only the
	// capability, as cmd/ts2go does for a parser.c: the default-on decision
	// depends on the scanner that the registry attaches, and the embedded
	// loader makes it again at load time (grammars/runtime/embedded_loader.go).
	gotreesitter.CertifyCRecoveryCostCompetition(lang)
	lang.CRecoveryCostCompetitionEnabledByDefault = false
	report := &GenerateReport{
		Language:    lang,
		SymbolCount: int(lang.SymbolCount),
		StateCount:  int(lang.StateCount),
		TokenCount:  int(lang.TokenCount),
	}
	if opts.includeBlob {
		blob, err := encodeLanguageBlob(lang)
		if err != nil {
			return nil, fmt.Errorf("encode: %w", err)
		}
		report.Blob = blob
	}
	return report, nil
}

// finishBlobLanguage gives the Language of a table build the shape that
// cmd/ts2go gives the Language of a parser.c before it encodes a blob, so
// that a blob built from the same tables decodes to the same Language:
//
//   - adjacent lex ranges with one target merge (cmd/ts2go/compact.go: fn
//     compactTransitions; the C text spells each range apart, and the merge
//     changes no step);
//   - generated repeat helpers are marked (InferGeneratedRepeatAuxMetadata,
//     which the loader also runs);
//   - the primary state ids are left out: no runtime code reads them (the C
//     emitter reads them from a Language that holds them, and the layout
//     check of internal/tablebuild compares them before this step).
func finishBlobLanguage(lang *gotreesitter.Language) {
	for i := range lang.LexStates {
		lang.LexStates[i].Transitions = mergeLexRanges(lang.LexStates[i].Transitions)
	}
	for i := range lang.KeywordLexStates {
		lang.KeywordLexStates[i].Transitions = mergeLexRanges(lang.KeywordLexStates[i].Transitions)
	}
	gotreesitter.InferGeneratedRepeatAuxMetadata(lang)
	lang.ConflictPolicies = repetitionShiftPolicies(lang)
	lang.PrimaryStateIDs = nil
}

// repetitionShiftPolicies gives the conflict policies that cmd/ts2go infers
// from the parse table of a parser.c (cmd/ts2go/extract.go: fn
// extractConflictPolicies, fn conflictPolicyForExtractedActionRow; and
// cmd/ts2go/embedded.go: fn buildConflictPolicies). A terminal cell whose
// action list is one repetition shift and one or more reduces, none of them an
// extra, gets a repetition-shift policy that names the reduced symbols; a
// cell that reduces a generated repeat helper gets none. The policies are in
// the order of (state, lookahead).
func repetitionShiftPolicies(lang *gotreesitter.Language) []gotreesitter.ConflictPolicy {
	if lang == nil || lang.TokenCount == 0 || len(lang.ParseActions) == 0 {
		return nil
	}
	tokens := int(lang.TokenCount)
	var policies []gotreesitter.ConflictPolicy
	visit := func(state, lookahead, actionIndex int) {
		if lookahead >= tokens || actionIndex == 0 || actionIndex >= len(lang.ParseActions) {
			return
		}
		actions := lang.ParseActions[actionIndex].Actions
		if len(actions) < 2 {
			return
		}
		shifts, reduces := 0, 0
		reduced := map[gotreesitter.Symbol]struct{}{}
		for _, a := range actions {
			switch a.Type {
			case gotreesitter.ParseActionShift:
				if shifts > 0 || !a.Repetition || a.Extra {
					return
				}
				shifts++
			case gotreesitter.ParseActionReduce:
				reduces++
				reduced[a.Symbol] = struct{}{}
			default:
				return
			}
		}
		if shifts == 0 || reduces == 0 {
			return
		}
		symbols := make([]gotreesitter.Symbol, 0, len(reduced))
		for sym := range reduced {
			if int(sym) < len(lang.SymbolMetadata) && lang.SymbolMetadata[sym].GeneratedRepeatAux {
				return
			}
			symbols = append(symbols, sym)
		}
		sort.Slice(symbols, func(i, j int) bool { return symbols[i] < symbols[j] })
		policies = append(policies, gotreesitter.ConflictPolicy{
			State:         gotreesitter.StateID(state),
			Lookahead:     gotreesitter.Symbol(lookahead),
			Kind:          gotreesitter.ConflictPolicyRepetitionShift,
			ReduceSymbols: symbols,
		})
	}
	for state, row := range lang.ParseTable {
		for lookahead := 0; lookahead < len(row) && lookahead < tokens; lookahead++ {
			visit(state, lookahead, int(row[lookahead]))
		}
	}
	table := lang.SmallParseTable
	for smallIdx, offset := range lang.SmallParseTableMap {
		state := int(lang.LargeStateCount) + smallIdx
		if int(offset) >= len(table) {
			continue
		}
		pos := int(offset) + 1
		for i := uint16(0); i < table[offset]; i++ {
			if pos+1 >= len(table) {
				break
			}
			actionIndex, symbolCount := int(table[pos]), int(table[pos+1])
			pos += 2
			for j := 0; j < symbolCount && pos < len(table); j++ {
				visit(state, int(table[pos]), actionIndex)
				pos++
			}
		}
	}
	sort.SliceStable(policies, func(i, j int) bool {
		if policies[i].State != policies[j].State {
			return policies[i].State < policies[j].State
		}
		return policies[i].Lookahead < policies[j].Lookahead
	})
	return policies
}

func mergeLexRanges(ts []gotreesitter.LexTransition) []gotreesitter.LexTransition {
	if len(ts) == 0 {
		return ts
	}
	merged := make([]gotreesitter.LexTransition, 0, len(ts))
	for _, tr := range ts {
		if n := len(merged); n > 0 {
			prev := merged[n-1]
			if prev.NextState == tr.NextState && prev.Skip == tr.Skip && prev.Hi < tr.Lo && prev.Hi+1 == tr.Lo {
				merged[n-1].Hi = tr.Hi
				continue
			}
		}
		merged = append(merged, tr)
	}
	return merged
}
