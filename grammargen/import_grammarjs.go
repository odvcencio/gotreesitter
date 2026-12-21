package grammargen

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/odvcencio/gotreesitter"
)

// jsGrammarProvider supplies the JavaScript tree-sitter language used to parse
// grammar.js files. It is injected (rather than importing the grammars registry
// directly) so that grammargen does NOT depend on gotreesitter/grammars — that
// coupling otherwise forces every consumer that merely *defines* a grammar via
// this DSL to link all ~200 embedded grammars (~22MB). Register it by
// blank-importing github.com/odvcencio/gotreesitter/grammargen/grammarjs, or by
// calling SetJSGrammarProvider directly.
var jsGrammarProvider func() *gotreesitter.Language

// SetJSGrammarProvider registers the JavaScript language provider used by
// ImportGrammarJS. The grammargen/grammarjs subpackage calls this from an init
// func with grammars.JavascriptLanguage.
func SetJSGrammarProvider(provider func() *gotreesitter.Language) {
	jsGrammarProvider = provider
}

// ImportGrammarJS parses a tree-sitter grammar.js file and returns a Grammar IR.
// It uses gotreesitter's own JavaScript grammar to parse the file — the
// full-circle capability of gotreesitter parsing its own input format. The JS
// grammar must be registered first (blank-import .../grammargen/grammarjs).
func ImportGrammarJS(source []byte) (*Grammar, error) {
	if jsGrammarProvider == nil {
		return nil, fmt.Errorf("grammar.js import requires a JS grammar provider; blank-import github.com/odvcencio/gotreesitter/grammargen/grammarjs (or call SetJSGrammarProvider)")
	}
	lang := jsGrammarProvider()
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(source)
	if err != nil {
		return nil, fmt.Errorf("parse grammar.js: %w", err)
	}

	root := tree.RootNode()
	imp := &jsImporter{
		source: source,
		lang:   lang,
	}

	return imp.extract(root)
}

type jsImporter struct {
	source               []byte
	lang                 *gotreesitter.Language
	helperFuncs          map[string]*gotreesitter.Node // top-level function declarations (commaSep, etc.)
	arrowConstHelpers    map[string]*gotreesitter.Node // top-level `const NAME = (...) => EXPR` declarations
	paramSubst           map[string]*Rule              // active parameter substitutions for helper inlining
	localConsts          map[string]*gotreesitter.Node // local const declarations in current rule body
	topLevelConsts       map[string]map[string]int     // top-level const objects: PREC.control → int
	topLevelStringArrays map[string][]string           // top-level const string arrays: const NAME = ["a", "b"]
	namedPrecs           map[string]int                // grammar precedences: "end" → numeric value

	// Expansion guards: active expansions keyed by source-node
	// identity and kind, an ordered stack for diagnostics, and a work counter
	// that is reset at the start of each top-level rule (so the visit budget
	// applies per rule, not per import) so cyclic or exponentially-doubling
	// helper/local/mapped expansions fail with an ordinary error instead of
	// exhausting the stack.
	expansionStack     []jsExpansionFrame
	activeExpansions   map[jsExpansionKey]bool
	expansionWork      int
	totalExpansionWork int // never reset: charged against the per-import cap
}

// Bounds on helper/local/mapped expansion: at most 256 active
// expansions at once, and at most 100000 charged visits within a single
// top-level rule (the visit counter is reset per rule; see extractRules).
// The per-import cap bounds the total across all rules: without it, many
// rules each just under the per-rule budget could take tens of seconds.
// 5,000,000 is far above real grammars (the heaviest of 271 measured real
// grammar.js files used 292 visits in its largest rule).
const (
	maxActiveJSExpansions   = 256
	maxJSExpansionWork      = 100000
	maxJSExpansionTotalWork = 5000000
)

type jsExpansionKey struct {
	kind       string
	typ        string
	start, end uint32
}

type jsExpansionFrame struct {
	kind string
	name string
}

// jsEnvFrame is one lexical environment frame: parameter substitutions plus
// local initializer bindings. Helper and mapped-helper calls save
// the caller's frame, install their own, and restore on every return path.
type jsEnvFrame struct {
	paramSubst  map[string]*Rule
	localConsts map[string]*gotreesitter.Node
}

func (imp *jsImporter) envFrame() jsEnvFrame {
	return jsEnvFrame{paramSubst: imp.paramSubst, localConsts: imp.localConsts}
}

func (imp *jsImporter) restoreEnvFrame(f jsEnvFrame) {
	imp.paramSubst = f.paramSubst
	imp.localConsts = f.localConsts
}

func (imp *jsImporter) expansionChain(extra string) string {
	names := make([]string, 0, len(imp.expansionStack)+1)
	for _, f := range imp.expansionStack {
		names = append(names, f.name)
	}
	if extra != "" {
		names = append(names, extra)
	}
	return strings.Join(names, " -> ")
}

func (imp *jsImporter) chargeExpansionWork(what string) error {
	imp.expansionWork++
	imp.totalExpansionWork++
	if imp.expansionWork > maxJSExpansionWork {
		return fmt.Errorf("expansion work budget exceeded (limit %d visits) at %s: %s", maxJSExpansionWork, what, imp.expansionChain(""))
	}
	if imp.totalExpansionWork > maxJSExpansionTotalWork {
		return fmt.Errorf("per-import expansion work budget exceeded (limit %d visits) at %s: %s", maxJSExpansionTotalWork, what, imp.expansionChain(""))
	}
	return nil
}

// enterExpansion marks the declaration rooted at n active under kind and
// returns the exit closure. Re-entering the same declaration while it is
// active is a cyclic expansion; sibling and nested-argument calls are not
// active at the same time because callers convert arguments before entering
// and exit on return.
func (imp *jsImporter) enterExpansion(kind, name string, n *gotreesitter.Node) (func(), error) {
	key := jsExpansionKey{kind: kind, typ: imp.nodeType(n), start: n.StartByte(), end: n.EndByte()}
	if imp.activeExpansions == nil {
		imp.activeExpansions = make(map[jsExpansionKey]bool)
	}
	if imp.activeExpansions[key] {
		return nil, fmt.Errorf("recursive expansion of %s %q: %s", kind, name, imp.expansionChain(name))
	}
	if len(imp.expansionStack) >= maxActiveJSExpansions {
		return nil, fmt.Errorf("expansion depth limit exceeded (limit %d active expansions) entering %s %q: %s", maxActiveJSExpansions, kind, name, imp.expansionChain(name))
	}
	if err := imp.chargeExpansionWork(kind + " " + name); err != nil {
		return nil, err
	}
	imp.activeExpansions[key] = true
	imp.expansionStack = append(imp.expansionStack, jsExpansionFrame{kind: kind, name: name})
	return func() {
		delete(imp.activeExpansions, key)
		imp.expansionStack = imp.expansionStack[:len(imp.expansionStack)-1]
	}, nil
}

// nodeText returns the source text of a node.
func (imp *jsImporter) nodeText(n *gotreesitter.Node) string {
	return string(imp.source[n.StartByte():n.EndByte()])
}

// nodeType returns the type name of a node.
func (imp *jsImporter) nodeType(n *gotreesitter.Node) string {
	return n.Type(imp.lang)
}

// namedChildrenWithoutComments returns the semantic children of a JavaScript
// list or object. Comments do not contribute to a resolved grammar.
func (imp *jsImporter) namedChildrenWithoutComments(n *gotreesitter.Node) []*gotreesitter.Node {
	children := make([]*gotreesitter.Node, 0, n.NamedChildCount())
	for i := 0; i < int(n.NamedChildCount()); i++ {
		child := n.NamedChild(i)
		if imp.nodeType(child) != "comment" {
			children = append(children, child)
		}
	}
	return children
}

func (imp *jsImporter) firstNamedChildWithoutComments(n *gotreesitter.Node) *gotreesitter.Node {
	for i := 0; i < int(n.NamedChildCount()); i++ {
		child := n.NamedChild(i)
		if imp.nodeType(child) != "comment" {
			return child
		}
	}
	return nil
}

// extract walks the AST to find module.exports = grammar({...}) and extracts
// all grammar components.
func (imp *jsImporter) extract(root *gotreesitter.Node) (*Grammar, error) {
	// Collect top-level helper functions (commaSep, sep, etc.) before processing grammar.
	imp.collectHelperFunctions(root)
	// Collect top-level arrow-const helpers (const opLeft = ($, key) => ...).
	imp.collectArrowConstHelpers(root)
	// Collect top-level const objects (PREC = {...}) for member expression resolution.
	imp.collectTopLevelConsts(root)

	grammarObj, err := imp.findGrammarCall(root)
	if err != nil {
		return nil, err
	}
	imp.expansionWork = 0
	precs, namedPrecs, err := imp.extractTypedPrecs(grammarObj)
	if err != nil {
		return nil, fmt.Errorf("precedences: %w", err)
	}
	imp.namedPrecs = namedPrecs

	g := NewGrammar("")
	g.Precedences = precs

	for _, child := range imp.namedChildrenWithoutComments(grammarObj) {
		if imp.nodeType(child) != "pair" {
			continue
		}

		key := imp.getPairKey(child)
		value := imp.getPairValue(child)

		switch key {
		case "name":
			g.Name = imp.extractStringValue(value)

		case "rules":
			if err := imp.extractRules(value, g); err != nil {
				return nil, fmt.Errorf("extract rules: %w", err)
			}

		case "extras":
			imp.expansionWork = 0
			extras, err := imp.extractRuleArray(value)
			if err != nil {
				return nil, fmt.Errorf("extract extras: %w", err)
			}
			g.Extras = extras

		case "conflicts":
			imp.expansionWork = 0
			conflicts, err := imp.extractConflicts(value)
			if err != nil {
				return nil, fmt.Errorf("extract conflicts: %w", err)
			}
			g.Conflicts = conflicts

		case "externals":
			imp.expansionWork = 0
			externals, err := imp.extractExternals(value)
			if err != nil {
				return nil, fmt.Errorf("extract externals: %w", err)
			}
			g.Externals = externals

		case "inline":
			imp.expansionWork = 0
			g.Inline = imp.extractStringArray(value)

		case "word":
			imp.expansionWork = 0
			g.Word = imp.extractWordRef(value)

		case "supertypes":
			imp.expansionWork = 0
			g.Supertypes = imp.extractStringArray(value)

		case "reserved":
			imp.expansionWork = 0
			reservedSets, emptyReserved, err := imp.extractReservedWordSets(value)
			if err != nil {
				return nil, fmt.Errorf("extract reserved: %w", err)
			}
			g.ReservedWordSets = reservedSets
			g.EmptyReserved = emptyReserved
		}
	}

	applyImportGrammarShapeHints(g)
	return g, nil
}

// extractTypedPrecs extracts grammar-level precedence groups from
// precedences: $ => [[...], ...] as typed levels, preserving group and
// entry order and the distinction between string precedence names
// (PrecEntry{Name}) and rule references (PrecEntry{IsSymbol: true}).
// It also derives the STRING-only named precedence ranks using the same
// policy as the JSON importer. Malformed declarations are errors.
func (imp *jsImporter) extractTypedPrecs(grammarObj *gotreesitter.Node) ([][]PrecEntry, map[string]int, error) {
	if grammarObj == nil || imp.nodeType(grammarObj) != "object" {
		return nil, nil, nil
	}
	// Extracting a block-bodied precedences arrow may collect local consts;
	// keep that out of the importer's environments.
	saved := imp.envFrame()
	defer imp.restoreEnvFrame(saved)

	for _, child := range imp.namedChildrenWithoutComments(grammarObj) {
		if imp.nodeType(child) != "pair" || imp.getPairKey(child) != "precedences" {
			continue
		}
		value := imp.getPairValue(child)
		body := imp.extractArrowBody(value)
		if body == nil {
			body = value
		}
		if body == nil || imp.nodeType(body) != "array" {
			return nil, nil, fmt.Errorf("expected an array of precedence groups")
		}
		var levels [][]PrecEntry
		for groupIdx, group := range imp.namedChildrenWithoutComments(body) {
			if imp.nodeType(group) != "array" {
				return nil, nil, fmt.Errorf("group %d is not an array: %s", groupIdx, truncate(imp.nodeText(group), 80))
			}
			var level []PrecEntry
			for entryIdx, entry := range imp.namedChildrenWithoutComments(group) {
				switch imp.nodeType(entry) {
				case "string", "template_string":
					name, err := imp.stringLiteralValue(entry)
					if err != nil {
						return nil, nil, fmt.Errorf("group %d entry %d: %w", groupIdx, entryIdx, err)
					}
					if name == "" {
						return nil, nil, fmt.Errorf("group %d entry %d: empty precedence name is not supported by this importer", groupIdx, entryIdx)
					}
					level = append(level, PrecEntry{Name: name})
				case "member_expression":
					prop := imp.extractMemberProp(entry)
					if prop == "" {
						return nil, nil, fmt.Errorf("group %d entry %d has an empty symbol name: %s", groupIdx, entryIdx, truncate(imp.nodeText(entry), 80))
					}
					level = append(level, PrecEntry{IsSymbol: true, Name: prop})
				default:
					return nil, nil, fmt.Errorf("group %d entry %d has unsupported type %q: %s", groupIdx, entryIdx, imp.nodeType(entry), truncate(imp.nodeText(entry), 80))
				}
			}
			if len(level) > 0 {
				levels = append(levels, level)
			}
		}
		return levels, buildNamedPrecMapFromLevels(levels), nil
	}
	return nil, nil, nil
}

// findGrammarCall locates the grammar({...}) call expression and returns
// the object argument.
func (imp *jsImporter) findGrammarCall(root *gotreesitter.Node) (*gotreesitter.Node, error) {
	var result *gotreesitter.Node

	var walk func(n *gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if result != nil {
			return
		}

		if imp.nodeType(n) == "call_expression" {
			fn := n.ChildByFieldName("function", imp.lang)
			if fn != nil && imp.nodeText(fn) == "grammar" {
				args := n.ChildByFieldName("arguments", imp.lang)
				if args != nil {
					firstArg := imp.firstNamedChildWithoutComments(args)
					if firstArg == nil {
						return
					}
					if imp.nodeType(firstArg) == "object" {
						result = firstArg
						return
					}
				}
			}
		}

		for i := 0; i < int(n.ChildCount()); i++ {
			walk(n.Child(i))
		}
	}
	walk(root)

	if result == nil {
		return nil, fmt.Errorf("could not find grammar({...}) call in source")
	}
	return result, nil
}

// getPairKey extracts the key string from an object pair node.
func (imp *jsImporter) getPairKey(pair *gotreesitter.Node) string {
	key := pair.ChildByFieldName("key", imp.lang)
	if key == nil {
		return ""
	}
	return imp.extractStringValue(key)
}

// getPairValue returns the value node of an object pair.
func (imp *jsImporter) getPairValue(pair *gotreesitter.Node) *gotreesitter.Node {
	return pair.ChildByFieldName("value", imp.lang)
}

// extractStringValue extracts a string value from a string literal node,
// decoding JavaScript escapes.
func (imp *jsImporter) extractStringValue(n *gotreesitter.Node) string {
	text := imp.nodeText(n)
	if len(text) >= 2 {
		if (text[0] == '"' && text[len(text)-1] == '"') ||
			(text[0] == '\'' && text[len(text)-1] == '\'') {
			return decodeJSStringEscapes(text[1 : len(text)-1])
		}
	}
	return text
}

// stringLiteralValue decodes a string or plain template literal node.
func (imp *jsImporter) stringLiteralValue(n *gotreesitter.Node) (string, error) {
	if imp.nodeType(n) == "template_string" {
		for i := 0; i < int(n.NamedChildCount()); i++ {
			if imp.nodeType(n.NamedChild(i)) == "template_substitution" {
				return "", fmt.Errorf("template string with substitution is not supported: %s", truncate(imp.nodeText(n), 80))
			}
		}
		text := imp.nodeText(n)
		inner := text
		if len(inner) >= 2 {
			inner = inner[1 : len(inner)-1]
		}
		return decodeJSStringEscapes(inner), nil
	}
	return imp.extractStringValue(n), nil
}

// extractRules extracts the rules object: { rule_name: $ => rule_expr, ... }
func (imp *jsImporter) extractRules(rulesObj *gotreesitter.Node, g *Grammar) error {
	if imp.nodeType(rulesObj) != "object" {
		return fmt.Errorf("expected object for rules, got %s", imp.nodeType(rulesObj))
	}

	for _, child := range imp.namedChildrenWithoutComments(rulesObj) {
		if imp.nodeType(child) == "method_definition" {
			name := imp.getMethodName(child)
			body := imp.getMethodBody(child)
			if body == nil {
				// getMethodBody may have collected the skipped method's
				// local consts; they must not leak into later rules.
				imp.localConsts = nil
				continue
			}
			imp.expansionWork = 0 // per-rule visit budget
			rule, err := imp.convertRuleExpr(body)
			imp.localConsts = nil // clear per-rule local consts
			if err != nil {
				return fmt.Errorf("rule %q: %w", name, err)
			}
			g.Define(name, rule)
			continue
		}
		if imp.nodeType(child) != "pair" {
			continue
		}

		name := imp.getPairKey(child)
		value := imp.getPairValue(child)

		ruleExpr := imp.extractArrowBody(value)
		if ruleExpr == nil {
			ruleExpr = value
		}

		imp.expansionWork = 0 // per-rule visit budget
		rule, err := imp.convertRuleExpr(ruleExpr)
		imp.localConsts = nil // clear per-rule local consts
		if err != nil {
			return fmt.Errorf("rule %q: %w", name, err)
		}
		g.Define(name, rule)
	}

	return nil
}

// getMethodName extracts the name from a method definition.
func (imp *jsImporter) getMethodName(n *gotreesitter.Node) string {
	name := n.ChildByFieldName("name", imp.lang)
	if name == nil {
		return ""
	}
	return imp.nodeText(name)
}

// getMethodBody extracts the body expression from a method definition.
func (imp *jsImporter) getMethodBody(n *gotreesitter.Node) *gotreesitter.Node {
	body := n.ChildByFieldName("body", imp.lang)
	if body == nil {
		return nil
	}
	if imp.nodeType(body) == "statement_block" {
		imp.collectLocalConsts(body)
		for _, child := range imp.namedChildrenWithoutComments(body) {
			if imp.nodeType(child) == "return_statement" {
				return imp.firstNamedChildWithoutComments(child)
			}
		}
	}
	return body
}

// extractArrowBody extracts the body expression from an arrow function.
// For block bodies (e.g. _ => { const x = ...; return expr; }), it collects
// local const declarations and returns the return expression.
func (imp *jsImporter) extractArrowBody(n *gotreesitter.Node) *gotreesitter.Node {
	if n == nil {
		return nil
	}
	if imp.nodeType(n) == "arrow_function" {
		body := n.ChildByFieldName("body", imp.lang)
		if body != nil && imp.nodeType(body) == "statement_block" {
			imp.collectLocalConsts(body)
			ret := imp.findReturnExpr(body)
			if ret != nil {
				return ret
			}
		}
		return body
	}
	return n
}

// convertRuleExpr converts a JavaScript AST expression into a Grammar Rule.
func (imp *jsImporter) convertRuleExpr(n *gotreesitter.Node) (*Rule, error) {
	if n == nil {
		return nil, fmt.Errorf("nil node")
	}
	// Charge expression visits made while an expansion is active so
	// repeated substitution work (e.g. doubling local consts) is bounded,
	// not just recursion depth.
	if len(imp.expansionStack) > 0 {
		if err := imp.chargeExpansionWork("expression"); err != nil {
			return nil, err
		}
	}

	typ := imp.nodeType(n)
	text := imp.nodeText(n)

	switch typ {
	case "call_expression":
		return imp.convertCallExpr(n)

	case "string":
		return Str(imp.extractStringValue(n)), nil

	case "regex":
		pattern, flags, err := imp.extractRegexLiteral(n)
		if err != nil {
			return nil, err
		}
		return PatFlags(pattern, flags), nil

	case "member_expression":
		return imp.convertMemberExpr(n)

	case "identifier":
		if text == "blank" {
			return Blank(), nil
		}
		// Check parameter substitution (helper function inlining).
		if imp.paramSubst != nil {
			if r, ok := imp.paramSubst[text]; ok {
				return r, nil
			}
		}
		// Check local const declarations (block arrow bodies).
		if imp.localConsts != nil {
			if initNode, ok := imp.localConsts[text]; ok {
				exit, err := imp.enterExpansion("local const", text, initNode)
				if err != nil {
					return nil, err
				}
				defer exit()
				return imp.convertRuleExpr(initNode)
			}
		}
		return Sym(text), nil

	case "template_string":
		// Look for a substitution in the tree, not the text: `a\${x}` is a
		// literal "${x}", not a substitution.
		for i := 0; i < int(n.NamedChildCount()); i++ {
			if imp.nodeType(n.NamedChild(i)) == "template_substitution" {
				return nil, fmt.Errorf("template string with substitution is not supported: %s", truncate(text, 80))
			}
		}
		inner := text
		if len(inner) >= 2 {
			inner = inner[1 : len(inner)-1]
		}
		return Str(decodeJSStringEscapes(inner)), nil

	case "parenthesized_expression":
		if child := imp.firstNamedChildWithoutComments(n); child != nil {
			return imp.convertRuleExpr(child)
		}
		return nil, fmt.Errorf("empty parenthesized expression")

	default:
		return nil, fmt.Errorf("unsupported rule expression type %q: %s", typ, truncate(text, 80))
	}
}

// convertCallExpr converts a function call like seq(...), choice(...) etc.
func (imp *jsImporter) convertCallExpr(n *gotreesitter.Node) (*Rule, error) {
	fn := n.ChildByFieldName("function", imp.lang)
	args := n.ChildByFieldName("arguments", imp.lang)

	if fn == nil || args == nil {
		return nil, fmt.Errorf("malformed call expression")
	}

	fnText := imp.nodeText(fn)

	// Handle member calls like prec.left(...), token.immediate(...)
	if imp.nodeType(fn) == "member_expression" {
		obj := fn.ChildByFieldName("object", imp.lang)
		prop := fn.ChildByFieldName("property", imp.lang)
		if obj != nil && prop != nil {
			fnText = imp.nodeText(obj) + "." + imp.nodeText(prop)
		}
	}

	// Collect arguments, skipping comments.
	argNodes := imp.namedChildrenWithoutComments(args)

	switch fnText {
	case "seq":
		children, err := imp.convertRuleArgs(argNodes)
		if err != nil {
			return nil, fmt.Errorf("seq: %w", err)
		}
		return Seq(children...), nil

	case "choice":
		children, err := imp.convertRuleArgs(argNodes)
		if err != nil {
			return nil, fmt.Errorf("choice: %w", err)
		}
		return Choice(children...), nil

	case "repeat":
		if len(argNodes) != 1 {
			return nil, fmt.Errorf("repeat expects 1 arg, got %d", len(argNodes))
		}
		child, err := imp.convertRuleExpr(argNodes[0])
		if err != nil {
			return nil, err
		}
		return Repeat(child), nil

	case "repeat1":
		if len(argNodes) != 1 {
			return nil, fmt.Errorf("repeat1 expects 1 arg, got %d", len(argNodes))
		}
		child, err := imp.convertRuleExpr(argNodes[0])
		if err != nil {
			return nil, err
		}
		return Repeat1(child), nil

	case "optional":
		if len(argNodes) != 1 {
			return nil, fmt.Errorf("optional expects 1 arg, got %d", len(argNodes))
		}
		child, err := imp.convertRuleExpr(argNodes[0])
		if err != nil {
			return nil, err
		}
		return Optional(child), nil

	case "token":
		if len(argNodes) != 1 {
			return nil, fmt.Errorf("token expects 1 arg, got %d", len(argNodes))
		}
		child, err := imp.convertRuleExpr(argNodes[0])
		if err != nil {
			return nil, err
		}
		return Token(child), nil

	case "token.immediate":
		if len(argNodes) != 1 {
			return nil, fmt.Errorf("token.immediate expects 1 arg, got %d", len(argNodes))
		}
		child, err := imp.convertRuleExpr(argNodes[0])
		if err != nil {
			return nil, err
		}
		return ImmToken(child), nil

	case "field":
		if len(argNodes) != 2 {
			return nil, fmt.Errorf("field expects 2 args, got %d", len(argNodes))
		}
		name := imp.extractStringValue(argNodes[0])
		child, err := imp.convertRuleExpr(argNodes[1])
		if err != nil {
			return nil, err
		}
		return Field(name, child), nil

	case "prec":
		return imp.convertPrecCall(argNodes, func(n int, r *Rule) *Rule {
			return Prec(n, r)
		})

	case "prec.left":
		return imp.convertPrecCall(argNodes, func(n int, r *Rule) *Rule {
			return PrecLeft(n, r)
		})

	case "prec.right":
		return imp.convertPrecCall(argNodes, func(n int, r *Rule) *Rule {
			return PrecRight(n, r)
		})

	case "prec.dynamic":
		return imp.convertPrecCall(argNodes, func(n int, r *Rule) *Rule {
			return PrecDynamic(n, r)
		})

	case "reserved":
		if len(argNodes) != 2 {
			return nil, fmt.Errorf("reserved expects 2 args, got %d", len(argNodes))
		}
		name := imp.extractStringValue(argNodes[0])
		child, err := imp.convertRuleExpr(argNodes[1])
		if err != nil {
			return nil, err
		}
		return Reserved(name, child), nil

	case "alias":
		if len(argNodes) < 2 {
			return nil, fmt.Errorf("alias expects 2-3 args, got %d", len(argNodes))
		}
		child, err := imp.convertRuleExpr(argNodes[0])
		if err != nil {
			return nil, err
		}
		aliasTarget := argNodes[1]
		var aliasName string
		named := false
		if imp.nodeType(aliasTarget) == "string" {
			aliasName = imp.extractStringValue(aliasTarget)
		} else if imp.nodeType(aliasTarget) == "member_expression" {
			aliasName = imp.extractMemberProp(aliasTarget)
			named = true
		} else {
			aliasName = imp.nodeText(aliasTarget)
			named = true
		}
		return Alias(child, aliasName, named), nil

	default:
		// Try inlining a locally-defined helper function (either a
		// `function NAME(...) {...}` declaration or a top-level
		// `const NAME = (...) => EXPR` arrow-const).
		if _, ok := imp.helperFuncs[fnText]; ok {
			return imp.inlineHelperCall(fnText, argNodes)
		}
		if _, ok := imp.arrowConstHelpers[fnText]; ok {
			return imp.inlineHelperCall(fnText, argNodes)
		}
		if rule, ok, err := imp.convertBuiltinHelperCall(fnText, argNodes); ok {
			return rule, err
		}
		return nil, fmt.Errorf("unsupported function call %q", fnText)
	}
}

func (imp *jsImporter) convertBuiltinHelperCall(fnText string, argNodes []*gotreesitter.Node) (*Rule, bool, error) {
	switch fnText {
	case "sep1":
		sep, rule, err := imp.extractBuiltinSeparatorAndRule(argNodes)
		if err != nil {
			return nil, true, err
		}
		return Seq(rule, Repeat(Seq(sep, rule))), true, nil
	case "sep":
		sep, rule, err := imp.extractBuiltinSeparatorAndRule(argNodes)
		if err != nil {
			return nil, true, err
		}
		return Optional(Seq(rule, Repeat(Seq(sep, rule)))), true, nil
	case "commaSep1":
		rule, err := imp.convertBuiltinSingleRuleArg(fnText, argNodes)
		if err != nil {
			return nil, true, err
		}
		return Seq(rule, Repeat(Seq(Str(","), rule))), true, nil
	case "commaSep":
		rule, err := imp.convertBuiltinSingleRuleArg(fnText, argNodes)
		if err != nil {
			return nil, true, err
		}
		return Optional(Seq(rule, Repeat(Seq(Str(","), rule)))), true, nil
	case "trailingSep1":
		sep, rule, err := imp.extractBuiltinSeparatorAndRule(argNodes)
		if err != nil {
			return nil, true, err
		}
		return Seq(Seq(rule, Repeat(Seq(sep, rule))), Optional(sep)), true, nil
	case "trailingCommaSep1":
		rule, err := imp.convertBuiltinSingleRuleArg(fnText, argNodes)
		if err != nil {
			return nil, true, err
		}
		return Seq(Seq(rule, Repeat(Seq(Str(","), rule))), Optional(Str(","))), true, nil
	case "trailingCommaSep":
		rule, err := imp.convertBuiltinSingleRuleArg(fnText, argNodes)
		if err != nil {
			return nil, true, err
		}
		return Optional(Seq(Seq(rule, Repeat(Seq(Str(","), rule))), Optional(Str(",")))), true, nil
	default:
		return nil, false, nil
	}
}

func (imp *jsImporter) convertBuiltinSingleRuleArg(fnText string, argNodes []*gotreesitter.Node) (*Rule, error) {
	if len(argNodes) != 1 {
		return nil, fmt.Errorf("%s expects 1 arg, got %d", fnText, len(argNodes))
	}
	rule, err := imp.convertRuleExpr(argNodes[0])
	if err != nil {
		return nil, err
	}
	return rule, nil
}

func (imp *jsImporter) extractBuiltinSeparatorAndRule(argNodes []*gotreesitter.Node) (*Rule, *Rule, error) {
	if len(argNodes) != 2 {
		return nil, nil, fmt.Errorf("expected 2 args, got %d", len(argNodes))
	}
	first, err := imp.convertRuleExpr(argNodes[0])
	if err != nil {
		return nil, nil, err
	}
	second, err := imp.convertRuleExpr(argNodes[1])
	if err != nil {
		return nil, nil, err
	}
	if imp.helperArgLooksLikeSeparator(argNodes[0]) && !imp.helperArgLooksLikeSeparator(argNodes[1]) {
		return first, second, nil
	}
	if !imp.helperArgLooksLikeSeparator(argNodes[0]) && imp.helperArgLooksLikeSeparator(argNodes[1]) {
		return second, first, nil
	}
	// Default to the delimiter-first convention used by Scala and many
	// tree-sitter grammars when the argument shapes are ambiguous.
	return first, second, nil
}

func (imp *jsImporter) helperArgLooksLikeSeparator(n *gotreesitter.Node) bool {
	if n == nil {
		return false
	}
	switch imp.nodeType(n) {
	case "string", "regex":
		return true
	case "identifier":
		text := imp.nodeText(n)
		if text == strings.ToUpper(text) {
			return true
		}
		return false
	case "member_expression":
		prop := imp.extractMemberProp(n)
		switch {
		case prop == "":
			return false
		case prop == "_semicolon" || prop == "semicolon" || prop == "comma" || prop == "dot" || prop == "newline":
			return true
		case strings.HasSuffix(prop, "_separator") || strings.HasSuffix(prop, "_delimiter"):
			return true
		}
	}
	return false
}

// convertPrecCall converts prec/prec.left/prec.right/prec.dynamic calls.
func (imp *jsImporter) convertPrecCall(args []*gotreesitter.Node, make_ func(int, *Rule) *Rule) (*Rule, error) {
	switch len(args) {
	case 1:
		child, err := imp.convertRuleExpr(args[0])
		if err != nil {
			return nil, err
		}
		return make_(0, child), nil
	case 2:
		prec, err := imp.extractIntValue(args[0])
		if err != nil {
			return nil, fmt.Errorf("precedence: %w", err)
		}
		child, err := imp.convertRuleExpr(args[1])
		if err != nil {
			return nil, err
		}
		r := make_(prec, child)
		// Preserve the named precedence spelling (as the JSON importer does
		// in Rule.Value) so a subsequent export can reconstruct it.
		if imp.nodeType(args[0]) == "string" || imp.nodeType(args[0]) == "template_string" {
			name, err := imp.stringLiteralValue(args[0])
			if err != nil {
				return nil, err
			}
			if name == "" {
				return nil, fmt.Errorf("prec: empty precedence name is not supported by this importer")
			}
			r.Value = name
		}
		return r, nil
	default:
		return nil, fmt.Errorf("prec expects 1-2 args, got %d", len(args))
	}
}

// convertMemberExpr converts $.rule_name → Sym("rule_name").
func (imp *jsImporter) convertMemberExpr(n *gotreesitter.Node) (*Rule, error) {
	prop := imp.extractMemberProp(n)
	if prop == "" {
		return nil, fmt.Errorf("could not extract property from member expression: %s", imp.nodeText(n))
	}
	return Sym(prop), nil
}

// extractMemberProp extracts the property name from a member expression.
func (imp *jsImporter) extractMemberProp(n *gotreesitter.Node) string {
	prop := n.ChildByFieldName("property", imp.lang)
	if prop != nil {
		return imp.nodeText(prop)
	}
	return ""
}

// convertRuleArgs converts a slice of AST nodes to Rules.
func (imp *jsImporter) convertRuleArgs(nodes []*gotreesitter.Node) ([]*Rule, error) {
	var rules []*Rule
	for _, n := range nodes {
		r, err := imp.convertRuleExpr(n)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, nil
}

// extractRuleArray extracts an array of rule expressions (e.g. extras: $ => [...]).
func (imp *jsImporter) extractRuleArray(n *gotreesitter.Node) ([]*Rule, error) {
	// A block-bodied extras/externals arrow's locals must not leak into
	// later rules; restore the caller's frame when done.
	saved := imp.envFrame()
	defer imp.restoreEnvFrame(saved)

	body := imp.extractArrowBody(n)
	if body == nil {
		body = n
	}

	if imp.nodeType(body) != "array" {
		r, err := imp.convertRuleExpr(body)
		if err != nil {
			return nil, err
		}
		return []*Rule{r}, nil
	}

	var rules []*Rule
	for _, child := range imp.namedChildrenWithoutComments(body) {
		if imp.nodeType(child) == "spread_element" {
			spread, err := imp.resolveSpreadMapSymbols(child)
			if err != nil {
				return nil, err
			}
			rules = append(rules, spread...)
			continue
		}
		r, err := imp.convertRuleExpr(child)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, nil
}

// extractReservedWordSets extracts grammar-level reserved word sets from
// reserved: { global: $ => [...], ... } preserving source order.
func (imp *jsImporter) extractReservedWordSets(n *gotreesitter.Node) ([]ReservedWordSet, bool, error) {
	if n == nil || imp.nodeType(n) != "object" {
		return nil, false, nil
	}
	var sets []ReservedWordSet
	for _, child := range imp.namedChildrenWithoutComments(n) {
		if imp.nodeType(child) != "pair" {
			continue
		}
		name := imp.getPairKey(child)
		value := imp.getPairValue(child)
		rules, err := imp.extractRuleArray(value)
		if err != nil {
			return nil, false, fmt.Errorf("reserved %q: %w", name, err)
		}
		sets = append(sets, ReservedWordSet{Name: name, Rules: rules})
	}
	return sets, len(sets) == 0, nil
}

// extractConflicts extracts conflict declarations: $ => [[$.a, $.b], ...]
func (imp *jsImporter) extractConflicts(n *gotreesitter.Node) ([][]string, error) {
	// A block-bodied conflicts arrow's locals must not leak into later
	// rules; restore the caller's frame when done.
	saved := imp.envFrame()
	defer imp.restoreEnvFrame(saved)

	body := imp.extractArrowBody(n)
	if body == nil {
		body = n
	}

	if imp.nodeType(body) != "array" {
		return nil, nil
	}

	var conflicts [][]string
	for _, group := range imp.namedChildrenWithoutComments(body) {
		if imp.nodeType(group) != "array" {
			continue
		}
		var names []string
		for _, elem := range imp.namedChildrenWithoutComments(group) {
			if imp.nodeType(elem) == "member_expression" {
				names = append(names, imp.extractMemberProp(elem))
			}
		}
		if len(names) > 0 {
			conflicts = append(conflicts, names)
		}
	}
	return conflicts, nil
}

// extractExternals extracts external token declarations.
func (imp *jsImporter) extractExternals(n *gotreesitter.Node) ([]*Rule, error) {
	return imp.extractRuleArray(n)
}

// extractStringArray extracts an array of strings (for inline, supertypes).
func (imp *jsImporter) extractStringArray(n *gotreesitter.Node) []string {
	// A block-bodied arrow's locals must not leak into later rules;
	// restore the caller's frame when done.
	saved := imp.envFrame()
	defer imp.restoreEnvFrame(saved)

	body := imp.extractArrowBody(n)
	if body == nil {
		body = n
	}

	if imp.nodeType(body) != "array" {
		return nil
	}

	var result []string
	for _, child := range imp.namedChildrenWithoutComments(body) {
		if imp.nodeType(child) == "string" {
			result = append(result, imp.extractStringValue(child))
		} else if imp.nodeType(child) == "member_expression" {
			result = append(result, imp.extractMemberProp(child))
		}
	}
	return result
}

// extractWordRef extracts the word token reference: $ => $.identifier
func (imp *jsImporter) extractWordRef(n *gotreesitter.Node) string {
	// A block-bodied word arrow's locals must not leak into later rules;
	// restore the caller's frame when done.
	saved := imp.envFrame()
	defer imp.restoreEnvFrame(saved)

	body := imp.extractArrowBody(n)
	if body == nil {
		body = n
	}

	if imp.nodeType(body) == "member_expression" {
		return imp.extractMemberProp(body)
	}
	if imp.nodeType(body) == "string" {
		return imp.extractStringValue(body)
	}
	return imp.nodeText(body)
}

// extractIntValue extracts an integer from a number, unary expression, or
// member expression like PREC.control. String precedence values (used in some
// grammars like Scala) are treated as 0.
func (imp *jsImporter) extractIntValue(n *gotreesitter.Node) (int, error) {
	// Try direct integer parse first.
	text := imp.nodeText(n)
	if v, err := strconv.Atoi(text); err == nil {
		return v, nil
	}

	// Check for member expression: OBJ.KEY (e.g., PREC.control)
	if imp.nodeType(n) == "member_expression" {
		objNode := n.ChildByFieldName("object", imp.lang)
		propNode := n.ChildByFieldName("property", imp.lang)
		if objNode != nil && propNode != nil {
			objName := imp.nodeText(objNode)
			propName := imp.nodeText(propNode)
			if vals, ok := imp.topLevelConsts[objName]; ok {
				if v, ok := vals[propName]; ok {
					return v, nil
				}
				return 0, fmt.Errorf("const %s has no key %q", objName, propName)
			}
		}
	}

	// String precedence values (e.g., prec.left("end", ...)) — resolve via the
	// grammar's precedences array when available, otherwise treat as 0.
	if imp.nodeType(n) == "string" || imp.nodeType(n) == "template_string" {
		name, err := imp.stringLiteralValue(n)
		if err != nil {
			return 0, err
		}
		if name == "" {
			return 0, fmt.Errorf("empty precedence name is not supported by this importer")
		}
		if imp.namedPrecs != nil {
			if v, ok := imp.namedPrecs[name]; ok {
				return v, nil
			}
		}
		return 0, nil
	}

	return 0, fmt.Errorf("expected integer, got %q", text)
}

// extractRegexLiteral extracts the pattern and flags from a regex literal
// /pattern/flags. The closing delimiter is located with a scanner that is
// aware of escaping and character classes. Flags are passed through as
// written, matching the JSON importer (PatFlags(val, node.Flags) in
// import_grammarjson.go), so a grammar that imports from grammar.json does
// not fail from grammar.js. An i flag remains in the returned flags
// (it is not folded into the pattern here), exactly as before.
func (imp *jsImporter) extractRegexLiteral(n *gotreesitter.Node) (string, string, error) {
	text := imp.nodeText(n)
	if len(text) < 2 || text[0] != '/' {
		return "", "", fmt.Errorf("malformed regex literal %q", truncate(text, 80))
	}
	inClass := false
	escaped := false
	for i := 1; i < len(text); i++ {
		c := text[i]
		if escaped {
			escaped = false
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '/':
			if !inClass {
				return text[1:i], text[i+1:], nil
			}
		}
	}
	return "", "", fmt.Errorf("malformed regex literal %q", truncate(text, 80))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// collectTopLevelConsts scans the root for top-level const declarations
// that are objects mapping string keys to integers (like PREC = {control: 1, ...})
// or arrays of string literals (like OP_LEFT = ["or", "xor", ...]).
func (imp *jsImporter) collectTopLevelConsts(root *gotreesitter.Node) {
	imp.topLevelConsts = make(map[string]map[string]int)
	imp.topLevelStringArrays = make(map[string][]string)
	for _, child := range imp.namedChildrenWithoutComments(root) {
		if imp.nodeType(child) != "lexical_declaration" {
			continue
		}
		// Look for: const NAME = { key: val, ... } or const NAME = ["a", "b"]
		for _, decl := range imp.namedChildrenWithoutComments(child) {
			if imp.nodeType(decl) != "variable_declarator" {
				continue
			}
			declChildren := imp.namedChildrenWithoutComments(decl)
			if len(declChildren) < 2 {
				continue
			}
			nameNode := declChildren[0]
			valueNode := declChildren[len(declChildren)-1]
			if imp.nodeType(valueNode) == "array" {
				constName := imp.nodeText(nameNode)
				items := imp.namedChildrenWithoutComments(valueNode)
				strs := make([]string, 0, len(items))
				allStrings := len(items) > 0
				for _, item := range items {
					if imp.nodeType(item) != "string" {
						allStrings = false
						break
					}
					strs = append(strs, imp.extractStringValue(item))
				}
				if allStrings {
					imp.topLevelStringArrays[constName] = strs
				}
				continue
			}
			if imp.nodeType(valueNode) != "object" {
				continue
			}
			constName := imp.nodeText(nameNode)
			vals := make(map[string]int)
			for _, pair := range imp.namedChildrenWithoutComments(valueNode) {
				if imp.nodeType(pair) != "pair" {
					continue
				}
				key := imp.getPairKey(pair)
				val := imp.getPairValue(pair)
				if val != nil {
					text := imp.nodeText(val)
					// Handle negative numbers
					if imp.nodeType(val) == "unary_expression" {
						text = imp.nodeText(val)
					}
					if n, err := strconv.Atoi(text); err == nil {
						vals[key] = n
					}
				}
			}
			if len(vals) > 0 {
				imp.topLevelConsts[constName] = vals
			}
		}
	}
}

// collectArrowConstHelpers scans the root for top-level `const NAME = (...)
// => EXPR` declarations (like Scala's `const opLeft = ($, key) => ...`) and
// stores them for the narrow spread-map symbol resolution in
// resolveSpreadMapSymbols. Only expression-bodied arrows are collected;
// block-bodied arrow consts are out of scope for that resolver.
func (imp *jsImporter) collectArrowConstHelpers(root *gotreesitter.Node) {
	imp.arrowConstHelpers = make(map[string]*gotreesitter.Node)
	for _, child := range imp.namedChildrenWithoutComments(root) {
		if imp.nodeType(child) != "lexical_declaration" {
			continue
		}
		for _, decl := range imp.namedChildrenWithoutComments(child) {
			if imp.nodeType(decl) != "variable_declarator" {
				continue
			}
			declChildren := imp.namedChildrenWithoutComments(decl)
			if len(declChildren) < 2 {
				continue
			}
			nameNode := declChildren[0]
			valueNode := declChildren[len(declChildren)-1]
			if imp.nodeType(valueNode) != "arrow_function" {
				continue
			}
			imp.arrowConstHelpers[imp.nodeText(nameNode)] = valueNode
		}
	}
}

// arrowFunctionParams extracts parameter names from an arrow_function node.
// A single unparenthesized parameter appears as a direct identifier child
// (key => ...); multiple or parenthesized parameters appear inside a
// formal_parameters child (($, key) => ...).
func (imp *jsImporter) arrowFunctionParams(fn *gotreesitter.Node) []string {
	params := fn.ChildByFieldName("parameters", imp.lang)
	if params != nil {
		var names []string
		for _, p := range imp.namedChildrenWithoutComments(params) {
			if imp.nodeType(p) == "identifier" {
				names = append(names, imp.nodeText(p))
			}
		}
		return names
	}
	other := fn.ChildByFieldName("parameter", imp.lang)
	if other != nil && imp.nodeType(other) == "identifier" {
		return []string{imp.nodeText(other)}
	}
	return nil
}

// resolveTemplateString evaluates a narrow subset of JS expressions —
// identifiers bound in subst, string literals, and template strings with
// ${identifier} substitutions — down to a concrete string. It reports
// ok=false for anything it cannot resolve (e.g. a bare `$` reference or a
// substitution naming an unbound identifier), which callers treat as "this
// expression is not a symbol-name template".
func (imp *jsImporter) resolveTemplateString(n *gotreesitter.Node, subst map[string]string) (string, bool) {
	if n == nil {
		return "", false
	}
	switch imp.nodeType(n) {
	case "identifier":
		v, ok := subst[imp.nodeText(n)]
		return v, ok
	case "string":
		return imp.extractStringValue(n), true
	case "template_string":
		var b strings.Builder
		for i := 0; i < int(n.NamedChildCount()); i++ {
			child := n.NamedChild(i)
			switch imp.nodeType(child) {
			case "string_fragment":
				b.WriteString(imp.nodeText(child))
			case "template_substitution":
				inner := imp.firstNamedChildWithoutComments(child)
				v, ok := imp.resolveTemplateString(inner, subst)
				if !ok {
					return "", false
				}
				b.WriteString(v)
			default:
				return "", false
			}
		}
		return b.String(), true
	default:
		return "", false
	}
}

// resolveMapSymbol evaluates the body of a `.map(param => body)` callback to
// a single Rule, given the current param substitution. It supports exactly
// the two shapes tree-sitter-scala's grammar.js needs: a subscript
// expression on `$` with a template-string index (`$[`_op_left_${key}`]`),
// and a call to a registered arrow-const helper whose own body is such a
// subscript expression (`opLeft($, key)` where
// `opLeft = ($, key) => $[`_op_left_${key}`]`). Anything else is an error,
// so an unrecognized shape fails loudly rather than silently misresolving.
func (imp *jsImporter) resolveMapSymbol(n *gotreesitter.Node, subst map[string]string) (*Rule, error) {
	if err := imp.chargeExpansionWork("map symbol"); err != nil {
		return nil, err
	}
	switch imp.nodeType(n) {
	case "subscript_expression":
		obj := n.ChildByFieldName("object", imp.lang)
		index := n.ChildByFieldName("index", imp.lang)
		if obj == nil || imp.nodeText(obj) != "$" || index == nil {
			return nil, fmt.Errorf("unsupported subscript expression: %s", truncate(imp.nodeText(n), 80))
		}
		name, ok := imp.resolveTemplateString(index, subst)
		if !ok {
			return nil, fmt.Errorf("could not resolve subscript index: %s", truncate(imp.nodeText(index), 80))
		}
		return Sym(name), nil

	case "call_expression":
		fn := n.ChildByFieldName("function", imp.lang)
		args := n.ChildByFieldName("arguments", imp.lang)
		if fn == nil || imp.nodeType(fn) != "identifier" || args == nil {
			return nil, fmt.Errorf("unsupported call in map callback: %s", truncate(imp.nodeText(n), 80))
		}
		helper, ok := imp.arrowConstHelpers[imp.nodeText(fn)]
		if !ok {
			return nil, fmt.Errorf("unknown helper %q in map callback", imp.nodeText(fn))
		}
		params := imp.arrowFunctionParams(helper)
		actualArgs := imp.namedChildrenWithoutComments(args)
		newSubst := make(map[string]string, len(params))
		for i, p := range params {
			if i >= len(actualArgs) {
				break
			}
			if v, ok := imp.resolveTemplateString(actualArgs[i], subst); ok {
				newSubst[p] = v
			}
		}
		// Arguments were resolved in the caller's subst above; enter the
		// mapped helper in its own environment frame before
		// extracting its body, which may collect local consts.
		exit, err := imp.enterExpansion("mapped helper", imp.nodeText(fn), helper)
		if err != nil {
			return nil, err
		}
		defer exit()
		saved := imp.envFrame()
		defer imp.restoreEnvFrame(saved)
		imp.localConsts = nil
		body := imp.extractArrowBody(helper)
		if body == nil {
			return nil, fmt.Errorf("helper %q has no expression body", imp.nodeText(fn))
		}
		return imp.resolveMapSymbol(body, newSubst)

	default:
		return nil, fmt.Errorf("unsupported map callback body type %q: %s", imp.nodeType(n), truncate(imp.nodeText(n), 80))
	}
}

// resolveSpreadMapSymbols evaluates a `...ARRAY.map(param => body)` spread
// element (the only spread shape supported inside externals/extras arrays)
// into the list of Rules its map produces, one per ARRAY element.
func (imp *jsImporter) resolveSpreadMapSymbols(spread *gotreesitter.Node) ([]*Rule, error) {
	// Extracting the callback body may collect local consts; restore the
	// caller's environment when the spread is done.
	saved := imp.envFrame()
	defer imp.restoreEnvFrame(saved)
	call := imp.firstNamedChildWithoutComments(spread)
	if call == nil || imp.nodeType(call) != "call_expression" {
		return nil, fmt.Errorf("unsupported spread element: %s", truncate(imp.nodeText(spread), 80))
	}
	fn := call.ChildByFieldName("function", imp.lang)
	args := call.ChildByFieldName("arguments", imp.lang)
	if fn == nil || imp.nodeType(fn) != "member_expression" || args == nil {
		return nil, fmt.Errorf("unsupported spread call: %s", truncate(imp.nodeText(call), 80))
	}
	obj := fn.ChildByFieldName("object", imp.lang)
	prop := imp.extractMemberProp(fn)
	if obj == nil || prop != "map" {
		return nil, fmt.Errorf("unsupported spread call %q, want ARRAY.map(...)", imp.nodeText(fn))
	}
	items, ok := imp.topLevelStringArrays[imp.nodeText(obj)]
	if !ok {
		return nil, fmt.Errorf("%q is not a known top-level string array", imp.nodeText(obj))
	}
	argNodes := imp.namedChildrenWithoutComments(args)
	if len(argNodes) != 1 || imp.nodeType(argNodes[0]) != "arrow_function" {
		return nil, fmt.Errorf("expected a single arrow-function argument to .map(), got: %s", truncate(imp.nodeText(args), 80))
	}
	callback := argNodes[0]
	params := imp.arrowFunctionParams(callback)
	if len(params) != 1 {
		return nil, fmt.Errorf("expected .map() callback with exactly one parameter, got %d", len(params))
	}
	body := imp.extractArrowBody(callback)
	if body == nil {
		return nil, fmt.Errorf("map callback has no expression body")
	}

	rules := make([]*Rule, 0, len(items))
	for _, item := range items {
		rule, err := imp.resolveMapSymbol(body, map[string]string{params[0]: item})
		if err != nil {
			return nil, fmt.Errorf("map(%q): %w", item, err)
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// collectHelperFunctions scans the root for top-level function declarations
// (like commaSep, commaSep1, sep, sep1) and stores them for inlining.
func (imp *jsImporter) collectHelperFunctions(root *gotreesitter.Node) {
	imp.helperFuncs = make(map[string]*gotreesitter.Node)
	for _, child := range imp.namedChildrenWithoutComments(root) {
		if imp.nodeType(child) == "function_declaration" {
			name := child.ChildByFieldName("name", imp.lang)
			if name != nil {
				imp.helperFuncs[imp.nodeText(name)] = child
			}
		}
	}
}

// inlineHelperCall inlines a helper function call by substituting parameters.
// funcName may name either a `function NAME(...) {...}` declaration or a
// top-level `const NAME = (...) => EXPR` arrow-const.
func (imp *jsImporter) inlineHelperCall(funcName string, argNodes []*gotreesitter.Node) (*Rule, error) {
	funcNode, ok := imp.helperFuncs[funcName]
	if !ok {
		funcNode = imp.arrowConstHelpers[funcName]
	}
	if funcNode == nil {
		return nil, fmt.Errorf("helper %s: not found", funcName)
	}

	// Get parameter names.
	params := imp.getHelperParams(funcNode)

	// Convert arguments in the caller's environment, before the callee is
	// marked active, so finite nested calls such as id(id('x')) expand.
	args, err := imp.convertRuleArgs(argNodes)
	if err != nil {
		return nil, fmt.Errorf("helper %s args: %w", funcName, err)
	}

	exit, err := imp.enterExpansion("helper", funcName, funcNode)
	if err != nil {
		return nil, err
	}
	defer exit()

	// Install the callee frame (parameters plus its own locals) and restore
	// the caller's frame on every return path. The frame is installed
	// before getHelperBody because extracting a block body collects the
	// helper's local consts. A top-level helper does not capture the
	// caller's locals or parameter substitutions.
	saved := imp.envFrame()
	defer imp.restoreEnvFrame(saved)
	imp.paramSubst = make(map[string]*Rule, len(params))
	for i, p := range params {
		if i < len(args) {
			imp.paramSubst[p] = args[i]
		}
	}
	imp.localConsts = nil

	// Get the function body's return expression.
	body := imp.getHelperBody(funcNode)
	if body == nil {
		return nil, fmt.Errorf("helper %s: could not find return expression", funcName)
	}

	result, err := imp.convertRuleExpr(body)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// getHelperParams extracts parameter names from a function_declaration or an
// arrow_function (either `(a, b) => ...` or the unparenthesized `a => ...`).
func (imp *jsImporter) getHelperParams(funcNode *gotreesitter.Node) []string {
	if imp.nodeType(funcNode) == "arrow_function" {
		return imp.arrowFunctionParams(funcNode)
	}
	params := funcNode.ChildByFieldName("parameters", imp.lang)
	if params == nil {
		return nil
	}
	var names []string
	for _, child := range imp.namedChildrenWithoutComments(params) {
		names = append(names, imp.nodeText(child))
	}
	return names
}

// getHelperBody extracts the return expression from a function_declaration's
// body, or the expression body of an arrow-const helper.
func (imp *jsImporter) getHelperBody(funcNode *gotreesitter.Node) *gotreesitter.Node {
	if imp.nodeType(funcNode) == "arrow_function" {
		return imp.extractArrowBody(funcNode)
	}
	body := funcNode.ChildByFieldName("body", imp.lang)
	if body == nil {
		return nil
	}
	if imp.nodeType(body) == "statement_block" {
		imp.collectLocalConsts(body)
	}
	return imp.findReturnExpr(body)
}

// findReturnExpr searches a statement_block for a return statement and returns
// the returned expression node.
func (imp *jsImporter) findReturnExpr(block *gotreesitter.Node) *gotreesitter.Node {
	for _, child := range imp.namedChildrenWithoutComments(block) {
		if imp.nodeType(child) == "return_statement" {
			return imp.firstNamedChildWithoutComments(child)
		}
	}
	return nil
}

// collectLocalConsts scans a statement_block for const/let/var declarations
// and stores them in imp.localConsts for variable resolution during conversion.
func (imp *jsImporter) collectLocalConsts(block *gotreesitter.Node) {
	imp.localConsts = make(map[string]*gotreesitter.Node)
	for _, child := range imp.namedChildrenWithoutComments(block) {
		typ := imp.nodeType(child)
		if typ == "lexical_declaration" || typ == "variable_declaration" {
			for _, decl := range imp.namedChildrenWithoutComments(child) {
				if imp.nodeType(decl) == "variable_declarator" {
					// Use positional access: first named child is the name,
					// second named child is the init value.
					// (ChildByFieldName doesn't work for all grammar blobs.)
					declChildren := imp.namedChildrenWithoutComments(decl)
					if len(declChildren) >= 2 {
						name := declChildren[0]
						value := declChildren[len(declChildren)-1]
						imp.localConsts[imp.nodeText(name)] = value
					}
				}
			}
		}
	}
}

// jsSkipLineContinuationsAt returns the first index at or after pos
// that does not start a line continuation, skipping any number of them.
// A line continuation is a backslash followed by LF, CR, CRLF, U+2028
// or U+2029; it produces nothing.
func jsSkipLineContinuationsAt(s string, pos int) int {
	for pos+1 < len(s) && s[pos] == '\\' {
		switch s[pos+1] {
		case '\n':
			pos += 2
		case '\r':
			pos += 2
			if pos < len(s) && s[pos] == '\n' {
				pos++
			}
		default:
			if strings.HasPrefix(s[pos+1:], "\u2028") || strings.HasPrefix(s[pos+1:], "\u2029") {
				pos += 4
			} else {
				return pos
			}
		}
	}
	return pos
}

// jsLowSurrogateEscapeAt reports whether s[pos:] begins with a
// low-surrogate escape (after skipping any line continuations), either
// \uDC00-\uDFFF or the braced form
// \u{DC00}... (any number of hex digits, leading zeros allowed). It
// returns the surrogate value and the length in bytes from pos to the
// end of the escape, including any skipped line continuations (they
// produce nothing, so the code units end up adjacent, as in Node).
func jsLowSurrogateEscapeAt(s string, pos int) (uint64, int, bool) {
	start := pos
	pos = jsSkipLineContinuationsAt(s, pos)
	if pos+1 >= len(s) || s[pos] != '\\' || s[pos+1] != 'u' {
		return 0, 0, false
	}
	if pos+2 < len(s) && s[pos+2] == '{' {
		end := strings.IndexByte(s[pos+3:], '}')
		if end < 1 {
			return 0, 0, false
		}
		v, err := strconv.ParseUint(s[pos+3:pos+3+end], 16, 32)
		if err != nil || v < 0xDC00 || v > 0xDFFF {
			return 0, 0, false
		}
		return v, pos - start + end + 4, true
	}
	if pos+5 >= len(s) {
		return 0, 0, false
	}
	v, err := strconv.ParseUint(s[pos+2:pos+6], 16, 16)
	if err != nil || v < 0xDC00 || v > 0xDFFF {
		return 0, 0, false
	}
	return v, pos - start + 6, true
}

// decodeJSStringEscapes decodes the JavaScript escape sequences in the body
// of a string or template literal, following the ECMAScript "String
// Literals" rules: the single-character escapes \b, \t, \n, \v, \f, \r,
// \", \', \\ (and \`, \$ in template literals), \0 when not followed by a
// decimal digit, \xHH, \uHHHH and \u{H...} (any number of hex digits, value at
// most U+10FFFF; leading zeros are allowed); a high surrogate \uD800-\uDBFF
// directly followed (after any line continuations, which produce
// nothing) by a low surrogate escape in either form combines
// into one code point, and a lone surrogate becomes U+FFFD; a backslash
// before LF, CR, CRLF, U+2028 or
// U+2029 is a line continuation and produces nothing. Any other escaped
// character stands for itself (NonEscapeCharacter). This function cannot
// tell a quoted string from a template literal, so legacy octal escapes
// (\1-\7, \0 followed by a digit; errors in strict mode and in template
// literals) are decoded to their values here too, as they are valid in the
// sloppy-mode quoted strings of a grammar.js run by Node. The function
// returns only a string and cannot report an error, so a malformed \x or
// \u escape keeps the previous behaviour: the 'x'/'u' itself is written
// and the following characters are then processed literally.
func decodeJSStringEscapes(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		// Line continuation: a backslash followed by a line terminator
		// (LF, CR, CRLF, U+2028 or U+2029) produces nothing.
		switch s[i+1] {
		case '\n':
			i++
			continue
		case '\r':
			i++
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			continue
		}
		if strings.HasPrefix(s[i+1:], "\u2028") || strings.HasPrefix(s[i+1:], "\u2029") {
			i += 3
			continue
		}
		i++
		switch c := s[i]; c {
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte('\v')
		case '0', '1', '2', '3', '4', '5', '6', '7':
			// Legacy octal escape, valid in sloppy-mode quoted strings
			// (grammar.js runs as a sloppy script). This function cannot
			// tell a quoted string from a template literal, so it decodes
			// it there too, where ECMAScript would reject it. Up to three
			// octal digits are consumed when the first digit is at most
			// '3', otherwise up to two; a '0' not followed by an octal
			// digit (including before '8'/'9') is NUL.
			maxDigits := 2
			if c <= '3' {
				maxDigits = 3
			}
			value := int(c - '0')
			for digits := 1; digits < maxDigits && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '7'; digits++ {
				i++
				value = value*8 + int(s[i]-'0')
			}
			b.WriteRune(rune(value))
		case '8', '9':
			b.WriteByte(c)
		case 'x':
			if i+2 < len(s) {
				if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
					b.WriteRune(rune(v))
					i += 2
					continue
				}
			}
			b.WriteByte(c)
		case 'u':
			if i+1 < len(s) && s[i+1] == '{' {
				// Any number of hex digits is allowed, leading
				// zeros included (\u{0000041} is "A"); only the
				// value is bounded.
				if end := strings.IndexByte(s[i+2:], '}'); end >= 1 {
					if v, err := strconv.ParseUint(s[i+2:i+2+end], 16, 32); err == nil && v <= 0x10FFFF {
						switch {
						case v >= 0xD800 && v <= 0xDBFF:
							// High surrogate written with braces:
							// pair with a following low-surrogate
							// escape in either form.
							if lo, adv, ok := jsLowSurrogateEscapeAt(s, i+3+end); ok {
								b.WriteRune(rune(0x10000 + ((v - 0xD800) << 10) + (lo - 0xDC00)))
								i += 2 + end + adv
								continue
							}
							b.WriteRune('\uFFFD')
						case v >= 0xDC00 && v <= 0xDFFF:
							b.WriteRune('\uFFFD')
						default:
							b.WriteRune(rune(v))
						}
						i += 2 + end
						continue
					}
				}
			} else if i+4 < len(s) {
				if v, err := strconv.ParseUint(s[i+1:i+5], 16, 16); err == nil {
					switch {
					case v >= 0xD800 && v <= 0xDBFF:
						// High surrogate: combine with a directly
						// following low-surrogate \u escape in
						// either form, if any; otherwise it is
						// lone and becomes U+FFFD.
						if lo, adv, ok := jsLowSurrogateEscapeAt(s, i+5); ok {
							b.WriteRune(rune(0x10000 + ((v - 0xD800) << 10) + (lo - 0xDC00)))
							i += 4 + adv
							continue
						}
						b.WriteRune('\uFFFD')
					case v >= 0xDC00 && v <= 0xDFFF:
						b.WriteRune('\uFFFD')
					default:
						b.WriteRune(rune(v))
					}
					i += 4
					continue
				}
			}
			b.WriteByte(c)
		case '"', '\'', '\\', '`', '$':
			// \", \', \\ and, in template literals, \` and \$ stand for
			// the character itself.
			b.WriteByte(c)
		default:
			// NonEscapeCharacter: any other escaped character is that
			// character itself. A multi-byte character keeps its
			// remaining bytes on the following iterations.
			b.WriteByte(c)
		}
	}
	return b.String()
}
