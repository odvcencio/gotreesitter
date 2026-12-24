// Package querylangtest builds the *query.Language view that tests check
// against the pinned C oracle.
//
// It must not be imported by non-test code: production builds its view in
// ccoreQueryLanguageFor (internal/engine/ccore_bind.go), and this package
// exists only so parity tests can build the same view. The builder below
// must stay equal to ccoreQueryLanguageFor in every field, except that it gets
// the parse tables at once and not from LoadTables; when that function changes,
// change ForLanguage to match.
package querylangtest

import (
	"slices"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/langtables"
	"github.com/odvcencio/gotreesitter/internal/query"
)

// ForLanguage builds the *query.Language for l over tables, matching
// production's ccoreQueryLanguageFor (internal/engine/ccore_bind.go) field
// for field, including its supertype rule: a symbol is a supertype when its
// metadata says so or when SupertypeSymbols lists it. The two must
// stay equal; ccoreQueryLanguageFor is unexported behind the root Language
// facade, so tests cannot call it directly.
func ForLanguage(l *gotreesitter.Language, tables *ccore.Tables) *query.Language {
	if l == nil {
		return nil
	}
	lang := langtables.Fields(l)
	meta := make([]query.SymbolMetadata, len(lang.SymbolMetadata))
	for i, m := range lang.SymbolMetadata {
		meta[i] = query.SymbolMetadata{
			Visible:   m.Visible,
			Named:     m.Named,
			Supertype: m.Supertype || slices.Contains(l.SupertypeSymbols, gotreesitter.Symbol(i)),
		}
	}
	var ntAlias [][]uint16
	if len(lang.NonTerminalAliasMap) > 0 {
		ntAlias = make([][]uint16, len(lang.NonTerminalAliasMap))
		for i, row := range lang.NonTerminalAliasMap {
			if len(row) == 0 {
				continue
			}
			r := make([]uint16, len(row))
			for j, s := range row {
				r[j] = uint16(s)
			}
			ntAlias[i] = r
		}
	}
	var aliasSeq [][]uint16
	if len(lang.AliasSequences) > 0 {
		aliasSeq = make([][]uint16, len(lang.AliasSequences))
		for i, row := range lang.AliasSequences {
			if len(row) == 0 {
				continue
			}
			r := make([]uint16, len(row))
			for j, s := range row {
				r[j] = uint16(s)
			}
			aliasSeq[i] = r
		}
	}
	fieldEntries := make([]query.FieldEntry, len(lang.FieldMapEntries))
	for i, e := range lang.FieldMapEntries {
		fieldEntries[i] = query.FieldEntry{
			FieldID:    uint16(e.FieldID),
			ChildIndex: e.ChildIndex,
			Inherited:  e.Inherited,
		}
	}
	var primary []uint32
	if len(lang.PrimaryStateIDs) > 0 {
		primary = make([]uint32, len(lang.PrimaryStateIDs))
		for i, s := range lang.PrimaryStateIDs {
			primary[i] = uint32(s)
		}
	}
	var superEntries []uint16
	if len(lang.SupertypeMapEntries) > 0 {
		superEntries = make([]uint16, len(lang.SupertypeMapEntries))
		for i, s := range lang.SupertypeMapEntries {
			superEntries[i] = uint16(s)
		}
	}
	return &query.Language{
		ABIVersion:          lang.LanguageVersion,
		SymbolCount:         lang.SymbolCount,
		TokenCount:          lang.TokenCount,
		StateCount:          lang.StateCount,
		FieldCount:          lang.FieldCount,
		SymbolNames:         lang.SymbolNames,
		SymbolMetadata:      meta,
		FieldNames:          lang.FieldNames,
		NonTerminalAliasMap: ntAlias,
		AliasSequences:      aliasSeq,
		FieldMapSlices:      lang.FieldMapSlices,
		FieldMapEntries:     fieldEntries,
		PrimaryStateIDs:     primary,
		SupertypeMapSlices:  lang.SupertypeMapSlices,
		SupertypeMapEntries: superEntries,
		Tables:              tables,
	}
}
