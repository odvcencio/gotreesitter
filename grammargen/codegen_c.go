package grammargen

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/odvcencio/gotreesitter"
)

// GenerateC compiles a Grammar to a standard tree-sitter parser.c string.
// The output is compatible with tree-sitter's C runtime ABI 14/15 features
// that grammargen currently emits.
//
// Uses GenerateLanguageForC rather than GenerateLanguage: EmitC's lexer
// codegen (modeStartOf, see codegen_c.go) requires each lex mode's DFA
// states to occupy a contiguous, increasing index block, which
// GenerateLanguage's cross-mode LexState minimization does not preserve.
func GenerateC(g *Grammar) (string, error) {
	lang, err := GenerateLanguageForC(g)
	if err != nil {
		return "", fmt.Errorf("generate language: %w", err)
	}
	return EmitC(g.Name, lang)
}

// EmitC emits a parser.c string from a compiled Language struct.
func EmitC(name string, lang *gotreesitter.Language) (string, error) {
	if err := validateCExportName(name); err != nil {
		return "", err
	}
	if err := validateCSupertypeSurface(lang); err != nil {
		return "", err
	}
	if err := validateCRuntimeTables(lang); err != nil {
		return "", err
	}
	parseActionOffsets, err := cParseActionOffsets(lang)
	if err != nil {
		return "", err
	}
	// Deduplicated C identifiers per symbol id (defect: two distinct
	// same-text anonymous tokens must not collide into one enumerator).
	cNames := buildCSymbolNames(lang)
	var b strings.Builder

	emitHeader(&b, name, lang)
	emitSymbolEnum(&b, lang, cNames)
	emitFieldEnum(&b, lang)
	emitSymbolNames(&b, lang, cNames)
	emitSymbolMetadata(&b, lang, cNames)
	emitSymbolMap(&b, lang, cNames)
	emitFieldNames(&b, lang)
	emitFieldMaps(&b, lang)
	emitAliasSequences(&b, lang, cNames)
	emitNonTerminalAliasMap(&b, lang, cNames)
	emitParseActions(&b, lang, cNames)
	emitParseTable(&b, lang, parseActionOffsets, cNames)
	emitSmallParseTable(&b, lang, parseActionOffsets)
	emitLexModes(&b, lang)
	emitPrimaryStateIDs(&b, lang)
	emitReservedWords(&b, lang, cNames)
	emitSupertypes(&b, lang, cNames)
	mainLexOpts := lexEmitOptions{}
	mainLexOpts.skipStartByEntry, mainLexOpts.afterWSByStart = cSkipStartMappings(lang)
	emitLexFunctionEx(&b, "ts_lex", lang.LexStates, cNames, mainLexStartStates(lang), lang.LexerStateAcceptsEndBeforeEOF, mainLexOpts)
	if len(lang.KeywordLexStates) > 0 {
		// The keyword lexer is always invoked with state 0 (see
		// ts_parser__call_keyword_lex_fn), and keywords never synthesize EOF.
		emitLexFunctionEx(&b, "ts_lex_keywords", lang.KeywordLexStates, cNames, nil, nil, lexEmitOptions{})
	}
	if len(lang.ExternalSymbols) > 0 {
		emitExternalScanner(&b, name, lang, cNames)
	}
	emitLanguageExport(&b, name, lang)

	return b.String(), nil
}

// validateCExportName requires the grammar export suffix to be a nonempty
// portable ASCII identifier component. The suffix is used verbatim after the
// tree_sitter_ prefix (including the five external-scanner functions), so
// punctuation or non-ASCII bytes would emit invalid C; renaming silently
// would change the external scanner linkage contract, so reject instead.
// C/parser.h:134-142 (TSLexer / external scanner declarations in the
// TSLanguage struct) is the ABI surface these names must match.
func validateCExportName(name string) error {
	if name == "" {
		return fmt.Errorf("emit C: empty grammar export name")
	}
	for i, r := range name {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_'
		if !ok {
			return fmt.Errorf("emit C: grammar export name %q is not a portable ASCII identifier component (byte %d)", name, i)
		}
	}
	return nil
}

// cSkipStartMappings builds, from LexModes, the entry-state -> effective
// SKIP-restart mapping and the ordinary-start -> after-whitespace-start
// mapping. An ordinary start with a distinct after-whitespace start maps to
// the after-whitespace start (consuming trivia must not re-enable immediate
// tokens); an after-whitespace start maps to itself.
func cSkipStartMappings(lang *gotreesitter.Language) (map[int]int, map[int]int) {
	byEntry := make(map[int]int)
	afterWS := make(map[int]int)
	for _, mode := range lang.LexModes {
		o := mode.LexStateIndex()
		if o == ^uint32(0) {
			continue
		}
		eff := int(o)
		if a := mode.AfterWhitespaceLexStateIndex(); a != 0 && a != ^uint32(0) {
			eff = int(a)
			afterWS[int(o)] = eff
		}
		if _, ok := byEntry[int(o)]; !ok {
			byEntry[int(o)] = eff
		}
		if a := mode.AfterWhitespaceLexStateIndex(); a != 0 && a != ^uint32(0) {
			byEntry[int(a)] = int(a)
		}
	}
	return byEntry, afterWS
}

// buildCSymbolNames returns a C identifier for every symbol id, disambiguating
// collisions the way upstream tree-sitter does: the first symbol to claim a
// given identifier keeps it, and each subsequent symbol that would sanitize to
// the same identifier gets a numeric suffix (name2, name3, ...), bumped past
// any suffix already claimed by a DIFFERENT base. That second half matters:
// with a naive "base + occurrence count" suffix, three same-text-derived
// tokens — a plain `"` (base anon_sym_DQUOTE), a naturally-suffixed `"2`
// token (base anon_sym_DQUOTE2, unrelated text, coincidental collision), and
// token.immediate('"') (also base anon_sym_DQUOTE, occurrence 2 so its naive
// suffix is also anon_sym_DQUOTE2) — would have two symbols both landing on
// anon_sym_DQUOTE2, and the generated parser.c would fail to compile with
// "redeclaration of enumerator". buildCSymbolNames instead tracks every name
// already claimed by any symbol and keeps incrementing the suffix counter
// until the candidate is unclaimed, in the same index order the symbols are
// walked (so output stays deterministic).
func buildCSymbolNames(lang *gotreesitter.Language) []string {
	bases := make([]string, len(lang.SymbolNames))
	for i := range lang.SymbolNames {
		bases[i] = symbolToCName(lang.SymbolNames[i], i, lang)
	}
	return dedupeCIdentifiers(bases)
}

// dedupeCIdentifiers assigns distinct identifiers to sanitized bases:
// first claim keeps the base, later collisions get numeric suffixes bumped
// past every already-claimed name (see buildCSymbolNames).
func dedupeCIdentifiers(bases []string) []string {
	names := make([]string, len(bases))
	counts := make(map[string]int, len(bases))
	used := make(map[string]bool, len(bases))
	for i, base := range bases {
		counts[base]++
		n := counts[base]
		candidate := base
		if n > 1 {
			candidate = base + strconv.Itoa(n)
		}
		for used[candidate] {
			n++
			candidate = base + strconv.Itoa(n)
		}
		counts[base] = n
		names[i] = candidate
		used[candidate] = true
	}
	return names
}

// mainLexStartStates returns the set of lex-DFA states that a parser state can
// begin lexing from (the lex_state of every TSLexerMode). Only these "start"
// states synthesize the ts_builtin_sym_end token at end-of-input; a state that
// is only ever reached mid-token must instead report "no token" at EOF so a
// partial match becomes an error rather than a spurious end.
func mainLexStartStates(lang *gotreesitter.Language) map[int]bool {
	starts := make(map[int]bool, len(lang.LexModes))
	for _, mode := range lang.LexModes {
		if idx := mode.LexStateIndex(); idx != ^uint32(0) {
			starts[int(idx)] = true
		}
		if idx := mode.AfterWhitespaceLexStateIndex(); idx != 0 && idx != ^uint32(0) {
			starts[int(idx)] = true
		}
	}
	// State 0 is always a valid lexer entry point.
	starts[0] = true
	return starts
}

// sortedIntKeys returns the keys of m in ascending order.
func sortedIntKeys(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

// modeStartOf returns the mode-start state that owns DFA state i. Each lex
// mode's states occupy a contiguous, increasing block of indices (buildLexDFA
// appends every mode's states after the previous mode's), and modeStarts is
// the sorted list of every such block's starting index (see the call site's
// use of mainLexStartStates). The owning mode-start is therefore the greatest
// boundary that is <= i — this holds whether i is itself a mode-start state
// or an intermediate, mid-token state reached only from within its mode.
func modeStartOf(modeStarts []int, i int) int {
	idx := sort.SearchInts(modeStarts, i+1) - 1
	if idx < 0 {
		return 0
	}
	return modeStarts[idx]
}

// isUnusedParseActionSlot reports whether slot i of lang.ParseActions is an
// unreferenced padding slot in a sparsely offset-indexed table (as produced by
// internal/tablebuild and cmd/ts2go). Slot 0 is always the empty sentinel.
func isUnusedParseActionSlot(i int, entry gotreesitter.ParseActionEntry) bool {
	return i > 0 && len(entry.Actions) == 0 && !entry.Reusable
}

// cCanonicalParseActions returns the C-emission view of each action group:
// stable reductions first, then repetition shifts (which the pinned C
// runtime deliberately ignores, C/parser.c:1669), then the single distinct
// terminating action (shift/accept/recover). The pinned loop shifts and
// returns immediately (C/parser.c:1672-1687), so a shift-first group would
// never try its reductions; emitting reductions first lets C explore them.
// Groups with two distinct terminating actions or unknown action types
// cannot execute faithfully in C and are rejected. The caller's language
// is not mutated.
func cCanonicalParseActions(lang *gotreesitter.Language) ([][]gotreesitter.ParseAction, error) {
	out := make([][]gotreesitter.ParseAction, len(lang.ParseActions))
	for gi, entry := range lang.ParseActions {
		var reduces, reps []gotreesitter.ParseAction
		var term *gotreesitter.ParseAction
		for _, a := range entry.Actions {
			switch a.Type {
			case gotreesitter.ParseActionReduce:
				reduces = append(reduces, a)
			case gotreesitter.ParseActionShift:
				if a.Repetition {
					reps = append(reps, a)
					continue
				}
				if term != nil && *term != a {
					return nil, fmt.Errorf("emit C: parse action group %d has multiple distinct terminating shifts", gi)
				}
				cp := a
				term = &cp
			case gotreesitter.ParseActionAccept, gotreesitter.ParseActionRecover:
				if term != nil && *term != a {
					return nil, fmt.Errorf("emit C: parse action group %d has conflicting terminating actions", gi)
				}
				cp := a
				term = &cp
			default:
				return nil, fmt.Errorf("emit C: parse action group %d has unknown action type %d", gi, int(a.Type))
			}
		}
		group := make([]gotreesitter.ParseAction, 0, len(reduces)+len(reps)+1)
		group = append(group, reduces...)
		group = append(group, reps...)
		if term != nil {
			group = append(group, *term)
		}
		out[gi] = group
	}
	return out, nil
}

func cParseActionOffsets(lang *gotreesitter.Language) ([]uint16, error) {
	canonical, err := cCanonicalParseActions(lang)
	if err != nil {
		return nil, err
	}
	offsets := make([]uint16, len(lang.ParseActions))
	offset := 0
	for i, entry := range lang.ParseActions {
		if isUnusedParseActionSlot(i, entry) {
			continue
		}
		if offset > int(^uint16(0)) {
			return nil, fmt.Errorf("emit C: flattened parse actions exceed uint16 at group %d", i)
		}
		offsets[i] = uint16(offset)
		offset += 1 + len(canonical[i])
	}
	return offsets, nil
}

// maxAliasSequenceLength returns the value MAX_ALIAS_SEQUENCE_LENGTH must take:
// the length of the longest production (its child count), NOT merely the length
// of the longest alias-sequence row.
//
// The tree-sitter runtime reads ts_alias_sequences as a flat
// [PRODUCTION_ID_COUNT][MAX_ALIAS_SEQUENCE_LENGTH] array and indexes it as
// alias_sequences[production_id * max_alias_sequence_length + structural_child_index]
// for EVERY production whose production_id is non-zero — including productions
// that carry a field map but no alias, whose alias-sequence rows are all zeros.
// structural_child_index runs up to child_count-1, so if the stride is only as
// wide as the longest ALIAS row, a longer production reads past its own row into
// the next productions' rows and picks up their aliases as spurious ones (this
// is why a plain binder in `Rect(w, h)` was rendered as raw_string_literal_content:
// production 61 with 6 children read alias_sequences[61*3 + 4], which is
// production 62's aliased child). Sizing the stride to the longest production
// keeps every row self-contained and zero-padded.
func maxAliasSequenceLength(lang *gotreesitter.Language) int {
	maxLen := 0
	for _, row := range lang.AliasSequences {
		if len(row) > maxLen {
			maxLen = len(row)
		}
	}
	for _, entry := range lang.ParseActions {
		for _, action := range entry.Actions {
			if action.Type == gotreesitter.ParseActionReduce && int(action.ChildCount) > maxLen {
				maxLen = int(action.ChildCount)
			}
		}
	}
	return maxLen
}

func cParseTableValue(lang *gotreesitter.Language, actionOffsets []uint16, symbol int, value uint16) uint16 {
	if symbol >= int(lang.TokenCount) || value == 0 {
		return value
	}
	if int(value) >= len(actionOffsets) {
		return value
	}
	return actionOffsets[value]
}

func validateCSupertypeSurface(lang *gotreesitter.Language) error {
	if lang == nil {
		return fmt.Errorf("emit C: nil language")
	}
	hasSymbols := len(lang.SupertypeSymbols) > 0
	hasSlices := len(lang.SupertypeMapSlices) > 0
	hasEntries := len(lang.SupertypeMapEntries) > 0
	if !hasSymbols && !hasSlices && !hasEntries {
		return nil
	}
	if lang.LanguageVersion < 15 {
		return fmt.Errorf("emit C: supertype map requires ABI 15, got %d", lang.LanguageVersion)
	}
	if !hasSymbols || !hasSlices || !hasEntries {
		return fmt.Errorf("emit C: incomplete ABI-15 supertype surface")
	}
	for _, supertype := range lang.SupertypeSymbols {
		if int(supertype) >= len(lang.SymbolNames) || int(supertype) >= len(lang.SymbolMetadata) {
			return fmt.Errorf("emit C: supertype symbol %d outside symbol tables", supertype)
		}
		if !lang.SymbolMetadata[supertype].Supertype {
			return fmt.Errorf("emit C: symbol %d is in the supertype table without supertype metadata", supertype)
		}
		if int(supertype) >= len(lang.SupertypeMapSlices) {
			return fmt.Errorf("emit C: supertype map has %d slices for supertype symbol %d", len(lang.SupertypeMapSlices), supertype)
		}
		slice := lang.SupertypeMapSlices[supertype]
		end := int(slice[0]) + int(slice[1])
		if slice[1] == 0 || end > len(lang.SupertypeMapEntries) {
			return fmt.Errorf("emit C: invalid supertype slice for symbol %d: index=%d length=%d entries=%d", supertype, slice[0], slice[1], len(lang.SupertypeMapEntries))
		}
	}
	for _, subtype := range lang.SupertypeMapEntries {
		if int(subtype) >= len(lang.SymbolNames) {
			return fmt.Errorf("emit C: subtype symbol %d outside symbol names", subtype)
		}
	}
	return nil
}

func emitHeader(b *strings.Builder, name string, lang *gotreesitter.Language) {
	fmt.Fprintf(b, "#include <tree_sitter/parser.h>\n\n")
	fmt.Fprintf(b, "#if defined(__GNUC__) || defined(__clang__)\n")
	fmt.Fprintf(b, "#pragma GCC diagnostic push\n")
	fmt.Fprintf(b, "#pragma GCC diagnostic ignored \"-Wmissing-field-initializers\"\n")
	fmt.Fprintf(b, "#endif\n\n")

	maxAliasLen := maxAliasSequenceLength(lang)

	fmt.Fprintf(b, "#define LANGUAGE_VERSION %d\n", lang.LanguageVersion)
	fmt.Fprintf(b, "#define STATE_COUNT %d\n", lang.StateCount)
	fmt.Fprintf(b, "#define LARGE_STATE_COUNT %d\n", lang.LargeStateCount)
	aliasCount := 0
	if len(lang.SymbolNames) > int(lang.SymbolCount) {
		aliasCount = len(lang.SymbolNames) - int(lang.SymbolCount)
	}
	fmt.Fprintf(b, "#define SYMBOL_COUNT %d\n", lang.SymbolCount)
	fmt.Fprintf(b, "#define ALIAS_COUNT %d\n", aliasCount)
	fmt.Fprintf(b, "#define TOKEN_COUNT %d\n", lang.TokenCount)
	fmt.Fprintf(b, "#define EXTERNAL_TOKEN_COUNT %d\n", lang.ExternalTokenCount)
	fmt.Fprintf(b, "#define FIELD_COUNT %d\n", len(cFieldNames(lang)))
	if len(lang.SupertypeSymbols) > 0 {
		fmt.Fprintf(b, "#define SUPERTYPE_COUNT %d\n", len(lang.SupertypeSymbols))
	}
	if lang.MaxReservedWordSetSize > 0 {
		fmt.Fprintf(b, "#define MAX_RESERVED_WORD_SET_SIZE %d\n", lang.MaxReservedWordSetSize)
	}
	fmt.Fprintf(b, "#define MAX_ALIAS_SEQUENCE_LENGTH %d\n", maxAliasLen)
	fmt.Fprintf(b, "#define PRODUCTION_ID_COUNT %d\n\n", lang.ProductionIDCount)
}

func emitSymbolEnum(b *strings.Builder, lang *gotreesitter.Language, cNames []string) {
	fmt.Fprintf(b, "enum ts_symbol_identifiers {\n")
	for i := range lang.SymbolNames {
		if i == 0 {
			continue // ts_builtin_sym_end is implicit
		}
		fmt.Fprintf(b, "  %s = %d,\n", cNames[i], i)
	}
	fmt.Fprintf(b, "};\n\n")
}

// cFieldNames returns the grammar's field names in the order the C runtime
// requires. ts_language_field_id_for_name scans field_names in order and stops
// early when a name sorts after the one it looks for, so C field ids must follow
// the sorted names, as upstream tree-sitter assigns them. grammargen numbers
// fields in order of first appearance; cFieldIDs maps its ids to the C ids.
// Index 0 of Language.FieldNames is the empty "no field" slot and is excluded.
func cFieldNames(lang *gotreesitter.Language) []string {
	var names []string
	seen := make(map[string]bool)
	for i, name := range lang.FieldNames {
		if i == 0 || name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// cFieldIDs maps each Language field id to its C field id.
func cFieldIDs(lang *gotreesitter.Language) []int {
	position := make(map[string]int)
	for i, name := range cFieldNames(lang) {
		position[name] = i + 1
	}
	ids := make([]int, len(lang.FieldNames))
	for i, name := range lang.FieldNames {
		ids[i] = position[name]
	}
	return ids
}

// cFieldIdentifiers returns one valid, distinct C identifier per sorted C
// field id (aligned with cFieldNames), sanitized and collision-deduped the
// same way symbol names are. The original field string is preserved
// separately in ts_field_names (C/language.c:325-338 looks fields up by it).
func cFieldIdentifiers(lang *gotreesitter.Language) []string {
	names := cFieldNames(lang)
	bases := make([]string, len(names))
	for i, name := range names {
		bases[i] = "field_" + sanitizeCIdent(name)
	}
	return dedupeCIdentifiers(bases)
}

func emitFieldEnum(b *strings.Builder, lang *gotreesitter.Language) {
	idents := cFieldIdentifiers(lang)
	if len(idents) == 0 {
		return
	}
	fmt.Fprintf(b, "enum ts_field_identifiers {\n")
	for i, ident := range idents {
		fmt.Fprintf(b, "  %s = %d,\n", ident, i+1)
	}
	fmt.Fprintf(b, "};\n\n")
}

// cStringLiteral formats s as a C11 string literal. It writes a question mark
// as `\?`, so that two of them cannot start a trigraph, and uses 3-digit octal
// escapes for non-printable bytes so adjacent hex digits are never consumed as
// part of a \x escape.
func cStringLiteral(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '?':
			b.WriteString(`\?`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c >= 0x20 && c <= 0x7e {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, `\%03o`, c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func emitSymbolNames(b *strings.Builder, lang *gotreesitter.Language, cNames []string) {
	fmt.Fprintf(b, "static const char * const ts_symbol_names[] = {\n")
	for i, name := range lang.SymbolNames {
		fmt.Fprintf(b, "  [%s] = %s,\n", cNames[i], cStringLiteral(name))
	}
	fmt.Fprintf(b, "};\n\n")
}

func emitSymbolMetadata(b *strings.Builder, lang *gotreesitter.Language, cNames []string) {
	fmt.Fprintf(b, "static const TSSymbolMetadata ts_symbol_metadata[] = {\n")
	for i, meta := range lang.SymbolMetadata {
		fmt.Fprintf(b, "  [%s] = {\n", cNames[i])
		fmt.Fprintf(b, "    .visible = %s,\n", boolStr(meta.Visible))
		fmt.Fprintf(b, "    .named = %s,\n", boolStr(meta.Named))
		if meta.Supertype {
			fmt.Fprintf(b, "    .supertype = true,\n")
		}
		fmt.Fprintf(b, "  },\n")
	}
	fmt.Fprintf(b, "};\n\n")
}

func emitFieldNames(b *strings.Builder, lang *gotreesitter.Language) {
	names := cFieldNames(lang)
	if len(names) == 0 {
		return
	}
	idents := cFieldIdentifiers(lang)
	fmt.Fprintf(b, "static const char * const ts_field_names[] = {\n")
	fmt.Fprintf(b, "  [0] = NULL,\n")
	for i, name := range names {
		fmt.Fprintf(b, "  [%s] = %s,\n", idents[i], cStringLiteral(name))
	}
	fmt.Fprintf(b, "};\n\n")
}

// buildCFieldMaps remaps field ids to C's sorted order, re-sorts each
// production's run by (field_id, child_index, inherited), and interns
// identical remapped runs so shared runs reuse one offset (C/parser.h:35-38
// TSMapSlice index/length are uint16; C/language.h:255-257 dereferences
// them). Invalid slices/field ids and a new run that would start past
// 65535 are errors; a run starting at 65535 may extend beyond it.
func buildCFieldMaps(lang *gotreesitter.Language) ([][2]uint16, []gotreesitter.FieldMapEntry, error) {
	ids := cFieldIDs(lang)
	outSlices := make([][2]uint16, len(lang.FieldMapSlices))
	outEntries := make([]gotreesitter.FieldMapEntry, 0, len(lang.FieldMapEntries))
	intern := make(map[string]int)
	for prodID, slice := range lang.FieldMapSlices {
		if slice[1] == 0 {
			continue
		}
		start := int(slice[0])
		end := start + int(slice[1])
		if start < 0 || end > len(lang.FieldMapEntries) {
			return nil, nil, fmt.Errorf("emit C: field map slice for production %d (index=%d length=%d) extends beyond %d field map entries", prodID, slice[0], slice[1], len(lang.FieldMapEntries))
		}
		run := make([]gotreesitter.FieldMapEntry, 0, int(slice[1]))
		for _, entry := range lang.FieldMapEntries[start:end] {
			fid := int(entry.FieldID)
			if fid >= len(ids) {
				return nil, nil, fmt.Errorf("emit C: field map production %d names field id %d outside %d field names", prodID, fid, len(ids))
			}
			run = append(run, gotreesitter.FieldMapEntry{FieldID: gotreesitter.FieldID(ids[fid]), ChildIndex: entry.ChildIndex, Inherited: entry.Inherited})
		}
		sort.Slice(run, func(i, j int) bool {
			if run[i].FieldID != run[j].FieldID {
				return run[i].FieldID < run[j].FieldID
			}
			if run[i].ChildIndex != run[j].ChildIndex {
				return run[i].ChildIndex < run[j].ChildIndex
			}
			return !run[i].Inherited && run[j].Inherited
		})
		var key strings.Builder
		for _, e := range run {
			fmt.Fprintf(&key, "%d:%d:%t;", e.FieldID, e.ChildIndex, e.Inherited)
		}
		offset, ok := intern[key.String()]
		if !ok {
			if len(outEntries) > int(^uint16(0)) {
				return nil, nil, fmt.Errorf("emit C: field map entries exceed uint16 start offset at production %d", prodID)
			}
			offset = len(outEntries)
			intern[key.String()] = offset
			outEntries = append(outEntries, run...)
		}
		outSlices[prodID] = [2]uint16{uint16(offset), uint16(len(run))}
	}
	return outSlices, outEntries, nil
}

func emitFieldMaps(b *strings.Builder, lang *gotreesitter.Language) {
	if len(lang.FieldMapEntries) == 0 {
		return
	}
	outSlices, outEntries, err := buildCFieldMaps(lang)
	if err != nil {
		// EmitC validates via buildCFieldMaps before emitting; emit nothing
		// (and no dangling slices reference target) if reached directly.
		return
	}
	fmt.Fprintf(b, "static const TSMapSlice ts_field_map_slices[PRODUCTION_ID_COUNT] = {\n")
	for i, slice := range outSlices {
		if slice[0] != 0 || slice[1] != 0 {
			fmt.Fprintf(b, "  [%d] = {.index = %d, .length = %d},\n", i, slice[0], slice[1])
		}
	}
	fmt.Fprintf(b, "};\n\n")
	fmt.Fprintf(b, "static const TSFieldMapEntry ts_field_map_entries[] = {\n")
	for i, entry := range outEntries {
		fmt.Fprintf(b, "  [%d] = {.field_id = %d, .child_index = %d, .inherited = %s},\n",
			i, entry.FieldID, entry.ChildIndex, boolStr(entry.Inherited))
	}
	fmt.Fprintf(b, "};\n\n")
}

// emitAliasSequencesEnabled reports whether the grammar's alias-sequence
// surface is emitted. emitAliasSequences (the array definition) and
// emitLanguageExport (the .alias_sequences reference) MUST share this exact
// predicate, or the reference can name an array that was never declared
// ("use of undeclared identifier ts_alias_sequences").
//
// The predicate does not depend on whether the grammar has aliases. The
// runtime reads alias_sequences without a NULL check for every production
// whose production_id is non-zero (ts_language_alias_sequence and
// ts_language_alias_at), and a production that only carries a field map
// has a non-zero production_id. A grammar with fields and no aliases
// therefore still needs the zero-filled array, as upstream tree-sitter
// emits it. The array is only skipped when no production can index it.
func emitAliasSequencesEnabled(lang *gotreesitter.Language) bool {
	return lang.ProductionIDCount > 0 && maxAliasSequenceLength(lang) > 0
}

func emitAliasSequences(b *strings.Builder, lang *gotreesitter.Language, cNames []string) {
	if !emitAliasSequencesEnabled(lang) {
		return
	}

	fmt.Fprintf(b, "static const TSSymbol ts_alias_sequences[PRODUCTION_ID_COUNT][MAX_ALIAS_SEQUENCE_LENGTH] = {\n")
	rows := 0
	for i, row := range lang.AliasSequences {
		if len(row) == 0 {
			continue
		}
		hasNonZero := false
		for _, sym := range row {
			if sym != 0 {
				hasNonZero = true
				break
			}
		}
		if !hasNonZero {
			continue
		}
		fmt.Fprintf(b, "  [%d] = {\n", i)
		for j, sym := range row {
			if sym != 0 {
				fmt.Fprintf(b, "    [%d] = %s,\n", j, cNames[sym])
			}
		}
		fmt.Fprintf(b, "  },\n")
		rows++
	}
	if rows == 0 {
		// C11 has no empty initializer. Upstream writes the same placeholder.
		fmt.Fprintf(b, "  [0] = {0},\n")
	}
	fmt.Fprintf(b, "};\n\n")
}

// emitSymbolMap writes ts_symbol_map, the public symbol of each symbol. The
// runtime reads it without a NULL check in ts_node_symbol, in
// ts_language_symbol_for_name (which every query compilation calls), and in
// query analysis. A symbol that nodes can have maps to the first such symbol
// with the same name and namedness, as Node.Symbol does.
//
// Exception: a hidden symbol whose every production occurrence is
// aliased to one same target (and which has no dynamic alias-map row to
// override this) maps to that target. Two hidden nonterminals sharing the
// single alias "box" otherwise keep their hidden names in this fallback
// (C/language.h:266-279: a matching dynamic row overrides the public range;
// with no row, the range is wrong) and pinned C query analysis cannot find
// the "box" parent (C/query.c:1922-1928). The Go representation is
// unchanged: singleton alias rows stay omitted there.
func emitSymbolMap(b *strings.Builder, lang *gotreesitter.Language, cNames []string) {
	singleton := cSingletonAliasTargets(lang)
	fmt.Fprintf(b, "static const TSSymbol ts_symbol_map[] = {\n")
	for i, name := range lang.SymbolNames {
		public := gotreesitter.Symbol(i)
		if i < len(lang.SymbolMetadata) && (lang.SymbolMetadata[i].Visible || lang.SymbolMetadata[i].Supertype) {
			if sym, ok := lang.SymbolForName(name, lang.SymbolMetadata[i].Named); ok && int(sym) < len(cNames) {
				public = sym
			}
		}
		if tgt, ok := singleton[i]; ok && (i >= len(lang.NonTerminalAliasMap) || len(lang.NonTerminalAliasMap[i]) == 0) {
			public = gotreesitter.Symbol(tgt)
		}
		fmt.Fprintf(b, "  [%s] = %s,\n", cNames[i], cNames[public])
	}
	fmt.Fprintf(b, "};\n\n")
}

// cSingletonAliasTargets derives, from production signatures and their alias
// sequences, the symbols that are always aliased to a single target: every
// signature occurrence of the symbol must carry the same nonzero alias, and
// the symbol must be hidden. Anything less certain (mixed targets, any
// unaliased occurrence, no signatures) yields no mapping for that symbol.
func cSingletonAliasTargets(lang *gotreesitter.Language) map[int]int {
	if len(lang.ProductionSignatures) == 0 || len(lang.AliasSequences) == 0 {
		return nil
	}
	targets := make(map[int]int)
	bad := make(map[int]bool)
	for _, sig := range lang.ProductionSignatures {
		var seq []gotreesitter.Symbol
		if int(sig.ProductionID) < len(lang.AliasSequences) {
			seq = lang.AliasSequences[sig.ProductionID]
		}
		for child, sym := range sig.RHS {
			if int(sym) >= len(lang.SymbolNames) {
				continue
			}
			var tgt gotreesitter.Symbol
			if child < len(seq) {
				tgt = seq[child]
			}
			if tgt == 0 || int(tgt) >= len(lang.SymbolNames) {
				bad[int(sym)] = true
				continue
			}
			if prev, ok := targets[int(sym)]; ok && prev != int(tgt) {
				bad[int(sym)] = true
				continue
			}
			targets[int(sym)] = int(tgt)
		}
	}
	out := make(map[int]int)
	for sym, tgt := range targets {
		if bad[sym] || tgt == sym {
			continue
		}
		// Hidden symbols only: this repairs the public fallback for
		// wrappers that never display under their own name.
		if sym < len(lang.SymbolMetadata) && lang.SymbolMetadata[sym].Visible {
			continue
		}
		out[sym] = tgt
	}
	return out
}

// emitNonTerminalAliasMap writes ts_non_terminal_alias_map. Each entry is a
// nonterminal, a count, and the symbols that nonterminal can show as, in
// increasing symbol order; a zero ends the list. Query analysis scans the list
// without a NULL check, so the terminator is emitted even when no
// nonterminal has an alias.
func emitNonTerminalAliasMap(b *strings.Builder, lang *gotreesitter.Language, cNames []string) {
	fmt.Fprintf(b, "static const uint16_t ts_non_terminal_alias_map[] = {\n")
	for sym, row := range lang.NonTerminalAliasMap {
		if len(row) == 0 {
			continue
		}
		fmt.Fprintf(b, "  %s, %d,\n", cNames[sym], len(row))
		for _, alias := range row {
			fmt.Fprintf(b, "    %s,\n", cNames[alias])
		}
	}
	fmt.Fprintf(b, "  0,\n")
	fmt.Fprintf(b, "};\n\n")
}

// emitPrimaryStateIDs writes ts_primary_state_ids. Query analysis reads it
// without a NULL check at ABI 14 and later. A state with no recorded primary
// is its own primary: the analysis then treats every state as distinct, which
// costs time but never changes a result.
func emitPrimaryStateIDs(b *strings.Builder, lang *gotreesitter.Language) {
	fmt.Fprintf(b, "static const TSStateId ts_primary_state_ids[STATE_COUNT] = {\n")
	for state := 0; state < int(lang.StateCount); state++ {
		primary := state
		if state < len(lang.PrimaryStateIDs) {
			primary = int(lang.PrimaryStateIDs[state])
		}
		fmt.Fprintf(b, "  [%d] = %d,\n", state, primary)
	}
	fmt.Fprintf(b, "};\n\n")
}

// validateCRuntimeTables rejects caller-supplied tables that the pinned C
// ABI cannot represent (C/parser.h:17 TSStateId is uint16, :69-97 lex_state /
// external_lex_state are uint16, the parse-action entry count is uint8) or
// that would index outside an emitted C array. C/query.c:1771 loops states
// through a uint16_t cast of state_count, so 65536 states would become 0.
// Legitimate "^0" sentinel lex indices are preserved, not rejected. A real
// main lex state 65535 is not preserved: C/parser.c:485 and :511 read
// (uint16_t)-1 in a lex mode as "no lex state", so 65535 and more are
// rejected, as is a main lex table with more than 65535 states.
func validateCRuntimeTables(lang *gotreesitter.Language) error {
	if len(lang.NonTerminalAliasMap) > len(lang.SymbolNames) {
		return fmt.Errorf("emit C: non-terminal alias map has %d rows for %d symbols", len(lang.NonTerminalAliasMap), len(lang.SymbolNames))
	}
	for sym, row := range lang.NonTerminalAliasMap {
		for _, alias := range row {
			if int(alias) >= len(lang.SymbolNames) {
				return fmt.Errorf("emit C: non-terminal alias map row %d names symbol %d outside the symbol table", sym, alias)
			}
		}
	}
	if len(lang.PrimaryStateIDs) > int(lang.StateCount) {
		return fmt.Errorf("emit C: %d primary state ids for %d states", len(lang.PrimaryStateIDs), lang.StateCount)
	}
	for state, primary := range lang.PrimaryStateIDs {
		if uint32(primary) >= lang.StateCount {
			return fmt.Errorf("emit C: state %d has primary state %d outside %d states", state, primary, lang.StateCount)
		}
	}
	// State widths.
	if lang.StateCount == 0 {
		return fmt.Errorf("emit C: state count is 0")
	}
	if lang.StateCount > 65535 {
		return fmt.Errorf("emit C: state count %d exceeds uint16 TSStateId range", lang.StateCount)
	}
	if lang.LargeStateCount > lang.StateCount {
		return fmt.Errorf("emit C: large state count %d exceeds state count %d", lang.LargeStateCount, lang.StateCount)
	}
	if len(lang.SymbolNames) > 65535 {
		return fmt.Errorf("emit C: %d symbol names exceeds uint16 symbol range", len(lang.SymbolNames))
	}
	if len(lang.SymbolMetadata) != len(lang.SymbolNames) {
		return fmt.Errorf("emit C: symbol metadata has %d entries for %d symbol names", len(lang.SymbolMetadata), len(lang.SymbolNames))
	}
	if len(lang.FieldNames) > 65535 {
		return fmt.Errorf("emit C: %d field names exceeds uint16 field range", len(lang.FieldNames))
	}
	if int(lang.TokenCount) > len(lang.SymbolNames) {
		return fmt.Errorf("emit C: token count %d exceeds %d symbol names", lang.TokenCount, len(lang.SymbolNames))
	}
	if len(lang.LargeStateGotos) > 0 {
		return fmt.Errorf("emit C: %d large-state gotos have no C-representable lowering", len(lang.LargeStateGotos))
	}
	// Lex modes and their effective indices.
	if len(lang.LexModes) > int(lang.StateCount) {
		return fmt.Errorf("emit C: %d lex modes for %d states", len(lang.LexModes), lang.StateCount)
	}
	afterWSByOrdinary := make(map[int]int)
	for i, mode := range lang.LexModes {
		if idx := mode.LexStateIndex(); idx != ^uint32(0) {
			if idx >= 65535 {
				if idx == 65535 {
					return fmt.Errorf("emit C: lex mode %d lex state index %d is the C no-lex-state sentinel (uint16_t)-1, C/parser.c:485,511", i, idx)
				}
				return fmt.Errorf("emit C: lex mode %d lex state index %d does not fit in uint16_t", i, idx)
			}
			if int(idx) >= len(lang.LexStates) {
				return fmt.Errorf("emit C: lex mode %d lex state index %d outside %d lex states", i, idx, len(lang.LexStates))
			}
		}
		aws := 0
		if idx := mode.AfterWhitespaceLexStateIndex(); idx != 0 && idx != ^uint32(0) {
			if idx >= 65535 {
				return fmt.Errorf("emit C: lex mode %d after-whitespace lex state index %d is not a real main lex state index (65535 is the C no-lex-state sentinel, C/parser.c:485,511)", i, idx)
			}
			if int(idx) >= len(lang.LexStates) {
				return fmt.Errorf("emit C: lex mode %d after-whitespace lex state index %d outside %d lex states", i, idx, len(lang.LexStates))
			}
			aws = int(idx)
		}
		if o := mode.LexStateIndex(); o != ^uint32(0) {
			if prev, ok := afterWSByOrdinary[int(o)]; ok && prev != aws {
				return fmt.Errorf("emit C: lex modes sharing ordinary start %d disagree on after-whitespace start (%d vs %d)", o, prev, aws)
			}
			afterWSByOrdinary[int(o)] = aws
		}
		if mode.ExternalLexState > 0 && int(mode.ExternalLexState) >= len(lang.ExternalLexStates) {
			return fmt.Errorf("emit C: lex mode %d external lex state %d outside %d external lex states", i, mode.ExternalLexState, len(lang.ExternalLexStates))
		}
	}
	if len(lang.LexStates) > 65535 {
		return fmt.Errorf("emit C: lex has %d states, exceeding 65535 main lex states (lex state 65535 is the C no-lex-state sentinel, C/parser.c:485,511)", len(lang.LexStates))
	}
	if err := validateCLexStates(lang.LexStates, "lex", len(lang.SymbolNames)); err != nil {
		return err
	}
	if err := validateCLexStates(lang.KeywordLexStates, "keyword lex", len(lang.SymbolNames)); err != nil {
		return err
	}
	if err := validateCLexSkipPrefixes(lang.LexStates, "lex"); err != nil {
		return err
	}
	if err := validateCLexSkipPrefixes(lang.KeywordLexStates, "keyword lex"); err != nil {
		return err
	}
	// Parse actions: canonical C view, group count in the uint8 count field,
	// and every referenced state/symbol/production in range.
	canonical, err := cCanonicalParseActions(lang)
	if err != nil {
		return err
	}
	for gi, group := range canonical {
		if len(group) > 255 {
			return fmt.Errorf("emit C: parse action group %d has %d actions, exceeding uint8 count field", gi, len(group))
		}
		for _, a := range group {
			switch a.Type {
			case gotreesitter.ParseActionShift:
				if !a.Extra && uint32(a.State) >= lang.StateCount {
					return fmt.Errorf("emit C: parse action group %d shift target state %d outside %d states", gi, a.State, lang.StateCount)
				}
			case gotreesitter.ParseActionReduce:
				if int(a.Symbol) >= len(lang.SymbolNames) {
					return fmt.Errorf("emit C: parse action group %d reduce symbol %d outside symbol table", gi, a.Symbol)
				}
				if !(lang.ProductionIDCount == 0 && a.ProductionID == 0) && uint32(a.ProductionID) >= lang.ProductionIDCount {
					return fmt.Errorf("emit C: parse action group %d reduce production id %d outside %d production ids", gi, a.ProductionID, lang.ProductionIDCount)
				}
			}
		}
	}
	if len(lang.KeywordLexStates) > 0 && int(lang.KeywordCaptureToken) >= len(lang.SymbolNames) {
		return fmt.Errorf("emit C: keyword capture token %d outside symbol table", lang.KeywordCaptureToken)
	}
	for i, sym := range lang.ReservedWords {
		if sym != 0 && int(sym) >= len(lang.SymbolNames) {
			return fmt.Errorf("emit C: reserved word %d names symbol %d outside symbol table", i, sym)
		}
	}
	// Parse tables.
	if len(lang.ParseTable) > int(lang.LargeStateCount) {
		return fmt.Errorf("emit C: %d parse table rows for %d large states", len(lang.ParseTable), lang.LargeStateCount)
	}
	if lang.LargeStateCount > 0 && len(lang.ParseTable) == 0 {
		return fmt.Errorf("emit C: parse table has 0 rows for %d large states", lang.LargeStateCount)
	}
	for row, cells := range lang.ParseTable {
		if len(cells) > len(lang.SymbolNames) {
			return fmt.Errorf("emit C: parse table row %d has %d cells for %d symbols", row, len(cells), len(lang.SymbolNames))
		}
		for sym, val := range cells {
			if val == 0 {
				continue
			}
			if uint32(sym) < lang.TokenCount {
				if int(val) >= len(lang.ParseActions) {
					return fmt.Errorf("emit C: parse table cell (%d,%d) names action group %d outside %d groups", row, sym, val, len(lang.ParseActions))
				}
			} else if uint32(val) >= lang.StateCount {
				return fmt.Errorf("emit C: parse table cell (%d,%d) goto state %d outside %d states", row, sym, val, lang.StateCount)
			}
		}
	}
	if err := validateCSmallParseTable(lang); err != nil {
		return err
	}
	// External scanner surface.
	if len(lang.ExternalSymbols) > 0 || lang.ExternalTokenCount > 0 {
		if uint32(len(lang.ExternalSymbols)) != lang.ExternalTokenCount {
			return fmt.Errorf("emit C: external token count %d does not match %d external symbols", lang.ExternalTokenCount, len(lang.ExternalSymbols))
		}
		for i, sym := range lang.ExternalSymbols {
			if int(sym) >= len(lang.SymbolNames) {
				return fmt.Errorf("emit C: external symbol %d names symbol %d outside symbol table", i, sym)
			}
		}
		for i, row := range lang.ExternalLexStates {
			if uint32(len(row)) > lang.ExternalTokenCount {
				return fmt.Errorf("emit C: external lex state row %d has %d entries for %d external tokens", i, len(row), lang.ExternalTokenCount)
			}
		}
	}
	// Alias sequences: every nonzero entry names a real symbol,
	// every row fits ProductionIDCount, and the stride (derived from row
	// lengths and reduce child counts) fits the uint16 C field.
	if stride := maxAliasSequenceLength(lang); stride > 65535 {
		return fmt.Errorf("emit C: max alias sequence length %d exceeds uint16 range", stride)
	}
	for prod, row := range lang.AliasSequences {
		if uint32(prod) >= lang.ProductionIDCount && !(lang.ProductionIDCount == 0 && len(row) == 0) {
			// A zero ProductionIDCount with a populated row is also invalid
			// (prod 0 >= 0); empty rows are the emitAliasSequences fallback.
			if lang.ProductionIDCount > 0 || len(row) > 0 {
				return fmt.Errorf("emit C: alias sequence production %d outside %d production ids", prod, lang.ProductionIDCount)
			}
		}
		for child, sym := range row {
			if sym != 0 && int(sym) >= len(lang.SymbolNames) {
				return fmt.Errorf("emit C: alias sequence production %d child %d names symbol %d outside symbol table", prod, child, sym)
			}
		}
	}
	if len(lang.FieldMapSlices) > int(lang.ProductionIDCount) {
		return fmt.Errorf("emit C: field map slices has %d rows for %d production ids", len(lang.FieldMapSlices), lang.ProductionIDCount)
	}
	// Field maps: intern/validate through the same builder the emitter uses.
	if len(lang.FieldMapSlices) > 0 || len(lang.FieldMapEntries) > 0 {
		if _, _, err := buildCFieldMaps(lang); err != nil {
			return err
		}
	}
	return nil
}

func validateCLexStates(states []gotreesitter.LexState, label string, symbolCount int) error {
	if len(states) > 65536 {
		return fmt.Errorf("emit C: %s has %d states, exceeding uint16 lex state range", label, len(states))
	}
	for i, st := range states {
		if st.AcceptToken != 0 && int(st.AcceptToken) >= symbolCount {
			return fmt.Errorf("emit C: %s state %d accepts token %d outside symbol table", label, i, st.AcceptToken)
		}
		if st.Default < -1 || st.Default >= len(states) {
			return fmt.Errorf("emit C: %s state %d default transition %d outside %d states", label, i, st.Default, len(states))
		}
		if st.EOF < -1 || st.EOF >= len(states) {
			return fmt.Errorf("emit C: %s state %d EOF transition %d outside %d states", label, i, st.EOF, len(states))
		}
		for _, tr := range st.Transitions {
			if tr.NextState < 0 || tr.NextState >= len(states) {
				return fmt.Errorf("emit C: %s state %d transition target %d outside %d states", label, i, tr.NextState, len(states))
			}
		}
	}
	return nil
}

// validateCLexSkipPrefixes rejects a skip-acceptance state that can continue
// (via non-skip transitions or a default edge) to a real-token acceptance:
// committing the trivia prefix with SKIP would lose the prefix of that
// token, and whether it was trivia or a token start cannot be decided
// without rewinding past consumed input, which the C lexer API
// (C/parser.h:182-195,212-217) does not expose. EOF edges
// only accept the end token and are not real-token continuations.
func validateCLexSkipPrefixes(states []gotreesitter.LexState, label string) error {
	for src, st := range states {
		if !st.Skip {
			continue
		}
		visited := map[int]bool{src: true}
		queue := []int{src}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			cst := states[cur]
			var nexts []int
			for _, tr := range cst.Transitions {
				if !tr.Skip {
					nexts = append(nexts, tr.NextState)
				}
			}
			if cst.Default >= 0 {
				nexts = append(nexts, cst.Default)
			}
			for _, nx := range nexts {
				if nx < 0 || nx >= len(states) || visited[nx] {
					continue
				}
				if states[nx].AcceptToken > 0 {
					return fmt.Errorf("emit C: %s skip state %d has a viable real-token continuation to accepting state %d; ambiguous trivia prefix cannot be emitted in C", label, src, nx)
				}
				visited[nx] = true
				queue = append(queue, nx)
			}
		}
	}
	return nil
}

func validateCSmallParseTable(lang *gotreesitter.Language) error {
	if smallCount := int(lang.StateCount) - int(lang.LargeStateCount); len(lang.SmallParseTableMap) < smallCount {
		return fmt.Errorf("emit C: small parse table map has %d entries for %d small states", len(lang.SmallParseTableMap), smallCount)
	}
	for state, sourceOffset := range lang.SmallParseTableMap {
		pos := int(sourceOffset)
		if pos < 0 || pos >= len(lang.SmallParseTable) {
			return fmt.Errorf("emit C: small parse table state %d offset %d outside %d entries", state, sourceOffset, len(lang.SmallParseTable))
		}
		groupCount := int(lang.SmallParseTable[pos])
		pos++
		for group := 0; group < groupCount; group++ {
			if pos+1 >= len(lang.SmallParseTable) {
				return fmt.Errorf("emit C: small parse table state %d group %d truncated", state, group)
			}
			value := lang.SmallParseTable[pos]
			count := int(lang.SmallParseTable[pos+1])
			pos += 2
			for i := 0; i < count; i++ {
				if pos >= len(lang.SmallParseTable) {
					return fmt.Errorf("emit C: small parse table state %d group %d truncated", state, group)
				}
				symbol := lang.SmallParseTable[pos]
				pos++
				if int(symbol) >= len(lang.SymbolNames) {
					return fmt.Errorf("emit C: small parse table state %d names symbol %d outside symbol table", state, symbol)
				}
				if uint32(symbol) < lang.TokenCount {
					if int(value) >= len(lang.ParseActions) {
						return fmt.Errorf("emit C: small parse table state %d group value %d outside %d action groups", state, value, len(lang.ParseActions))
					}
				} else if uint32(value) >= lang.StateCount {
					return fmt.Errorf("emit C: small parse table state %d goto state %d outside %d states", state, value, lang.StateCount)
				}
			}
		}
	}
	return nil
}

func emitParseActions(b *strings.Builder, lang *gotreesitter.Language, cNames []string) {
	canonical, err := cCanonicalParseActions(lang)
	if err != nil {
		// EmitC validates first; fall back to the raw groups if called directly.
		canonical = make([][]gotreesitter.ParseAction, len(lang.ParseActions))
		for i, e := range lang.ParseActions {
			canonical[i] = e.Actions
		}
	}
	fmt.Fprintf(b, "static const TSParseActionEntry ts_parse_actions[] = {\n")
	idx := 0
	for i, entry := range lang.ParseActions {
		if isUnusedParseActionSlot(i, entry) {
			continue
		}
		fmt.Fprintf(b, "  [%d] = {.entry = {.count = %d, .reusable = %s}},",
			idx, len(canonical[i]), boolStr(entry.Reusable))
		idx++
		for _, action := range canonical[i] {
			switch action.Type {
			case gotreesitter.ParseActionShift:
				if action.Extra {
					fmt.Fprintf(b, " SHIFT_EXTRA(),")
				} else if action.Repetition {
					fmt.Fprintf(b, " SHIFT_REPEAT(%d),", action.State)
				} else {
					fmt.Fprintf(b, " SHIFT(%d),", action.State)
				}
			case gotreesitter.ParseActionReduce:
				fmt.Fprintf(b, " REDUCE(%s, %d, %d, %d),",
					cNames[action.Symbol], action.ChildCount, action.DynamicPrecedence, action.ProductionID)
			case gotreesitter.ParseActionAccept:
				fmt.Fprintf(b, " ACCEPT_INPUT(),")
			case gotreesitter.ParseActionRecover:
				fmt.Fprintf(b, " RECOVER(),")
			}
			idx++
		}
		fmt.Fprintf(b, "\n")
	}
	fmt.Fprintf(b, "};\n\n")
}

func emitParseTable(b *strings.Builder, lang *gotreesitter.Language, actionOffsets []uint16, cNames []string) {
	if lang.LargeStateCount == 0 || len(lang.ParseTable) == 0 {
		return
	}
	fmt.Fprintf(b, "static const uint16_t ts_parse_table[LARGE_STATE_COUNT][SYMBOL_COUNT] = {\n")
	for i, row := range lang.ParseTable {
		if i >= int(lang.LargeStateCount) {
			break
		}
		fmt.Fprintf(b, "  [%d] = {\n", i)
		for j, val := range row {
			if val == 0 {
				continue
			}
			fmt.Fprintf(b, "    [%s] = %d,\n", cNames[j], cParseTableValue(lang, actionOffsets, j, val))
		}
		fmt.Fprintf(b, "  },\n")
	}
	fmt.Fprintf(b, "};\n\n")
}

func emitSmallParseTable(b *strings.Builder, lang *gotreesitter.Language, actionOffsets []uint16) {
	if len(lang.SmallParseTable) == 0 {
		return
	}
	states := cSmallParseTableData(lang, actionOffsets)
	offsets := make([]uint32, len(states))
	fmt.Fprintf(b, "static const uint16_t ts_small_parse_table[] = {\n")
	offset := uint32(0)
	for i, data := range states {
		offsets[i] = offset
		for _, val := range data {
			fmt.Fprintf(b, "  /* %d */ %d,\n", offset, val)
			offset++
		}
	}
	fmt.Fprintf(b, "};\n\n")

	fmt.Fprintf(b, "static const uint32_t ts_small_parse_table_map[] = {\n")
	for i := range states {
		fmt.Fprintf(b, "  [SMALL_STATE(%d)] = %d,\n", int(lang.LargeStateCount)+i, offsets[i])
	}
	fmt.Fprintf(b, "};\n\n")
}

// cSmallParseTableData re-encodes each small parse state in the C layout:
// a group count, then per group a value, a symbol count, and the symbols.
//
// A group holds only terminals or only nonterminals. The runtime's
// ts_lookahead_iterator__next decides once per group, from the kind of its
// first symbol, whether the group value is a parse-action index or a goto
// state. The parser's own lookup reads each symbol's value directly, so a
// mixed group still parses, but query analysis then reads a nonterminal's
// goto as a terminal action and finds no start state for that nonterminal.
// Upstream tree-sitter never mixes the two kinds, and it lists terminal groups
// first.
func cSmallParseTableData(lang *gotreesitter.Language, actionOffsets []uint16) [][]uint16 {
	type groupKey struct {
		nonterminal bool
		value       uint16
	}
	states := make([][]uint16, len(lang.SmallParseTableMap))
	for state, sourceOffset := range lang.SmallParseTableMap {
		pos := int(sourceOffset)
		if pos >= len(lang.SmallParseTable) {
			continue
		}
		groupCount := int(lang.SmallParseTable[pos])
		pos++
		groups := make(map[groupKey][]uint16)
		for group := 0; group < groupCount && pos+1 < len(lang.SmallParseTable); group++ {
			value := lang.SmallParseTable[pos]
			count := int(lang.SmallParseTable[pos+1])
			pos += 2
			for i := 0; i < count && pos < len(lang.SmallParseTable); i++ {
				symbol := lang.SmallParseTable[pos]
				pos++
				mapped := cParseTableValue(lang, actionOffsets, int(symbol), value)
				key := groupKey{nonterminal: uint32(symbol) >= lang.TokenCount, value: mapped}
				groups[key] = append(groups[key], symbol)
			}
		}
		keys := make([]groupKey, 0, len(groups))
		for key := range groups {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].nonterminal != keys[j].nonterminal {
				return !keys[i].nonterminal
			}
			return keys[i].value < keys[j].value
		})
		data := []uint16{uint16(len(keys))}
		for _, key := range keys {
			syms := groups[key]
			sort.Slice(syms, func(i, j int) bool { return syms[i] < syms[j] })
			data = append(data, key.value, uint16(len(syms)))
			data = append(data, syms...)
		}
		states[state] = data
	}
	return states
}

func emitLexModes(b *strings.Builder, lang *gotreesitter.Language) {
	modeType := "TSLexMode"
	if lang.LanguageVersion >= 15 {
		modeType = "TSLexerMode"
	}
	fmt.Fprintf(b, "static const %s ts_lex_modes[STATE_COUNT] = {\n", modeType)
	for i, mode := range lang.LexModes {
		lexState := mode.LexStateIndex()
		lexVal := 65535
		if lexState != ^uint32(0) {
			lexVal = int(lexState)
		}
		parts := []string{fmt.Sprintf(".lex_state = %d", lexVal)}
		if mode.ExternalLexState > 0 {
			parts = append(parts, fmt.Sprintf(".external_lex_state = %d", mode.ExternalLexState))
		}
		if lang.LanguageVersion >= 15 && mode.ReservedWordSetID > 0 {
			parts = append(parts, fmt.Sprintf(".reserved_word_set_id = %d", mode.ReservedWordSetID))
		}
		fmt.Fprintf(b, "  [%d] = {%s},\n", i, strings.Join(parts, ", "))
	}
	fmt.Fprintf(b, "};\n\n")
}

func emitReservedWords(b *strings.Builder, lang *gotreesitter.Language, cNames []string) {
	if lang.MaxReservedWordSetSize == 0 || len(lang.ReservedWords) == 0 {
		return
	}

	stride := int(lang.MaxReservedWordSetSize)
	rowCount := (len(lang.ReservedWords) + stride - 1) / stride
	fmt.Fprintf(b, "static const TSSymbol ts_reserved_words[%d][MAX_RESERVED_WORD_SET_SIZE] = {\n", rowCount)
	for row := 0; row < rowCount; row++ {
		fmt.Fprintf(b, "  [%d] = {\n", row)
		start := row * stride
		end := start + stride
		if end > len(lang.ReservedWords) {
			end = len(lang.ReservedWords)
		}
		for _, sym := range lang.ReservedWords[start:end] {
			if sym == 0 {
				break
			}
			fmt.Fprintf(b, "    %s,\n", cNames[sym])
		}
		fmt.Fprintf(b, "  },\n")
	}
	fmt.Fprintf(b, "};\n\n")
}

func emitSupertypes(b *strings.Builder, lang *gotreesitter.Language, cNames []string) {
	if len(lang.SupertypeSymbols) == 0 || len(lang.SupertypeMapEntries) == 0 {
		return
	}

	fmt.Fprintf(b, "static const TSSymbol ts_supertype_symbols[SUPERTYPE_COUNT] = {\n")
	for i, sym := range lang.SupertypeSymbols {
		if int(sym) >= len(lang.SymbolNames) {
			continue
		}
		fmt.Fprintf(b, "  [%d] = %s,\n", i, cNames[sym])
	}
	fmt.Fprintf(b, "};\n\n")

	fmt.Fprintf(b, "static const TSMapSlice ts_supertype_map_slices[SYMBOL_COUNT] = {\n")
	for sym, slice := range lang.SupertypeMapSlices {
		if slice == [2]uint16{} || sym >= len(lang.SymbolNames) {
			continue
		}
		fmt.Fprintf(b, "  [%s] = {.index = %d, .length = %d},\n",
			cNames[sym], slice[0], slice[1])
	}
	fmt.Fprintf(b, "};\n\n")

	fmt.Fprintf(b, "static const TSSymbol ts_supertype_map_entries[] = {\n")
	for _, sym := range lang.SupertypeMapEntries {
		if int(sym) >= len(lang.SymbolNames) {
			continue
		}
		fmt.Fprintf(b, "  %s,\n", cNames[sym])
	}
	fmt.Fprintf(b, "};\n\n")
}

// lexEmitOptions carries the after-whitespace SKIP routing for the main
// lexer. Empty for the keyword lexer and direct callers.
type lexEmitOptions struct {
	skipStartByEntry map[int]int
	afterWSByStart   map[int]int
}

func emitLexFunction(b *strings.Builder, funcName string, states []gotreesitter.LexState, cNames []string, startStates map[int]bool, acceptsEnd func(int) bool) {
	emitLexFunctionEx(b, funcName, states, cNames, startStates, acceptsEnd, lexEmitOptions{})
}

func emitLexFunctionEx(b *strings.Builder, funcName string, states []gotreesitter.LexState, cNames []string, startStates map[int]bool, acceptsEnd func(int) bool, opts lexEmitOptions) {
	needTracking := false
	for _, st := range states {
		if st.AcceptToken > 0 {
			needTracking = true
			break
		}
	}
	fmt.Fprintf(b, "static bool %s(TSLexer *lexer, TSStateId state) {\n", funcName)
	if needTracking {
		// Best-acceptance tracking, mirroring
		// internal/ccore/lexdfa.go's priority comparison: a later
		// acceptance wins only with no earlier acceptance, a strictly
		// better (lower) priority, a tie at a position at least as far,
		// or when the earlier acceptance was an empty span and the
		// current token has consumed input. ACCEPT_TOKEN itself
		// (C/parser.h:219-224) does no comparison, and the lexer API
		// has no rewind, so worse acceptances are declined here.
		fmt.Fprintf(b, "  int32_t emitc_pos = -1;\n")
		fmt.Fprintf(b, "  int32_t emitc_best_priority = 32767;\n")
		fmt.Fprintf(b, "  int32_t emitc_best_pos = -1;\n")
		fmt.Fprintf(b, "  int32_t emitc_best_start_pos = 0;\n")
		fmt.Fprintf(b, "  int32_t emitc_token_start_pos = 0;\n")
		fmt.Fprintf(b, "  bool emitc_have_accept = false;\n")
	}
	if len(opts.skipStartByEntry) > 0 {
		// Runtime SKIP restart target derived from the TRUE entry state,
		// not from sorted numeric start boundaries, so shared /
		// minimized DFA states route to their own mode's after-whitespace
		// start. SKIP(emitc_skip_start) assigns it to `state` and jumps.
		fmt.Fprintf(b, "  int emitc_skip_start = state;\n")
		keys := make([]int, 0, len(opts.skipStartByEntry))
		for k := range opts.skipStartByEntry {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		for i, entry := range keys {
			kw := "if"
			if i > 0 {
				kw = "else if"
			}
			fmt.Fprintf(b, "  %s (state == %d) emitc_skip_start = %d;\n", kw, entry, opts.skipStartByEntry[entry])
		}
	}
	fmt.Fprintf(b, "  START_LEXER();\n")
	fmt.Fprintf(b, "  eof = lexer->eof(lexer);\n")
	fmt.Fprintf(b, "  switch (state) {\n")

	modeStarts := sortedIntKeys(startStates)

	// When any state already carries an explicit EOF transition or explicit
	// ts_builtin_sym_end acceptance (e.g. TableBuilderTreeSitter or
	// ExplicitLexerEOF), EOF handling is authoritative per state and EmitC must
	// not synthesize ts_builtin_sym_end on start states whose EOF edge is -1.
	explicitEOF := false
	for i, st := range states {
		if st.AcceptEOF || st.EOF >= 0 || (acceptsEnd != nil && acceptsEnd(i)) {
			explicitEOF = true
			break
		}
	}

	remapAfterWS := func(target int) int {
		if v, ok := opts.afterWSByStart[target]; ok {
			return v
		}
		return target
	}
	terminalSkipExpr := func(i int) string {
		if len(opts.skipStartByEntry) > 0 {
			return "emitc_skip_start"
		}
		return strconv.Itoa(modeStartOf(modeStarts, i))
	}
	skipReset := func(indent string) {
		fmt.Fprintf(b, "%semitc_token_start_pos = emitc_pos + 1;\n", indent)
		fmt.Fprintf(b, "%sif (emitc_have_accept) emitc_best_start_pos = emitc_best_pos;\n", indent)
	}

	for i, st := range states {
		acceptEnd := acceptsEnd != nil && acceptsEnd(i)
		fmt.Fprintf(b, "    case %d:\n", i)
		if needTracking {
			fmt.Fprintf(b, "      emitc_pos++;\n")
		}

		// Accept the real token this state matches, if any. ACCEPT_TOKEN sets
		// result_symbol and marks the token end at the current position, so it
		// must run before the EOF/transition logic below (a state that both
		// accepts and can continue reports the accepted token when lookahead
		// stops matching).
		if st.AcceptToken > 0 {
			if needTracking {
				// C/parser.h:219-224 ACCEPT_TOKEN performs no priority
				// comparison; the generated lexer must provide it.
				fmt.Fprintf(b, "      if (!emitc_have_accept || (emitc_best_pos == emitc_best_start_pos && emitc_pos > emitc_token_start_pos) || %d < emitc_best_priority || (%d == emitc_best_priority && emitc_pos >= emitc_best_pos)) {\n", st.AcceptPriority, st.AcceptPriority)
				fmt.Fprintf(b, "        ACCEPT_TOKEN(%s);\n", cNames[st.AcceptToken])
				fmt.Fprintf(b, "        emitc_have_accept = true;\n")
				fmt.Fprintf(b, "        emitc_best_priority = %d;\n", st.AcceptPriority)
				fmt.Fprintf(b, "        emitc_best_pos = emitc_pos;\n")
				fmt.Fprintf(b, "        emitc_best_start_pos = emitc_token_start_pos;\n")
				fmt.Fprintf(b, "      }\n")
			} else {
				fmt.Fprintf(b, "      ACCEPT_TOKEN(%s);\n", cNames[st.AcceptToken])
			}
		} else if acceptEnd {
			fmt.Fprintln(b, "      ACCEPT_TOKEN(ts_builtin_sym_end);")
		} else if st.AcceptEOF {
			// Braced: ACCEPT_TOKEN is a multi-statement macro
			// (C/parser.h:219-224); unbraced, only the first statement
			// would be conditional on eof.
			fmt.Fprintln(b, "      if (eof) {")
			fmt.Fprintln(b, "        ACCEPT_TOKEN(ts_builtin_sym_end);")
			fmt.Fprintln(b, "      }")
		}

		// End-of-input handling.
		if st.EOF >= 0 {
			fmt.Fprintf(b, "      if (eof) ADVANCE(%d);\n", st.EOF)
		} else if !explicitEOF && startStates[i] && st.AcceptToken == 0 && !st.Skip && !st.AcceptEOF && !acceptEnd {
			fmt.Fprintln(b, "      if (eof) {")
			fmt.Fprintln(b, "        ACCEPT_TOKEN(ts_builtin_sym_end);")
			fmt.Fprintln(b, "      }")
			fmt.Fprintf(b, "      if (eof) END_STATE();\n")
		} else {
			fmt.Fprintf(b, "      if (eof) END_STATE();\n")
		}

		// Character transitions. A transition that consumes a skippable extra
		// (whitespace, or any other silently-dropped extra) must use SKIP so
		// the runtime advances past the character as trivia and re-lexes for
		// a real token, rather than accepting it. grammargen models a silent
		// extra two ways:
		//
		//   - An explicit skip edge (tr.Skip): addWhitespaceSkip only ever
		//     adds these on a mode's own start state and always targets that
		//     same start state (tr.NextState), so its destination semantics
		//     are preserved, routed to the mode's after-whitespace start
		//     where the mode has one.
		//   - An edge into a terminal skip-accept state: this fires on
		//     whichever state currently owns the transition, which for a
		//     multi-character extra (CRLF, backslash-newline continuations)
		//     is an intermediate mid-token state, not the mode's start state.
		//     SKIP's target must be a mode-start state selected from the
		//     true entry state (emitc_skip_start), so re-lexing resumes
		//     from a fresh token state (and the correct after-whitespace
		//     mode). A skip-accept state with a viable real-token
		//     continuation is rejected earlier.
		for _, tr := range st.PlainTransitions() {
			cond := charCondition(tr.Lo, tr.Hi)
			switch {
			case tr.Skip:
				target := remapAfterWS(tr.NextState)
				if needTracking {
					fmt.Fprintf(b, "      if (%s) {\n", cond)
					skipReset("        ")
					fmt.Fprintf(b, "        SKIP(%d);\n", target)
					fmt.Fprintf(b, "      }\n")
				} else {
					fmt.Fprintf(b, "      if (%s) SKIP(%d);\n", cond, target)
				}
			case tr.NextState >= 0 && tr.NextState < len(states) && states[tr.NextState].Skip:
				expr := terminalSkipExpr(i)
				if needTracking {
					fmt.Fprintf(b, "      if (%s) {\n", cond)
					skipReset("        ")
					fmt.Fprintf(b, "        SKIP(%s);\n", expr)
					fmt.Fprintf(b, "      }\n")
				} else {
					fmt.Fprintf(b, "      if (%s) SKIP(%s);\n", cond, expr)
				}
			default:
				fmt.Fprintf(b, "      if (%s) ADVANCE(%d);\n", cond, tr.NextState)
			}
		}

		// Default transition. Same reasoning as the transition loop above.
		if st.Default >= 0 {
			if st.Default < len(states) && states[st.Default].Skip {
				expr := terminalSkipExpr(i)
				if needTracking {
					skipReset("      ")
				}
				fmt.Fprintf(b, "      SKIP(%s);\n", expr)
			} else {
				fmt.Fprintf(b, "      ADVANCE(%d);\n", st.Default)
			}
		}

		fmt.Fprintf(b, "      END_STATE();\n")
	}

	fmt.Fprintf(b, "    default:\n")
	fmt.Fprintf(b, "      return false;\n")
	fmt.Fprintf(b, "  }\n")
	fmt.Fprintf(b, "}\n\n")
}

// emitExternalScanner emits the external-scanner declarations and tables.
// All five callbacks are declared and bound when the grammar has external
// symbols: the pinned runtime calls deserialize/scan and create/destroy
// through these pointers (C/parser.h:134-142, C/parser.c:435,462,536-545)
// with no native null check on scan/deserialize, so omitting them
// dispatches through null pointers.
func emitExternalScanner(b *strings.Builder, name string, lang *gotreesitter.Language, cNames []string) {
	prefix := "tree_sitter_" + name + "_external_scanner_"
	fmt.Fprintf(b, "void *%screate(void);\n", prefix)
	fmt.Fprintf(b, "void %sdestroy(void *);\n", prefix)
	fmt.Fprintf(b, "bool %sscan(void *, TSLexer *, const bool *);\n", prefix)
	fmt.Fprintf(b, "unsigned %sserialize(void *, char *);\n", prefix)
	fmt.Fprintf(b, "void %sdeserialize(void *, const char *, unsigned);\n\n", prefix)
	// External scanner symbol map.
	fmt.Fprintf(b, "static const uint16_t ts_external_scanner_symbol_map[EXTERNAL_TOKEN_COUNT] = {\n")
	for i, sym := range lang.ExternalSymbols {
		fmt.Fprintf(b, "  [%d] = %s,\n", i, cNames[sym])
	}
	fmt.Fprintf(b, "};\n\n")

	// External scanner states (validity table).
	if len(lang.ExternalLexStates) > 0 {
		fmt.Fprintf(b, "static const bool ts_external_scanner_states[%d][EXTERNAL_TOKEN_COUNT] = {\n",
			len(lang.ExternalLexStates))
		for i, row := range lang.ExternalLexStates {
			fmt.Fprintf(b, "  [%d] = {", i)
			for j, valid := range row {
				if j > 0 {
					fmt.Fprintf(b, ", ")
				}
				fmt.Fprintf(b, "%s", boolStr(valid))
			}
			fmt.Fprintf(b, "},\n")
		}
		fmt.Fprintf(b, "};\n\n")
	}
}

func emitLanguageExport(b *strings.Builder, name string, lang *gotreesitter.Language) {
	funcName := "tree_sitter_" + name

	fmt.Fprintf(b, "const TSLanguage *%s(void) {\n", funcName)
	fmt.Fprintf(b, "  static const TSLanguage language = {\n")
	fmt.Fprintf(b, "    .abi_version = LANGUAGE_VERSION,\n")
	fmt.Fprintf(b, "    .symbol_count = SYMBOL_COUNT,\n")
	fmt.Fprintf(b, "    .alias_count = ALIAS_COUNT,\n")
	fmt.Fprintf(b, "    .token_count = TOKEN_COUNT,\n")
	fmt.Fprintf(b, "    .external_token_count = EXTERNAL_TOKEN_COUNT,\n")
	fmt.Fprintf(b, "    .state_count = STATE_COUNT,\n")
	fmt.Fprintf(b, "    .large_state_count = LARGE_STATE_COUNT,\n")
	fmt.Fprintf(b, "    .production_id_count = PRODUCTION_ID_COUNT,\n")
	fmt.Fprintf(b, "    .field_count = FIELD_COUNT,\n")
	fmt.Fprintf(b, "    .max_alias_sequence_length = MAX_ALIAS_SEQUENCE_LENGTH,\n")
	// With no large states every state is small (C/language.h:86-100 takes
	// the parse_table branch only for state < large_state_count), so the
	// pointer stays NULL and no undefined ts_parse_table is referenced;
	// emitParseTable likewise emits no table in that case.
	if lang.LargeStateCount > 0 && len(lang.ParseTable) > 0 {
		fmt.Fprintf(b, "    .parse_table = &ts_parse_table[0][0],\n")
	}

	if len(lang.SmallParseTable) > 0 {
		fmt.Fprintf(b, "    .small_parse_table = ts_small_parse_table,\n")
		fmt.Fprintf(b, "    .small_parse_table_map = ts_small_parse_table_map,\n")
	}

	fmt.Fprintf(b, "    .parse_actions = ts_parse_actions,\n")
	fmt.Fprintf(b, "    .symbol_names = ts_symbol_names,\n")
	fmt.Fprintf(b, "    .symbol_metadata = ts_symbol_metadata,\n")
	fmt.Fprintf(b, "    .public_symbol_map = ts_symbol_map,\n")

	if len(lang.FieldNames) > 1 {
		fmt.Fprintf(b, "    .field_names = ts_field_names,\n")
		if len(lang.FieldMapEntries) > 0 {
			fmt.Fprintf(b, "    .field_map_slices = ts_field_map_slices,\n")
			fmt.Fprintf(b, "    .field_map_entries = ts_field_map_entries,\n")
		}
	}

	if emitAliasSequencesEnabled(lang) {
		fmt.Fprintf(b, "    .alias_sequences = &ts_alias_sequences[0][0],\n")
	}
	fmt.Fprintf(b, "    .alias_map = ts_non_terminal_alias_map,\n")

	if lang.LanguageVersion < 15 {
		// The runtime interprets this table using the ABI-14 TSLexMode stride.
		// A void pointer initializer also works with older parser headers.
		fmt.Fprintf(b, "    .lex_modes = (const void *)ts_lex_modes,\n")
	} else {
		fmt.Fprintf(b, "    .lex_modes = ts_lex_modes,\n")
	}
	fmt.Fprintf(b, "    .lex_fn = ts_lex,\n")

	if len(lang.KeywordLexStates) > 0 {
		fmt.Fprintf(b, "    .keyword_lex_fn = ts_lex_keywords,\n")
		fmt.Fprintf(b, "    .keyword_capture_token = %d,\n", lang.KeywordCaptureToken)
	}

	if len(lang.ExternalSymbols) > 0 {
		prefix := "tree_sitter_" + name + "_external_scanner_"
		fmt.Fprintf(b, "    .external_scanner = {\n")
		if len(lang.ExternalLexStates) > 0 {
			fmt.Fprintf(b, "      .states = &ts_external_scanner_states[0][0],\n")
		}
		fmt.Fprintf(b, "      .symbol_map = ts_external_scanner_symbol_map,\n")
		fmt.Fprintf(b, "      .create = %screate,\n", prefix)
		fmt.Fprintf(b, "      .destroy = %sdestroy,\n", prefix)
		fmt.Fprintf(b, "      .scan = %sscan,\n", prefix)
		fmt.Fprintf(b, "      .serialize = %sserialize,\n", prefix)
		fmt.Fprintf(b, "      .deserialize = %sdeserialize,\n", prefix)
		fmt.Fprintf(b, "    },\n")
	}

	fmt.Fprintf(b, "    .primary_state_ids = ts_primary_state_ids,\n")
	if len(lang.ReservedWords) > 0 && lang.MaxReservedWordSetSize > 0 {
		fmt.Fprintf(b, "    .reserved_words = &ts_reserved_words[0][0],\n")
		fmt.Fprintf(b, "    .max_reserved_word_set_size = %d,\n", lang.MaxReservedWordSetSize)
	}
	if lang.LanguageVersion >= 15 {
		fmt.Fprintf(b, "    .name = %q,\n", name)
		if len(lang.SupertypeSymbols) > 0 && len(lang.SupertypeMapEntries) > 0 {
			fmt.Fprintf(b, "    .supertype_count = SUPERTYPE_COUNT,\n")
			fmt.Fprintf(b, "    .supertype_symbols = ts_supertype_symbols,\n")
			fmt.Fprintf(b, "    .supertype_map_slices = ts_supertype_map_slices,\n")
			fmt.Fprintf(b, "    .supertype_map_entries = ts_supertype_map_entries,\n")
		}
		fmt.Fprintf(b, "    .metadata = {\n")
		fmt.Fprintf(b, "      .major_version = %d,\n", lang.Metadata.MajorVersion)
		fmt.Fprintf(b, "      .minor_version = %d,\n", lang.Metadata.MinorVersion)
		fmt.Fprintf(b, "      .patch_version = %d,\n", lang.Metadata.PatchVersion)
		fmt.Fprintf(b, "    },\n")
	}

	fmt.Fprintf(b, "  };\n")
	fmt.Fprintf(b, "  return &language;\n")
	fmt.Fprintf(b, "}\n\n")

	fmt.Fprintf(b, "#if defined(__GNUC__) || defined(__clang__)\n")
	fmt.Fprintf(b, "#pragma GCC diagnostic pop\n")
	fmt.Fprintf(b, "#endif\n")
}

// symbolToCName converts a symbol name to a C identifier.
func symbolToCName(name string, id int, lang *gotreesitter.Language) string {
	if id == 0 {
		return "ts_builtin_sym_end"
	}

	// Check if it's a named symbol (nonterminal or named token).
	if id < len(lang.SymbolMetadata) && lang.SymbolMetadata[id].Named {
		return "sym_" + sanitizeCIdent(name)
	}

	// Anonymous terminal.
	return "anon_sym_" + sanitizeCIdent(name)
}

// sanitizeCIdent converts a string to a valid C identifier component.
func sanitizeCIdent(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '_':
			b.WriteRune(r)
		case r == '{':
			b.WriteString("LBRACE")
		case r == '}':
			b.WriteString("RBRACE")
		case r == '[':
			b.WriteString("LBRACK")
		case r == ']':
			b.WriteString("RBRACK")
		case r == '(':
			b.WriteString("LPAREN")
		case r == ')':
			b.WriteString("RPAREN")
		case r == '<':
			b.WriteString("LT")
		case r == '>':
			b.WriteString("GT")
		case r == '+':
			b.WriteString("PLUS")
		case r == '-':
			b.WriteString("DASH")
		case r == '*':
			b.WriteString("STAR")
		case r == '/':
			b.WriteString("SLASH")
		case r == '=':
			b.WriteString("EQ")
		case r == '!':
			b.WriteString("BANG")
		case r == '&':
			b.WriteString("AMP")
		case r == '|':
			b.WriteString("PIPE")
		case r == '^':
			b.WriteString("CARET")
		case r == '~':
			b.WriteString("TILDE")
		case r == '.':
			b.WriteString("DOT")
		case r == ',':
			b.WriteString("COMMA")
		case r == ';':
			b.WriteString("SEMI")
		case r == ':':
			b.WriteString("COLON")
		case r == '"':
			b.WriteString("DQUOTE")
		case r == '\'':
			b.WriteString("SQUOTE")
		case r == '\\':
			b.WriteString("BSLASH")
		case r == '#':
			b.WriteString("POUND")
		case r == '@':
			b.WriteString("AT")
		case r == '?':
			b.WriteString("QMARK")
		case r == '%':
			b.WriteString("PERCENT")
		case r == ' ':
			b.WriteString("_")
		default:
			fmt.Fprintf(&b, "U%04X", r)
		}
	}
	result := b.String()
	if result == "" {
		return fmt.Sprintf("_sym_%d", 0)
	}
	// C identifiers can't start with a digit.
	if result[0] >= '0' && result[0] <= '9' {
		result = "_" + result
	}
	return result
}

// charCondition generates a C condition for a character range.
func charCondition(lo, hi rune) string {
	if lo == hi {
		return fmt.Sprintf("lookahead == %s", charLiteral(lo))
	}
	return fmt.Sprintf("(%s <= lookahead && lookahead <= %s)", charLiteral(lo), charLiteral(hi))
}

// charLiteral formats a rune as a C character literal.
func charLiteral(r rune) string {
	switch r {
	case '\n':
		return "'\\n'"
	case '\r':
		return "'\\r'"
	case '\t':
		return "'\\t'"
	case '\\':
		return "'\\\\'"
	case '\'':
		return "'\\''"
	case 0:
		return "0"
	default:
		if r >= 0x20 && r < 0x7f {
			return fmt.Sprintf("'%c'", r)
		}
		return fmt.Sprintf("%d", r)
	}
}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
