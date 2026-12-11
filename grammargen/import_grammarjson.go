package grammargen

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
)

func applyImportGrammarShapeHints(g *Grammar) {
	if g == nil {
		return
	}
	switch g.Name {
	case "elixir":
		// Elixir operators are also callable operator identifiers. In expression
		// position, tree-sitter keeps the atom-to-expression reduce live when an
		// operator literal can also start operator_identifier; otherwise `a ** b`
		// shifts `**` into operator_identifier and truncates before the RHS.
		g.PreferExpressionOperatorIdentifierReduces = true
		// Elixir's call rules use left precedence so a same-line `do` sticks to
		// the outermost call. Preserve the completed parenthesized-call reduce
		// in that narrow conflict; otherwise `def f(x) when guard(x) do` lets
		// the guard call consume the block.
		g.PreferParenthesizedCallDoBlockReduces = true
		// Remote calls without explicit arguments (`String.upcase`) must complete
		// before a following binary operator such as `|>` can attach to the
		// enclosing expression. Otherwise the operator shifts from the raw
		// _remote_dot state and the RHS is no longer lexed in expression mode.
		g.PreferRemoteCallOperatorReduces = true
		// A completed stab-clause left operand followed by `->` must reduce
		// before shifting the arrow into stab_clause. Otherwise `acc -> value`
		// treats `->` as an operator identifier and never builds the clause.
		g.PreferStabClauseLeftArrowReduces = true
		// Elixir's quoted-content scanner intentionally declines when both the
		// interpolating single- and double-quote content tokens are valid. After
		// `#{...}`, merged external lex rows can expose both variants, making the
		// normal lexer skip to the closing quote and truncate the quoted node.
		g.PreferPreciseExternalLexStates = true
		// The capture grammar uses a hidden pass-through from
		// _capture_expression to _expression alongside parenthesized capture
		// operands. C keeps that cc=1 reduce available in operator/dot conflicts;
		// flattening it away can truncate quoted pipeline expressions before the
		// following remote call/operator chain.
		g.PreserveHiddenChoicePassthrough = []string{"_capture_expression"}
	case "bash":
		// Bash's external extglob token is intentionally broad. In merged LALR
		// states, reduce-only lookaheads can otherwise ask the scanner for
		// extglob_pattern at command-substitution delimiters and overconsume.
		g.SuppressEquivalentExternalReduceLookaheads = true
		// Bash's scanner also classifies whitespace-sensitive command
		// arguments. Some of those tokens only become valid after reducing the
		// preceding word, so expose this narrow set to the scanner through the
		// external lex-state rows without broadening extglob_pattern.
		g.ExternalReduceFollowLookaheads = []string{"file_descriptor", "test_operator", "$", "{", "(", "<<", "<<-"}
		// Bash's number literals are anonymous regex leaves inside the visible
		// number rule. They overlap the broad word token on strings like "-9";
		// tree-sitter's lexer prefers the number pattern on equal length.
		g.PriorityInlinePatterns = []string{
			"-?(0x)?[0-9]+(#[0-9A-Za-z@_]+)?",
			"-?(0x)?[0-9]+#",
		}
	case "fortran":
		// Fortran has no reserved words. Its grammar routes keyword-shaped
		// tokens back through identifier and declares conflicts to let parser
		// context decide whether a word like "data" is a statement keyword or
		// a callable identifier.
		g.BinaryRepeatMode = true
		g.PreserveKeywordIdentifierConflicts = true
	case "python":
		// Python benefits from tree-sitter's binary repeat helper shape for
		// broad corpus parity, but its soft `type` alias syntax needs the early
		// LR(1) conflict context preserved. Otherwise large-grammar merge
		// compaction can deterministically choose the primary-expression path.
		g.BinaryRepeatMode = true
		g.ExactPrefixStates = 999999
	case "gomod":
		// Go module's bracketed retract intervals need the `retract_spec`
		// reduce lookahead kept distinct through the closing `)` of grouped
		// retract directives. LALR merge compaction otherwise gives the DFA a
		// state that skips the close delimiter and truncates the parse.
		g.ExactPrefixStates = 999999
	case "javascript", "typescript", "tsx", "sql", "d", "objc", "perl":
		// These grammars rely heavily on tree-sitter's binary repeat helper
		// shape. Keeping the upstream lowering avoids large state blowups and
		// preserves upstream ambiguity handling for imported grammars.
		g.BinaryRepeatMode = true
		if g.Name == "javascript" {
			g.FlattenGeneratedRepeatAux = true
			g.ReuseRepeatAuxForParents = []string{"jsx_opening_element", "jsx_self_closing_element"}
		}
	case "powershell":
		// PowerShell's string/command repeat helpers carry broad content-token
		// lookaheads. The upstream binary repeat shape keeps those lookaheads
		// from leaking into plain variable assignment lex modes.
		g.BinaryRepeatMode = true
	case "promql":
		// PromQL's operator grammar relies on hidden pass-through reductions
		// through _query and _series_matcher to complete higher-precedence
		// operands before lower-precedence operator shifts.
		g.PreserveHiddenChoicePassthrough = []string{"_query", "_series_matcher"}
	}
}

func applyImportGrammarPostShapeHints(g *Grammar) {
	if g == nil {
		return
	}
	switch g.Name {
	case "perl":
		if _, ok := g.Rules["heredoc_content"]; ok {
			// Perl models heredoc bodies as grammar extras that start and end in
			// the external scanner. Importing the full interpolation grammar into
			// a nonterminal-extra chain makes table generation unbounded for this
			// shape; keep the scanner-delimited body path and leave richer heredoc
			// interpolation structure to a scanner-aware follow-up.
			g.Rules["heredoc_content"] = Seq(
				Sym("_heredoc_start"),
				Repeat(Choice(
					Sym("_heredoc_middle"),
					Sym("escape_sequence"),
				)),
				Sym("heredoc_end"),
			)
		}
	}
}

// ImportGrammarJSON parses a tree-sitter grammar.json file (the canonical
// resolved form generated by `tree-sitter generate`) and returns a Grammar IR.
// This is more reliable than ImportGrammarJS because grammar.json has no
// require() calls, helper functions, or other JavaScript-specific constructs.
func ImportGrammarJSON(data []byte) (*Grammar, error) {
	var raw jsonGrammar
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse grammar.json: %w", err)
	}

	g := NewGrammar(raw.Name)
	applyImportGrammarShapeHints(g)

	if raw.Gotreesitter != nil {
		g.WantsForest = raw.Gotreesitter.WantsForest
	}

	// Build named precedence → numeric value mapping from the precedences array.
	// Each level is an ordered list from highest to lowest precedence.
	// STRING entries define named precedence values.
	namedPrecs := buildNamedPrecMap(raw.Precedences)

	// Store the full precedences table (including SYMBOL entries) for use
	// during LR conflict resolution. SYMBOL entries define rule-level
	// precedence ordering (e.g. update_expression > logical_and) that
	// cannot be captured by numeric prec values alone.
	g.Precedences = importPrecedenceLevels(raw.Precedences)

	conv := &jsonConverter{namedPrecs: namedPrecs}

	// Import rules in order.
	for _, name := range raw.ruleOrder {
		rule, err := conv.convertRule(raw.Rules[name])
		if err != nil {
			return nil, fmt.Errorf("rule %q: %w", name, err)
		}
		g.Define(name, rule)
	}

	// Import extras.
	for _, extra := range raw.Extras {
		rule, err := conv.convertRule(extra)
		if err != nil {
			return nil, fmt.Errorf("extras: %w", err)
		}
		g.Extras = append(g.Extras, rule)
	}

	// Import conflicts.
	for _, group := range raw.Conflicts {
		var names []string
		names = append(names, group...)
		if len(names) > 0 {
			g.Conflicts = append(g.Conflicts, names)
		}
	}

	// Import externals.
	for _, ext := range raw.Externals {
		rule, err := conv.convertRule(ext)
		if err != nil {
			return nil, fmt.Errorf("externals: %w", err)
		}
		g.Externals = append(g.Externals, rule)
	}

	// Import inline rules.
	g.Inline = raw.Inline

	// Import word token.
	if raw.Word != "" {
		g.Word = raw.Word
	}

	// Import reserved word sets in source order. The first set is the global
	// reserved set and applies even when no production uses a RESERVED wrapper.
	for _, name := range raw.reservedOrder {
		members := raw.Reserved[name]
		rules := make([]*Rule, 0, len(members))
		for _, member := range members {
			rule, err := conv.convertRule(member)
			if err != nil {
				return nil, fmt.Errorf("reserved %q: %w", name, err)
			}
			rules = append(rules, rule)
		}
		g.ReservedWordSets = append(g.ReservedWordSets, ReservedWordSet{
			Name:  name,
			Rules: rules,
		})
	}

	// A present but empty "reserved" object is kept, so that an export gives
	// the text back (generators since v0.25 write it).
	g.EmptyReserved = raw.Reserved != nil && len(raw.reservedOrder) == 0

	// Import supertypes.
	g.Supertypes = raw.Supertypes

	applyImportGrammarPostShapeHints(g)

	return g, nil
}

// buildPrecMaps builds two precedence maps from the precedences array:
//   - namedPrecs: STRING entry name → numeric value (for resolving named precs
//     like "logical_and" used in PREC_LEFT("logical_and", ...))
//   - symbolPrecs: SYMBOL entry name → numeric value (for overriding the outer
//     PREC value of entire rules like update_expression)
//
// buildNamedPrecMap builds a mapping from named precedence strings to numeric
// values. Levels are ordered from highest to lowest precedence; within each
// level, earlier entries have higher precedence. Values are assigned globally
// across all levels so that entries in earlier levels always outrank entries
// in later levels.
func buildNamedPrecMap(rawLevels []json.RawMessage) map[string]int {
	// First pass: collect all STRING entries across all levels in order.
	type precEntry struct {
		name      string
		globalIdx int
	}
	var all []precEntry
	for _, rawLevel := range rawLevels {
		var entries []jsonPrecEntry
		if err := json.Unmarshal(rawLevel, &entries); err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.Type == "STRING" && entry.Value != "" {
				all = append(all, precEntry{name: entry.Value, globalIdx: len(all)})
			}
		}
	}

	// Second pass: assign values so first entry gets highest value.
	m := make(map[string]int, len(all))
	total := len(all)
	for _, e := range all {
		val := total - 1 - e.globalIdx
		if existing, ok := m[e.name]; !ok || val > existing {
			m[e.name] = val
		}
	}
	return m
}

// importPrecedenceLevels converts raw JSON precedence levels into the Grammar
// IR's PrecEntry format.
func importPrecedenceLevels(rawLevels []json.RawMessage) [][]PrecEntry {
	var levels [][]PrecEntry
	for _, rawLevel := range rawLevels {
		var entries []jsonPrecEntry
		if err := json.Unmarshal(rawLevel, &entries); err != nil {
			continue
		}
		var level []PrecEntry
		for _, e := range entries {
			switch {
			case e.Type == "STRING" && e.Value != "":
				level = append(level, PrecEntry{Name: e.Value})
			case e.Type == "SYMBOL" && e.Name != "":
				level = append(level, PrecEntry{IsSymbol: true, Name: e.Name})
			}
		}
		if len(level) > 0 {
			levels = append(levels, level)
		}
	}
	return levels
}

// grammarJSONExtensions holds gotreesitter-specific settings that extend the
// standard tree-sitter grammar.json under a "gotreesitter" object. tree-sitter's
// own tooling ignores this key; gotreesitter reads it during ImportGrammarJSON
// and writes it back during ExportGrammarJSON (only when set).
type grammarJSONExtensions struct {
	// WantsForest opts the assembled Language into the GSS-forest GLR fast path
	// (see gotreesitter.Language.WantsForest). Lets an existing grammar enable
	// forest declaratively via grammar.json — no code change, no fork.
	WantsForest bool `json:"wantsForest,omitempty"`
}

// jsonGrammar is the top-level structure of a grammar.json file.
type jsonGrammar struct {
	Name          string                       `json:"name"`
	Rules         map[string]json.RawMessage   `json:"rules"`
	Extras        []json.RawMessage            `json:"extras"`
	Conflicts     [][]string                   `json:"conflicts"`
	Externals     []json.RawMessage            `json:"externals"`
	Inline        []string                     `json:"inline"`
	Supertypes    []string                     `json:"supertypes"`
	Word          string                       `json:"word"`
	Reserved      map[string][]json.RawMessage `json:"reserved"`
	Precedences   []json.RawMessage            `json:"precedences"`
	Gotreesitter  *grammarJSONExtensions       `json:"gotreesitter,omitempty"`
	ruleOrder     []string                     // populated during UnmarshalJSON
	reservedOrder []string                     // populated during UnmarshalJSON
}

// jsonPrecEntry is an entry in the precedences array.
type jsonPrecEntry struct {
	Type  string `json:"type"`
	Value string `json:"value"` // for STRING entries
	Name  string `json:"name"`  // for SYMBOL entries
}

// UnmarshalJSON implements custom unmarshaling to preserve rule order.
func (g *jsonGrammar) UnmarshalJSON(data []byte) error {
	// First pass: use a decoder to extract rule order.
	type Alias jsonGrammar
	if err := json.Unmarshal(data, (*Alias)(g)); err != nil {
		return err
	}

	// Second pass: extract rule order from the raw JSON.
	// json.Decoder preserves object key order.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	if rulesRaw, ok := raw["rules"]; ok {
		g.ruleOrder = extractKeyOrder(rulesRaw)
	}
	if reservedRaw, ok := raw["reserved"]; ok {
		g.reservedOrder = extractKeyOrder(reservedRaw)
	}

	return nil
}

// extractKeyOrder extracts the key order from a JSON object.
func extractKeyOrder(data json.RawMessage) []string {
	dec := json.NewDecoder(jsonReader(data))
	t, err := dec.Token()
	if err != nil || t != json.Delim('{') {
		return nil
	}

	var keys []string
	seen := make(map[string]bool)
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			break
		}
		key, ok := t.(string)
		if !ok {
			break
		}
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
		// Skip the value.
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			break
		}
	}
	return keys
}

// jsonReader wraps a byte slice to implement io.Reader.
type jsonReaderImpl struct {
	data []byte
	pos  int
}

func jsonReader(data []byte) *jsonReaderImpl {
	return &jsonReaderImpl{data: data}
}

// Read copies the next unread bytes of the data into p and advances the read
// position. It returns io.EOF once all bytes are read.
func (r *jsonReaderImpl) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

// jsonRuleNode is the JSON representation of a rule node.
type jsonRuleNode struct {
	Type        string            `json:"type"`
	Value       interface{}       `json:"value"`        // string for STRING/PATTERN/named PREC*, int for PREC*
	Name        string            `json:"name"`         // for SYMBOL, FIELD
	ContextName string            `json:"context_name"` // for RESERVED
	Content     json.RawMessage   `json:"content"`      // for wrappers (TOKEN, PREC*, REPEAT, RESERVED, etc.)
	Members     []json.RawMessage `json:"members"`      // for SEQ, CHOICE
	Named       bool              `json:"named"`        // for ALIAS
	Flags       string            `json:"flags"`        // for PATTERN: "i" = case-insensitive
}

// jsonConverter holds context for converting grammar.json rules.
type jsonConverter struct {
	namedPrecs map[string]int // named precedence → numeric value
}

// convertRule converts a grammar.json rule node to a Grammar Rule.
func (c *jsonConverter) convertRule(data json.RawMessage) (*Rule, error) {
	var node jsonRuleNode
	if err := json.Unmarshal(data, &node); err != nil {
		return nil, fmt.Errorf("unmarshal rule: %w", err)
	}

	switch node.Type {
	case "STRING":
		val, ok := node.Value.(string)
		if !ok {
			return nil, fmt.Errorf("STRING value not a string: %v", node.Value)
		}
		return Str(val), nil

	case "PATTERN":
		val, ok := node.Value.(string)
		if !ok {
			return nil, fmt.Errorf("PATTERN value not a string: %v", node.Value)
		}
		if strings.Contains(node.Flags, "i") {
			val = makeCaseInsensitivePattern(val)
		}
		return Pat(val), nil

	case "SYMBOL":
		return Sym(node.Name), nil

	case "BLANK":
		return Blank(), nil

	case "SEQ":
		children, err := c.convertRuleList(node.Members)
		if err != nil {
			return nil, fmt.Errorf("SEQ: %w", err)
		}
		return Seq(children...), nil

	case "CHOICE":
		children, err := c.convertRuleList(node.Members)
		if err != nil {
			return nil, fmt.Errorf("CHOICE: %w", err)
		}
		return Choice(children...), nil

	case "REPEAT":
		child, err := c.convertRule(node.Content)
		if err != nil {
			return nil, fmt.Errorf("REPEAT: %w", err)
		}
		return Repeat(child), nil

	case "REPEAT1":
		child, err := c.convertRule(node.Content)
		if err != nil {
			return nil, fmt.Errorf("REPEAT1: %w", err)
		}
		return Repeat1(child), nil

	case "TOKEN":
		child, err := c.convertRule(node.Content)
		if err != nil {
			return nil, fmt.Errorf("TOKEN: %w", err)
		}
		return Token(child), nil

	case "IMMEDIATE_TOKEN":
		child, err := c.convertRule(node.Content)
		if err != nil {
			return nil, fmt.Errorf("IMMEDIATE_TOKEN: %w", err)
		}
		return ImmToken(child), nil

	case "PREC":
		return c.convertPrecRule(node, func(n int, r *Rule) *Rule {
			return Prec(n, r)
		})

	case "PREC_LEFT":
		return c.convertPrecRule(node, func(n int, r *Rule) *Rule {
			return PrecLeft(n, r)
		})

	case "PREC_RIGHT":
		return c.convertPrecRule(node, func(n int, r *Rule) *Rule {
			return PrecRight(n, r)
		})

	case "PREC_DYNAMIC":
		return c.convertPrecRule(node, func(n int, r *Rule) *Rule {
			return PrecDynamic(n, r)
		})

	case "FIELD":
		child, err := c.convertRule(node.Content)
		if err != nil {
			return nil, fmt.Errorf("FIELD: %w", err)
		}
		return Field(node.Name, child), nil

	case "ALIAS":
		child, err := c.convertRule(node.Content)
		if err != nil {
			return nil, fmt.Errorf("ALIAS: %w", err)
		}
		val, ok := node.Value.(string)
		if !ok {
			return nil, fmt.Errorf("ALIAS value not a string: %v", node.Value)
		}
		return Alias(child, val, node.Named), nil

	case "RESERVED":
		child, err := c.convertRule(node.Content)
		if err != nil {
			return nil, fmt.Errorf("RESERVED: %w", err)
		}
		return Reserved(node.ContextName, child), nil

	default:
		return nil, fmt.Errorf("unsupported rule type %q", node.Type)
	}
}

// convertPrecRule handles PREC/PREC_LEFT/PREC_RIGHT/PREC_DYNAMIC nodes.
// Preserves named precedence strings in Rule.Value for TableBuilderTreeSitter
// while also resolving numeric values via namedPrecs for legacy normalization.
func (c *jsonConverter) convertPrecRule(node jsonRuleNode, make_ func(int, *Rule) *Rule) (*Rule, error) {
	prec := 0
	precName := ""
	switch v := node.Value.(type) {
	case float64:
		prec = int(v)
	case int:
		prec = v
	case string:
		precName = v
		if val, ok := c.namedPrecs[v]; ok {
			prec = val
		}
	}

	child, err := c.convertRule(node.Content)
	if err != nil {
		return nil, err
	}
	r := make_(prec, child)
	if precName != "" {
		r.Value = precName
	}
	return r, nil
}

// convertRuleList converts a list of JSON rule nodes to Rules.
func (c *jsonConverter) convertRuleList(members []json.RawMessage) ([]*Rule, error) {
	rules := make([]*Rule, len(members))
	for i, m := range members {
		r, err := c.convertRule(m)
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", i, err)
		}
		rules[i] = r
	}
	return rules, nil
}

// makeCaseInsensitivePattern converts a regex pattern to case-insensitive
// form by expanding ASCII letters to character classes. For example, "DUP"
// becomes "[dD][uU][pP]".
//
// Inside a character class the function expands each letter range x-y to
// x-yX-Y, so both cases of the range match without also pulling in the
// unrelated code points between the two cases (for example the punctuation
// between 'Z' and 'a'). A lone letter inside a class expands in place to
// both cases, with no extra brackets. Outside a class the function keeps
// the original single-letter [xX] wrapping.
//
// An escape sequence — \d, \n, \p{Lu}, \P{Lu}, \pL, \u{1F600}, \uABCD,
// \U0001F600, \xFF, and so on — passes through unchanged everywhere it
// appears. Case does not apply to an escape sequence, and folding the
// letters inside one would corrupt it (for example turning \p{Lu} into a
// broken property escape).
func makeCaseInsensitivePattern(pattern string) string {
	runes := []rune(pattern)
	n := len(runes)
	var b strings.Builder
	b.Grow(len(pattern) * 4)
	inClass := false
	for i := 0; i < n; {
		ch := runes[i]
		if ch == '\\' {
			escLen := caseInsensitiveEscapeLength(runes[i:])
			b.WriteString(string(runes[i : i+escLen]))
			i += escLen
			continue
		}
		if ch == '[' {
			inClass = true
			b.WriteRune(ch)
			i++
			continue
		}
		if ch == ']' {
			inClass = false
			b.WriteRune(ch)
			i++
			continue
		}
		if inClass && isASCIILetter(ch) && i+2 < n && runes[i+1] == '-' && isASCIILetter(runes[i+2]) {
			lo, hi := ch, runes[i+2]
			if (lo <= 'Z') != (hi <= 'Z') {
				// A mixed-case range such as A-z or Z-a: keep the original
				// range (so punctuation between 'Z' and 'a' still matches)
				// and add the case-folded counterparts of the letters it
				// covers, unless a counterpart is already inside the range.
				b.WriteRune(lo)
				b.WriteRune('-')
				b.WriteRune(hi)
				// Uppercase part lo..'Z' folded to lowercase.
				if lo >= 'A' && lo <= 'Z' {
					upHi := hi
					if upHi > 'Z' {
						upHi = 'Z'
					}
					if lo <= upHi {
						cLo, cHi := swapASCIILetterCase(lo), swapASCIILetterCase(upHi)
						if cLo < lo || cHi > hi {
							if cLo == cHi {
								b.WriteRune(cLo)
							} else {
								b.WriteRune(cLo)
								b.WriteRune('-')
								b.WriteRune(cHi)
							}
						}
					}
				}
				// Lowercase part 'a'..hi folded to uppercase.
				if hi >= 'a' && hi <= 'z' {
					loLo := lo
					if loLo < 'a' {
						loLo = 'a'
					}
					if loLo <= hi {
						cLo, cHi := swapASCIILetterCase(loLo), swapASCIILetterCase(hi)
						if cLo < lo || cHi > hi {
							if cLo == cHi {
								b.WriteRune(cLo)
							} else {
								b.WriteRune(cLo)
								b.WriteRune('-')
								b.WriteRune(cHi)
							}
						}
					}
				}
				i += 3
				// A folded member can end in a single letter, so a literal
				// '-' right after the range would join it into a new range
				// ([Z-a-0] would become [Z-azA-0], with the reversed range
				// A-0). Escape that '-' so it stays a literal.
				if i < n && runes[i] == '-' {
					b.WriteString(`\-`)
					i++
				}
				continue
			}
			// A letter range x-y: keep the original range and add its
			// swapped-case counterpart, so "a-f" becomes "a-fA-F" rather
			// than the single wide, wrong range "A-f".
			b.WriteRune(lo)
			b.WriteRune('-')
			b.WriteRune(hi)
			b.WriteRune(swapASCIILetterCase(lo))
			b.WriteRune('-')
			b.WriteRune(swapASCIILetterCase(hi))
			i += 3
			continue
		}
		if isASCIILetter(ch) {
			lo := rune(ch | 0x20)
			up := rune(ch &^ 0x20)
			if inClass {
				// Inside a character class, add both cases in place.
				b.WriteRune(lo)
				b.WriteRune(up)
			} else {
				// Outside a class, wrap the letter in its own class.
				b.WriteRune('[')
				b.WriteRune(lo)
				b.WriteRune(up)
				b.WriteRune(']')
			}
			i++
			continue
		}
		b.WriteRune(ch)
		i++
	}
	return b.String()
}

func isASCIILetter(ch rune) bool {
	return (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z')
}

// swapASCIILetterCase returns ch with its case flipped. It returns non-ASCII
// letters unchanged.
func swapASCIILetterCase(ch rune) rune {
	if !isASCIILetter(ch) {
		return ch
	}
	return ch ^ 0x20
}

func isHexDigit(ch rune) bool {
	return (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')
}

// caseInsensitiveEscapeLength returns the length, in runes, of the escape
// sequence starting at runes[0]. The caller must pass a slice whose first
// rune is a backslash. The function mirrors the escape grammar this
// package's own regex parser (regex.go) accepts, so it treats each
// multi-character escape as one atomic token. makeCaseInsensitivePattern
// then copies the token through without folding the case of any letter
// inside it:
//
//   - \p{...} and \P{...}: a Unicode property escape, up to the closing '}'.
//   - \pL and \PL: the single-letter property shorthand.
//   - \u{...}: a braced Unicode code point escape, up to the closing '}'.
//   - \uXXXX: a fixed-width Unicode escape of up to 4 hex digits.
//   - \U{...}: a braced long Unicode code point escape, up to the closing '}'.
//   - \UXXXXXXXX: a fixed-width long Unicode escape of up to 8 hex digits.
//   - \x{...}: a braced hex escape, up to the closing '}'.
//   - \xHH: a fixed-width hex escape of up to 2 hex digits.
//   - any other \c: an ordinary single-character escape.
//
// An unterminated brace escape consumes the rest of the input rather than
// guessing where it ends; a dangling trailing backslash consumes itself.
func caseInsensitiveEscapeLength(runes []rune) int {
	n := len(runes)
	if n == 0 || runes[0] != '\\' {
		return 0
	}
	if n == 1 {
		return 1
	}
	switch runes[1] {
	case 'p', 'P':
		if n > 2 && runes[2] == '{' {
			return braceEscapeLength(runes)
		}
		if n > 2 && unicode.IsLetter(runes[2]) {
			return 3 // single-letter property shorthand, e.g. \pL
		}
		return 2 // malformed input the regex parser will reject on its own
	case 'u', 'U', 'x':
		if n > 2 && runes[2] == '{' {
			return braceEscapeLength(runes)
		}
		maxHexDigits := 4 // \uXXXX
		switch runes[1] {
		case 'U':
			maxHexDigits = 8 // \UXXXXXXXX
		case 'x':
			maxHexDigits = 2 // \xHH
		}
		end := 2
		limit := 2 + maxHexDigits
		for end < n && end < limit && isHexDigit(runes[end]) {
			end++
		}
		return end
	default:
		return 2 // ordinary single-character escape, e.g. \d, \s, \n, \\
	}
}

// braceEscapeLength returns the length, in runes, of a brace-delimited
// escape whose opening '{' sits at runes[2] (immediately after the
// backslash and its one-letter kind, as in \p{...}, \u{...}, or \x{...}).
// An unterminated brace consumes the rest of the input.
func braceEscapeLength(runes []rune) int {
	n := len(runes)
	for i := 3; i < n; i++ {
		if runes[i] == '}' {
			return i + 1
		}
	}
	return n
}
