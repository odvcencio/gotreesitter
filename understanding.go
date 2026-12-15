package gotreesitter

import (
	"strings"
	"unicode"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/declarationfacts"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/syntaxfacts"
)

func init() {
	engine.RegisterHighlightFragmentWrapper("go", "package main\nfunc __gts_markdown_fence__() {\n", "\n}\n")
}

func directCoreTreeRoot(tree *Tree) (ccore.NodeReader, *Node, ccore.Node, bool) {
	rd, root, start, ok := engine.DirectTreeRoot((*engine.Tree)(unsafe.Pointer(tree)))
	return rd, (*Node)(unsafe.Pointer(root)), start, ok
}

func coreNodeText(rd ccore.NodeReader, n ccore.Node, source []byte) string {
	return engine.CoreNodeText(rd, n, source)
}

func coreNodeType(rd ccore.NodeReader, n ccore.Node, lang *Language) string {
	return engine.CoreNodeType(rd, n, lang.engine())
}

func coreChildByFieldName(rd ccore.NodeReader, n ccore.Node, name string, lang *Language) (ccore.Node, bool) {
	return engine.CoreChildByFieldName(rd, n, name, lang.engine())
}

func coreChildByFieldID(rd ccore.NodeReader, n ccore.Node, fid FieldID) (ccore.Node, bool) {
	return engine.CoreChildByFieldID(rd, n, engine.FieldID(fid))
}

func walkCoreTree(rd ccore.NodeReader, root ccore.Node, fn func(ccore.Node) bool) {
	engine.WalkCoreTree(rd, root, fn)
}

func firstDescendantByTypeCore(rd ccore.NodeReader, n ccore.Node, lang *Language, types ...string) (ccore.Node, bool) {
	return engine.FirstDescendantByTypeCore(rd, n, lang.engine(), types...)
}

func firstDescendantTextCore(rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte, types ...string) string {
	return engine.FirstDescendantTextCore(rd, n, lang.engine(), source, types...)
}

func lastDescendantByTypeCore(rd ccore.NodeReader, n ccore.Node, lang *Language, types ...string) (ccore.Node, bool) {
	return engine.LastDescendantByTypeCore(rd, n, lang.engine(), types...)
}

func collectDescendantsByTypeCore(rd ccore.NodeReader, n ccore.Node, lang *Language, typ string) []ccore.Node {
	return engine.CollectDescendantsByTypeCore(rd, n, lang.engine(), typ)
}

func unescapePunctuationSymbolName(name string) string {
	return engine.UnescapePunctuationSymbolName(name)
}

func nodeChildCountNoMaterialize(n *Node) int {
	return engine.NodeChildCountNoMaterialize((*engine.Node)(unsafe.Pointer(n)))
}

func nodeChildAtForParentAPI(n *Node, i int) *Node {
	return (*Node)(unsafe.Pointer(engine.NodeChildAtForParentAPI((*engine.Node)(unsafe.Pointer(n)), i)))
}

func nodeFieldIDAt(n *Node, i int) FieldID {
	return FieldID(engine.NodeFieldIDAt((*engine.Node)(unsafe.Pointer(n)), i))
}

func boundTreeInner(bt *BoundTree) *Tree {
	return (*Tree)(unsafe.Pointer(engine.BoundTreeInner((*engine.BoundTree)(unsafe.Pointer(bt)))))
}

func nodeCoreChain(n *Node, buf []ccore.Node) ([]ccore.Node, bool) {
	return engine.NodeCoreChain((*engine.Node)(unsafe.Pointer(n)), buf)
}

// DefinitionSpan is a compact language-neutral declaration span extracted from
// a syntax tree. Each declared name has its own NameStartByte/NameEndByte.
// Names from one construct can share StartByte/EndByte: those equal ranges
// mean siblings, not a conflict or a parent/child relationship.
type DefinitionSpan struct {
	Lang          string
	Kind          string
	Name          string
	NodeType      string
	StartByte     uint32
	EndByte       uint32
	NameStartByte uint32
	NameEndByte   uint32
}

// DeclarationFact is an opt-in grammar-owned declaration, emitted only into
// FactSet.Declarations. It includes the definition/name byte ranges plus Shape
// ("struct", "interface", "alias", or empty for other defined types) and Container,
// ContainerStartByte, and ContainerEndByte for named members. Kind remains "type"
// on type facts. Embedded marks struct embeddings; their name is the base type
// identifier. Interface embeddings use Kind "embed"; type-set unions,
// approximations and predeclared constraint terms are omitted.
//
// Container is a dotted syntax-owner path for anonymous nested members. Its
// range covers the direct owning type_spec, type_alias, field_declaration or
// package-level var_spec, rather than an ancestor's larger range.
//
// Type is the explicit source type selected by the declaration rule. Its
// half-open byte range excludes the annotation wrapper. An absent annotation
// leaves Type empty and TypeStartByte and TypeEndByte zero.
//
// Equal StartByte/EndByte ranges from one construct mean sibling declarations,
// not conflicts or a parent/child relationship. Each name keeps its own range.
// Zero metadata means not applicable and is omitted from JSON.
type DeclarationFact = declarationfacts.Fact

// ModifierFact holds the source text and byte range of one explicit modifier.
type ModifierFact = syntaxfacts.ModifierFact

// SignatureFact is an opt-in declared function or method signature. It excludes
// unbound function literals and function types. Named function values can have
// grammar-owned binding rows. Container names a method's receiver base
// type (without pointer or type arguments), or an interface's syntax owner.
// Modifiers lists the modifiers selected by the grammar in source order.
type SignatureFact = syntaxfacts.SignatureFact

// ParameterFact holds one name (empty when unnamed), its exact source type and
// the declaration, name and type ranges. Grouped names share type/declaration
// ranges. Type excludes a variadic ellipsis; Variadic records it. Pointer applies
// only to receivers. An unnamed entry's name range is zero. A parameter with
// no written type has empty Type and zero type ranges. Optional is set for a
// parameter the source marks optional with "?" (TypeScript), never for defaults.
type ParameterFact = syntaxfacts.ParameterFact

// CallArgumentFact holds an argument in source order. CallStartByte/CallEndByte
// join CallRef's range for ordinary calls, independently of FactCalls. JavaScript,
// TypeScript and TSX constructor arguments instead use the new_expression range
// and join a CallRef when FactConstructorCalls is selected. Spread includes the ellipsis
// in its range and retains the wrapper NodeType while Kind describes its operand.
// Calls with no arguments produce no entries.
type CallArgumentFact = syntaxfacts.CallArgumentFact

// CallRef is a compact language-neutral call-site reference extracted from a
// syntax tree. Kind "constructor" denotes an ECMAScript new expression. Dynamic
// constructors retain the site range with an empty name, receiver and name range.
type CallRef struct {
	Lang          string
	Kind          string
	Name          string
	Receiver      string
	NodeType      string
	StartByte     uint32
	EndByte       uint32
	NameStartByte uint32
	NameEndByte   uint32
}

// HeritageRef is a language-neutral inheritance/base-class reference.
// In Python and ECMAScript, Parent is the written expression, including any
// type arguments. ParentNodeType identifies its syntax (e.g. a call); it
// does not identify a resolved symbol. Java leaves ParentNodeType empty.
type HeritageRef struct {
	Lang            string
	Kind            string
	Name            string
	Parent          string
	NodeType        string
	StartByte       uint32
	EndByte         uint32
	ParentStartByte uint32
	ParentEndByte   uint32
	ParentNodeType  string `json:",omitempty"`
}

// ExtractDefinitionSpans returns language-neutral declaration spans for common
// code-understanding workflows. The extractor is intentionally conservative:
// unsupported languages or declaration shapes are skipped rather than guessed.
func ExtractDefinitionSpans(tree *Tree) []DefinitionSpan {
	if tree == nil || tree.RootNode() == nil || tree.Language() == nil {
		return nil
	}
	lang := tree.Language()
	source := tree.Source()
	if rd, _, start, ok := directCoreTreeRoot(tree); ok {
		var spans []DefinitionSpan
		rd.WalkVisible(start, func(n ccore.Node, _ int) bool {
			if span, ok := definitionSpanForCoreNode(rd, n, lang, source); ok {
				spans = append(spans, span)
			}
			return true
		})
		return spans
	}
	var spans []DefinitionSpan
	walkTree(tree.RootNode(), lang, func(n *Node) bool {
		if span, ok := definitionSpanForNode(n, lang, source); ok {
			spans = append(spans, span)
		}
		return true
	})
	return spans
}

// ExtractCalls returns language-neutral call-site references for common
// code-understanding workflows.
func ExtractCalls(tree *Tree) []CallRef {
	if tree == nil || tree.RootNode() == nil || tree.Language() == nil {
		return nil
	}
	lang := tree.Language()
	source := tree.Source()
	if rd, _, start, ok := directCoreTreeRoot(tree); ok {
		var refs []CallRef
		rd.WalkVisible(start, func(n ccore.Node, _ int) bool {
			if ref, ok := callRefForCoreNode(rd, n, lang, source); ok {
				refs = append(refs, ref)
			}
			return true
		})
		return refs
	}
	var refs []CallRef
	walkTree(tree.RootNode(), lang, func(n *Node) bool {
		if ref, ok := callRefForNode(n, lang, source); ok {
			refs = append(refs, ref)
		}
		return true
	})
	return refs
}

// ExtractHeritage returns language-neutral inheritance/base-class references
// for common code-understanding workflows.
func ExtractHeritage(tree *Tree) []HeritageRef {
	if tree == nil || tree.RootNode() == nil || tree.Language() == nil {
		return nil
	}
	lang := tree.Language()
	source := tree.Source()
	if rd, _, start, ok := directCoreTreeRoot(tree); ok {
		var refs []HeritageRef
		rd.WalkVisible(start, func(n ccore.Node, _ int) bool {
			appendHeritageForCoreNode(rd, n, lang, source, &refs)
			return true
		})
		return refs
	}
	var refs []HeritageRef
	walkTree(tree.RootNode(), lang, func(n *Node) bool {
		appendHeritageForNode(n, lang, source, &refs)
		return true
	})
	return refs
}

// EnclosingDefinition returns the nearest definition node that contains
// byteOffset. It uses NodeAtByte and parent links instead of scanning every
// definition span.
func EnclosingDefinition(tree *Tree, byteOffset uint32) (DefinitionSpan, bool) {
	if tree == nil || tree.Language() == nil {
		return DefinitionSpan{}, false
	}
	lang := tree.Language()
	source := tree.Source()
	if rd, root, start, ok := directCoreTreeRoot(tree); ok {
		return enclosingDefinitionCore(rd, root, start, byteOffset, lang, source)
	}
	for n := tree.NamedNodeAtByte(byteOffset); n != nil; n = n.Parent() {
		if span, ok := definitionSpanForNode(n, lang, source); ok {
			return span, true
		}
	}
	return DefinitionSpan{}, false
}

// EnclosingDefinition returns the nearest definition node that contains
// byteOffset.
func (t *Tree) EnclosingDefinition(byteOffset uint32) (DefinitionSpan, bool) {
	return EnclosingDefinition(t, byteOffset)
}

func definitionSpanForNode(n *Node, lang *Language, source []byte) (DefinitionSpan, bool) {
	if n == nil || lang == nil {
		return DefinitionSpan{}, false
	}
	nodeType := n.Type(lang)
	kind := definitionKind(lang.Name, nodeType)
	if kind == "" {
		return DefinitionSpan{}, false
	}
	nameNode := definitionNameNode(n, lang)
	if nameNode == nil {
		return DefinitionSpan{}, false
	}
	name := strings.TrimSpace(nameNode.Text(source))
	if name == "" {
		return DefinitionSpan{}, false
	}
	return DefinitionSpan{
		Lang:          lang.Name,
		Kind:          kind,
		Name:          name,
		NodeType:      nodeType,
		StartByte:     n.StartByte(),
		EndByte:       n.EndByte(),
		NameStartByte: nameNode.StartByte(),
		NameEndByte:   nameNode.EndByte(),
	}, true
}

func definitionKind(langName, nodeType string) string {
	switch langName {
	case "go":
		switch nodeType {
		case "function_declaration":
			return "function"
		case "method_declaration":
			return "method"
		case "type_spec":
			return "type"
		}
	case "java":
		switch nodeType {
		case "class_declaration":
			return "class"
		case "interface_declaration":
			return "interface"
		case "enum_declaration":
			return "enum"
		case "record_declaration":
			return "record"
		case "method_declaration":
			return "method"
		case "constructor_declaration":
			return "constructor"
		}
	case "python", "starlark":
		switch nodeType {
		case "function_definition":
			return "function"
		case "class_definition":
			return "class"
		}
	case "javascript", "typescript", "tsx":
		switch nodeType {
		case "function_declaration":
			return "function"
		case "method_definition":
			return "method"
		case "class_declaration", "abstract_class_declaration":
			return "class"
		case "interface_declaration":
			return "interface"
		}
	}
	return ""
}

func definitionNameNode(n *Node, lang *Language) *Node {
	if child := n.ChildByFieldName("name", lang); child != nil {
		return child
	}
	return firstDescendantByType(n, lang,
		"type_identifier",
		"identifier",
		"field_identifier",
		"property_identifier",
	)
}

func callRefForNode(n *Node, lang *Language, source []byte) (CallRef, bool) {
	if n == nil || lang == nil {
		return CallRef{}, false
	}
	nodeType := n.Type(lang)
	if !isCallCandidate(lang.Name, nodeType) {
		return CallRef{}, false
	}
	var target *Node
	if lang.Name == "go" {
		n, target = goCallNodes(n, nodeType,
			func(k *Node) string { return k.Type(lang) },
			func(k *Node, field string) *Node { return k.ChildByFieldName(field, lang) },
			(*Node).NamedChild)
		if target == nil {
			return CallRef{}, false
		}
		nodeType = n.Type(lang)
	} else {
		target = callTargetNode(n, lang)
	}
	name, receiver, nameStart, nameEnd := expressionName(target, lang, source)
	if name == "" {
		return CallRef{}, false
	}
	return CallRef{
		Lang:          lang.Name,
		Kind:          "call",
		Name:          name,
		Receiver:      receiver,
		NodeType:      nodeType,
		StartByte:     n.StartByte(),
		EndByte:       n.EndByte(),
		NameStartByte: nameStart,
		NameEndByte:   nameEnd,
	}, true
}

// constructorRef records the site even when its target is computed at runtime.
func constructorRef(n *Node, lang *Language, source []byte) CallRef {
	ref := CallRef{Lang: lang.Name, Kind: "constructor", NodeType: "new_expression", StartByte: n.StartByte(), EndByte: n.EndByte()}
	target := n.ChildByFieldName("constructor", lang)
	if target == nil {
		return ref
	}
	name := target
	switch target.Type(lang) {
	case "identifier":
	case "member_expression":
		name = target.ChildByFieldName("property", lang)
		object := target.ChildByFieldName("object", lang)
		if name == nil || name.Type(lang) != "property_identifier" || object == nil {
			return ref
		}
		base := object
		for base != nil && base.Type(lang) == "member_expression" {
			base = base.ChildByFieldName("object", lang)
		}
		if base == nil {
			return ref
		}
		switch base.Type(lang) {
		case "identifier", "this", "super":
		default:
			return ref
		}
		ref.Receiver = object.Text(source)
	default:
		return ref
	}
	ref.Name, ref.NameStartByte, ref.NameEndByte = name.Text(source), name.StartByte(), name.EndByte()
	return ref
}

func isCallCandidate(langName, nodeType string) bool {
	if langName == "go" {
		switch nodeType {
		case "expression_statement", "go_statement", "defer_statement":
			return true
		}
	}
	return isCallNode(langName, nodeType)
}

// goCallNodes returns the call site and the expression that supplies its name.
// The Go grammar can parse F[T](x) as a conversion. Go permits calls but
// forbids conversions as expression statements and as go/defer operands.
// In value position the distinction requires name resolution.
func goCallNodes[N comparable](n N, nodeType string, kind func(N) string, field func(N, string) N, namedChild func(N, int) N) (N, N) {
	var zero N
	if nodeType == "call_expression" {
		target := field(n, "function")
		if target != zero && kind(target) == "index_expression" {
			target = field(target, "operand")
		}
		return n, target
	}
	for i := 0; ; i++ {
		expr := namedChild(n, i)
		if expr == zero {
			return zero, zero
		}
		switch kind(expr) {
		case "comment":
			continue
		case "type_conversion_expression":
			typ := field(expr, "type")
			if typ != zero && kind(typ) == "generic_type" {
				return expr, field(typ, "type")
			}
		}
		return zero, zero
	}
}

func isCallNode(langName, nodeType string) bool {
	switch langName {
	case "go", "javascript", "typescript", "tsx":
		return nodeType == "call_expression"
	case "java":
		switch nodeType {
		case "method_invocation", "constructor_invocation", "super_constructor_invocation", "explicit_constructor_invocation":
			return true
		}
	case "python", "starlark":
		return nodeType == "call"
	}
	return false
}

func callTargetNode(n *Node, lang *Language) *Node {
	for _, field := range []string{"function", "name", "constructor"} {
		if child := n.ChildByFieldName(field, lang); child != nil {
			return child
		}
	}
	for i := 0; i < n.ChildCount(); i++ {
		child := n.Child(i)
		if child == nil {
			continue
		}
		switch child.Type(lang) {
		case "argument_list", "arguments", "type_arguments":
			continue
		case "(", ")":
			continue
		}
		return child
	}
	return nil
}

func expressionName(n *Node, lang *Language, source []byte) (name, receiver string, nameStart, nameEnd uint32) {
	if n == nil {
		return "", "", 0, 0
	}
	if child := expressionNameNode(n, lang); child != nil {
		name = strings.TrimSpace(child.Text(source))
		nameStart = child.StartByte()
		nameEnd = child.EndByte()
		if nameStart > n.StartByte() && int(nameStart) <= len(source) {
			receiver = strings.TrimSpace(string(source[n.StartByte():nameStart]))
			receiver = strings.TrimRight(receiver, ".")
		}
		return name, receiver, nameStart, nameEnd
	}
	text := strings.TrimSpace(n.Text(source))
	if text == "" {
		return "", "", 0, 0
	}
	name = lastDottedName(text)
	if name == "" {
		return "", "", 0, 0
	}
	if idx := strings.LastIndex(text, name); idx >= 0 {
		nameStart = n.StartByte() + uint32(idx)
		nameEnd = nameStart + uint32(len(name))
		receiver = strings.TrimRight(strings.TrimSpace(text[:idx]), ".")
	}
	return name, receiver, nameStart, nameEnd
}

func expressionNameNode(n *Node, lang *Language) *Node {
	for _, field := range []string{"name", "field", "attribute", "property"} {
		if child := n.ChildByFieldName(field, lang); child != nil {
			return child
		}
	}
	return lastDescendantByType(n, lang,
		"field_identifier",
		"property_identifier",
		"identifier",
		"type_identifier",
	)
}

func appendHeritageForNode(n *Node, lang *Language, source []byte, refs *[]HeritageRef) {
	span, ok := definitionSpanForNode(n, lang, source)
	if !ok {
		return
	}
	appendHeritageForNodeWithSpan(span, n, lang, source, refs)
}

func appendHeritageForNodeWithSpan(span DefinitionSpan, n *Node, lang *Language, source []byte, refs *[]HeritageRef) {
	switch lang.Name {
	case "java":
		appendJavaHeritage(span, n, source, refs)
	case "python":
		appendPythonHeritage(span, n, lang, source, refs)
	case "javascript", "typescript", "tsx":
		appendECMAHeritage(span, n, lang, source, refs)
	}
}

func appendJavaHeritage(span DefinitionSpan, n *Node, source []byte, refs *[]HeritageRef) {
	if span.Kind != "class" && span.Kind != "interface" && span.Kind != "record" {
		return
	}
	header := declarationHeader(n.Text(source))
	appendDelimitedHeritage(span, header, "extends", "extends", []string{"implements", "permits"}, n.StartByte(), refs)
	appendDelimitedHeritage(span, header, "implements", "implements", []string{"permits"}, n.StartByte(), refs)
}

func appendPythonHeritage(span DefinitionSpan, n *Node, lang *Language, source []byte, refs *[]HeritageRef) {
	bases := n.ChildByFieldName("superclasses", lang)
	if bases == nil {
		return
	}
	for i := 0; i < bases.NamedChildCount(); i++ {
		base := bases.NamedChild(i)
		switch base.Type(lang) {
		case "keyword_argument", "dictionary_splat":
			continue
		}
		appendHeritageExpression(span, "base", base, base, lang, source, refs)
	}
}

func appendECMAHeritage(span DefinitionSpan, n *Node, lang *Language, source []byte, refs *[]HeritageRef) {
	for i := 0; i < n.NamedChildCount(); i++ {
		clause := n.NamedChild(i)
		switch clause.Type(lang) {
		case "extends_type_clause":
			appendHeritageList(span, "extends", clause, lang, source, refs)
		case "class_heritage":
			for j := 0; j < clause.NamedChildCount(); j++ {
				part := clause.NamedChild(j)
				switch part.Type(lang) {
				case "extends_clause":
					base := part.ChildByFieldName("value", lang)
					end := part.ChildByFieldName("type_arguments", lang)
					if end == nil {
						end = base
					}
					appendHeritageExpression(span, "extends", base, end, lang, source, refs)
				case "implements_clause":
					appendHeritageList(span, "implements", part, lang, source, refs)
				default:
					// JavaScript puts its extends expression directly in class_heritage.
					appendHeritageExpression(span, "extends", part, part, lang, source, refs)
				}
			}
		}
	}
}

func appendHeritageList(span DefinitionSpan, kind string, clause *Node, lang *Language, source []byte, refs *[]HeritageRef) {
	for i := 0; i < clause.NamedChildCount(); i++ {
		base := clause.NamedChild(i)
		appendHeritageExpression(span, kind, base, base, lang, source, refs)
	}
}

func appendHeritageExpression(span DefinitionSpan, kind string, base, end *Node, lang *Language, source []byte, refs *[]HeritageRef) {
	if base == nil || end == nil || base.IsExtra() || base.IsError() || base.IsMissing() || end.IsMissing() {
		return
	}
	startByte, endByte := base.StartByte(), end.EndByte()
	if startByte > endByte || uint64(endByte) > uint64(len(source)) {
		return
	}
	*refs = append(*refs, HeritageRef{
		Lang: span.Lang, Kind: kind, Name: span.Name, NodeType: span.NodeType,
		StartByte: span.StartByte, EndByte: span.EndByte,
		Parent: string(source[startByte:endByte]), ParentNodeType: base.Type(lang),
		ParentStartByte: startByte, ParentEndByte: endByte,
	})
}

func appendDelimitedHeritage(span DefinitionSpan, header, keyword, kind string, stopKeywords []string, baseByte uint32, refs *[]HeritageRef) {
	keywordAt := headerKeywordIndex(header, keyword)
	if keywordAt < 0 {
		return
	}
	start := keywordAt + len(keyword)
	end := len(header)
	for _, stop := range stopKeywords {
		if stopAt := headerKeywordIndex(header[start:], stop); stopAt >= 0 {
			end = start + stopAt
			break
		}
	}
	// Each parent is located by its offset in the list, so a parent whose text
	// also occurs earlier in the header (the class name) keeps its own span.
	for _, part := range splitHeritageList(header[start:end]) {
		appendHeritageRef(span, kind, part.text, start+part.offset, baseByte, refs)
	}
}

type heritagePart struct {
	text   string
	offset int
}

// heritageScanner tracks nesting while walking a declaration header so that
// headerKeywordIndex, splitHeritageList and cleanHeritageParent agree on
// which bytes are top-level code.
type heritageScanner struct {
	angleDepth   int
	bracketDepth int
}

// topLevel reports whether the scan is outside generic arguments,
// parentheses and brackets.
func (sc *heritageScanner) topLevel() bool {
	return sc.angleDepth == 0 && sc.bracketDepth == 0
}

// step consumes the token at text[i] and returns the index after it. String
// and character literals are skipped whole. Generic arguments never sit
// inside parentheses or brackets here, so '<' and '>' there (for example in
// an annotation argument) are operators and do not change the depth.
func (sc *heritageScanner) step(text string, i int) int {
	switch c := text[i]; c {
	case '"', '\'':
		for j := i + 1; j < len(text); j++ {
			switch text[j] {
			case '\\':
				j++
			case c:
				return j + 1
			}
		}
		return len(text)
	case '<':
		if sc.bracketDepth == 0 {
			sc.angleDepth++
		}
	case '>':
		if sc.bracketDepth == 0 && sc.angleDepth > 0 {
			sc.angleDepth--
		}
	case '(', '[':
		sc.bracketDepth++
	case ')', ']':
		if sc.bracketDepth > 0 {
			sc.bracketDepth--
		}
	}
	return i + 1
}

// splitHeritageList splits a heritage list at top-level commas and reports
// each part's byte offset in s.
func splitHeritageList(s string) []heritagePart {
	var out []heritagePart
	var sc heritageScanner
	from := 0
	flush := func(to int) {
		raw := s[from:to]
		lead := len(raw) - len(strings.TrimLeftFunc(raw, unicode.IsSpace))
		if text := strings.TrimSpace(raw); text != "" {
			out = append(out, heritagePart{text: text, offset: from + lead})
		}
	}
	for i := 0; i < len(s); {
		if s[i] == ',' && sc.topLevel() {
			flush(i)
			from = i + 1
		}
		i = sc.step(s, i)
	}
	flush(len(s))
	return out
}

// headerKeywordIndex is keywordIndex limited to top-level code, so the
// "extends" of a type-parameter bound (class A<T extends B>) is not the clause.
func headerKeywordIndex(text, keyword string) int {
	var sc heritageScanner
	for i := 0; i < len(text); {
		if sc.topLevel() && strings.HasPrefix(text[i:], keyword) {
			after := i + len(keyword)
			if (i == 0 || !isIdentByte(text[i-1])) && (after == len(text) || !isIdentByte(text[after])) {
				return i
			}
		}
		i = sc.step(text, i)
	}
	return -1
}

func appendHeritageRef(span DefinitionSpan, kind, parent string, parentOffset int, baseByte uint32, refs *[]HeritageRef) {
	parent = cleanHeritageParent(parent)
	if parent == "" {
		return
	}
	parentStart := baseByte + uint32(parentOffset)
	*refs = append(*refs, HeritageRef{
		Lang:            span.Lang,
		Kind:            kind,
		Name:            span.Name,
		Parent:          parent,
		NodeType:        span.NodeType,
		StartByte:       span.StartByte,
		EndByte:         span.EndByte,
		ParentStartByte: parentStart,
		ParentEndByte:   parentStart + uint32(len(parent)),
	})
}

// declarationHeader cuts text at the first '{', keeps text through the
// first ':' if present, and trims surrounding space.
func declarationHeader(text string) string {
	if idx := strings.IndexByte(text, '{'); idx >= 0 {
		text = text[:idx]
	}
	if idx := strings.IndexByte(text, ':'); idx >= 0 {
		text = text[:idx+1]
	}
	return strings.TrimSpace(text)
}

// cleanHeritageParent trims a parent to its type expression. It keeps generic
// arguments ("Map<K, V>") and leading annotations whole, and cuts at the first
// whitespace outside brackets that follows the type.
func cleanHeritageParent(parent string) string {
	parent = strings.TrimSpace(parent)
	parent = strings.TrimSuffix(parent, ":")
	parent = strings.TrimSpace(parent)
	if parent == "" {
		return ""
	}
	var sc heritageScanner
	tokenStart := 0
	for i := 0; i < len(parent); {
		switch parent[i] {
		case ' ', '\t', '\r', '\n':
			if !sc.topLevel() {
				break
			}
			if parent[tokenStart] == '@' {
				// An annotation precedes the type: keep scanning.
				tokenStart = i + 1
				for tokenStart < len(parent) && strings.IndexByte(" \t\r\n", parent[tokenStart]) >= 0 {
					tokenStart++
				}
				i = tokenStart
				continue
			}
			return strings.TrimSpace(parent[:i])
		}
		i = sc.step(parent, i)
	}
	return strings.TrimSpace(parent)
}

func lastDescendantByType(n *Node, lang *Language, types ...string) *Node {
	var found *Node
	var walk func(*Node)
	walk = func(cur *Node) {
		if cur == nil {
			return
		}
		typ := cur.Type(lang)
		for _, want := range types {
			if typ == want {
				found = cur
				break
			}
		}
		for i := 0; i < cur.ChildCount(); i++ {
			walk(cur.Child(i))
		}
	}
	walk(n)
	return found
}

func enclosingDefinitionCore(rd ccore.NodeReader, root *Node, start ccore.Node, byteOffset uint32, lang *Language, source []byte) (DefinitionSpan, bool) {
	sb, eb := rd.StartByte(start), rd.EndByte(start)
	if byteOffset < sb || byteOffset > eb {
		return DefinitionSpan{}, false
	}
	endByte := byteOffset
	if byteOffset < eb {
		endByte = byteOffset + 1
	}

	// Mirror Node.NamedNodeAtByte -> descendantForByteRangeContainedCore
	// without interning any public *Node headers.
	var bestChainBuf [64]ccore.Node
	bestChain := bestChainBuf[:0]
	bestValid := false
	if rd.Named(start) {
		bestChain = append(bestChain, start)
		bestValid = true
	}

	type frame struct {
		start int
		end   int
		idx   int
	}
	var curChainBuf [64]ccore.Node
	curChain := append(curChainBuf[:0], start)
	var kidBuf [64]ccore.Node
	kidPool := kidBuf[:0]
	var stackBuf [32]frame
	stack := stackBuf[:0]
	if rd.ChildCount(start) > 0 {
		s := len(kidPool)
		kidPool = rd.Children(start, kidPool)
		stack = append(stack, frame{start: s, end: len(kidPool), idx: s})
	}
	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		if top.idx >= top.end {
			kidPool = kidPool[:top.start]
			stack = stack[:len(stack)-1]
			if len(curChain) > 1 {
				curChain = curChain[:len(curChain)-1]
			}
			continue
		}
		k := kidPool[top.idx]
		top.idx++
		ksb, keb := rd.StartByte(k), rd.EndByte(k)
		if byteOffset < ksb || endByte > keb {
			continue
		}
		curChain = append(curChain, k)
		if rd.Named(k) {
			bestChain = append(bestChain[:0], curChain...)
			bestValid = true
		}
		if rd.ChildCount(k) > 0 {
			s := len(kidPool)
			kidPool = rd.Children(k, kidPool)
			stack = append(stack, frame{start: s, end: len(kidPool), idx: s})
		} else {
			curChain = curChain[:len(curChain)-1]
		}
	}
	if !bestValid {
		return DefinitionSpan{}, false
	}
	for i := len(bestChain) - 1; i >= 0; i-- {
		if span, ok := definitionSpanForCoreNode(rd, bestChain[i], lang, source); ok {
			return span, true
		}
	}
	if root != nil {
		for p := root.Parent(); p != nil; p = p.Parent() {
			if val, ok := engine.SameCoreOwnerValue((*engine.Node)(unsafe.Pointer(root)), (*engine.Node)(unsafe.Pointer(p))); ok {
				if span, ok := definitionSpanForCoreNode(rd, val, lang, source); ok {
					return span, true
				}
				continue
			}
			if span, ok := definitionSpanForNode(p, lang, source); ok {
				return span, true
			}
		}
	}
	return DefinitionSpan{}, false
}

func definitionSpanForCoreNode(rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte) (DefinitionSpan, bool) {
	if n.Null() || lang == nil {
		return DefinitionSpan{}, false
	}
	sym := rd.Symbol(n)
	if int(sym) >= len(lang.SymbolNames) {
		return DefinitionSpan{}, false
	}
	nodeType := lang.SymbolNames[sym]
	kind := definitionKind(lang.Name, nodeType)
	if kind == "" {
		return DefinitionSpan{}, false
	}
	nameNode, ok := definitionNameCoreNode(rd, n, lang)
	if !ok {
		return DefinitionSpan{}, false
	}
	name := strings.TrimSpace(coreNodeText(rd, nameNode, source))
	if name == "" {
		return DefinitionSpan{}, false
	}
	return DefinitionSpan{
		Lang:          lang.Name,
		Kind:          kind,
		Name:          name,
		NodeType:      nodeType,
		StartByte:     rd.StartByte(n),
		EndByte:       rd.EndByte(n),
		NameStartByte: rd.StartByte(nameNode),
		NameEndByte:   rd.EndByte(nameNode),
	}, true
}

func definitionNameCoreNode(rd ccore.NodeReader, n ccore.Node, lang *Language) (ccore.Node, bool) {
	if child, ok := coreChildByFieldName(rd, n, "name", lang); ok {
		return child, true
	}
	return firstDescendantByTypeCore(rd, n, lang,
		"type_identifier",
		"identifier",
		"field_identifier",
		"property_identifier",
	)
}

func callRefForCoreNode(rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte) (CallRef, bool) {
	if n.Null() || lang == nil {
		return CallRef{}, false
	}
	sym := rd.Symbol(n)
	if int(sym) >= len(lang.SymbolNames) {
		return CallRef{}, false
	}
	nodeType := lang.SymbolNames[sym]
	if !isCallCandidate(lang.Name, nodeType) {
		return CallRef{}, false
	}
	var target ccore.Node
	if lang.Name == "go" {
		n, target = goCallNodes(n, nodeType,
			func(k ccore.Node) string { return coreNodeType(rd, k, lang) },
			func(k ccore.Node, field string) ccore.Node {
				v, _ := coreChildByFieldName(rd, k, field, lang)
				return v
			},
			func(k ccore.Node, i int) ccore.Node { v, _ := rd.NamedChild(k, uint32(i)); return v })
		if target.Null() {
			return CallRef{}, false
		}
		nodeType = coreNodeType(rd, n, lang)
	} else {
		target, _ = callTargetCoreNode(rd, n, lang)
	}
	name, receiver, nameStart, nameEnd := expressionNameCore(rd, target, lang, source)
	if name == "" {
		return CallRef{}, false
	}
	return CallRef{
		Lang:          lang.Name,
		Kind:          "call",
		Name:          name,
		Receiver:      receiver,
		NodeType:      nodeType,
		StartByte:     rd.StartByte(n),
		EndByte:       rd.EndByte(n),
		NameStartByte: nameStart,
		NameEndByte:   nameEnd,
	}, true
}

// constructorRefCore records the site even when its target is computed at runtime.
func constructorRefCore(rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte) CallRef {
	ref := CallRef{Lang: lang.Name, Kind: "constructor", NodeType: "new_expression", StartByte: rd.StartByte(n), EndByte: rd.EndByte(n)}
	target, ok := coreChildByFieldName(rd, n, "constructor", lang)
	if !ok {
		return ref
	}
	name := target
	switch coreNodeType(rd, target, lang) {
	case "identifier":
	case "member_expression":
		prop, okProp := coreChildByFieldName(rd, target, "property", lang)
		object, okObj := coreChildByFieldName(rd, target, "object", lang)
		if !okProp || coreNodeType(rd, prop, lang) != "property_identifier" || !okObj {
			return ref
		}
		name = prop
		base := object
		for !base.Null() && coreNodeType(rd, base, lang) == "member_expression" {
			next, ok := coreChildByFieldName(rd, base, "object", lang)
			if !ok {
				base = ccore.Node{}
				break
			}
			base = next
		}
		if base.Null() {
			return ref
		}
		switch coreNodeType(rd, base, lang) {
		case "identifier", "this", "super":
		default:
			return ref
		}
		ref.Receiver = coreNodeText(rd, object, source)
	default:
		return ref
	}
	ref.Name, ref.NameStartByte, ref.NameEndByte = coreNodeText(rd, name, source), rd.StartByte(name), rd.EndByte(name)
	return ref
}

func callTargetCoreNode(rd ccore.NodeReader, n ccore.Node, lang *Language) (ccore.Node, bool) {
	for _, field := range []string{"function", "name", "constructor"} {
		if child, ok := coreChildByFieldName(rd, n, field, lang); ok {
			return child, true
		}
	}
	if rd.ChildCount(n) == 0 {
		return ccore.Node{}, false
	}
	var kidBuf [16]ccore.Node
	for _, child := range rd.Children(n, kidBuf[:0]) {
		switch coreNodeType(rd, child, lang) {
		case "argument_list", "arguments", "type_arguments":
			continue
		case "(", ")":
			continue
		}
		return child, true
	}
	return ccore.Node{}, false
}

func expressionNameCore(rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte) (name, receiver string, nameStart, nameEnd uint32) {
	if n.Null() {
		return "", "", 0, 0
	}
	if child, ok := expressionNameCoreNode(rd, n, lang); ok {
		name = strings.TrimSpace(coreNodeText(rd, child, source))
		nameStart = rd.StartByte(child)
		nameEnd = rd.EndByte(child)
		nStart := rd.StartByte(n)
		if nameStart > nStart && int(nameStart) <= len(source) {
			receiver = strings.TrimSpace(string(source[nStart:nameStart]))
			receiver = strings.TrimRight(receiver, ".")
		}
		return name, receiver, nameStart, nameEnd
	}
	text := strings.TrimSpace(coreNodeText(rd, n, source))
	if text == "" {
		return "", "", 0, 0
	}
	name = lastDottedName(text)
	if name == "" {
		return "", "", 0, 0
	}
	if idx := strings.LastIndex(text, name); idx >= 0 {
		nameStart = rd.StartByte(n) + uint32(idx)
		nameEnd = nameStart + uint32(len(name))
		receiver = strings.TrimRight(strings.TrimSpace(text[:idx]), ".")
	}
	return name, receiver, nameStart, nameEnd
}

func expressionNameCoreNode(rd ccore.NodeReader, n ccore.Node, lang *Language) (ccore.Node, bool) {
	for _, field := range []string{"name", "field", "attribute", "property"} {
		if child, ok := coreChildByFieldName(rd, n, field, lang); ok {
			return child, true
		}
	}
	return lastDescendantByTypeCore(rd, n, lang,
		"field_identifier",
		"property_identifier",
		"identifier",
		"type_identifier",
	)
}

func appendHeritageForCoreNode(rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte, refs *[]HeritageRef) {
	span, ok := definitionSpanForCoreNode(rd, n, lang, source)
	if !ok {
		return
	}
	appendHeritageForCoreNodeWithSpan(span, rd, n, lang, source, refs)
}

func appendHeritageForCoreNodeWithSpan(span DefinitionSpan, rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte, refs *[]HeritageRef) {
	switch lang.Name {
	case "java":
		appendJavaHeritageCore(span, rd, n, source, refs)
	case "python":
		appendPythonHeritageCore(span, rd, n, lang, source, refs)
	case "javascript", "typescript", "tsx":
		appendECMAHeritageCore(span, rd, n, lang, source, refs)
	}
}

func appendJavaHeritageCore(span DefinitionSpan, rd ccore.NodeReader, n ccore.Node, source []byte, refs *[]HeritageRef) {
	if span.Kind != "class" && span.Kind != "interface" && span.Kind != "record" {
		return
	}
	header := declarationHeader(coreNodeText(rd, n, source))
	startByte := rd.StartByte(n)
	appendDelimitedHeritage(span, header, "extends", "extends", []string{"implements", "permits"}, startByte, refs)
	appendDelimitedHeritage(span, header, "implements", "implements", []string{"permits"}, startByte, refs)
}

func appendPythonHeritageCore(span DefinitionSpan, rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte, refs *[]HeritageRef) {
	bases, ok := coreChildByFieldName(rd, n, "superclasses", lang)
	if !ok || rd.ChildCount(bases) == 0 {
		return
	}
	var kidBuf [16]ccore.Node
	for _, base := range rd.Children(bases, kidBuf[:0]) {
		if !rd.Named(base) {
			continue
		}
		switch coreNodeType(rd, base, lang) {
		case "keyword_argument", "dictionary_splat":
			continue
		}
		appendHeritageExpressionCore(span, "base", rd, base, base, lang, source, refs)
	}
}

func appendECMAHeritageCore(span DefinitionSpan, rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte, refs *[]HeritageRef) {
	if rd.ChildCount(n) == 0 {
		return
	}
	var clauseBuf [16]ccore.Node
	var partBuf [16]ccore.Node
	for _, clause := range rd.Children(n, clauseBuf[:0]) {
		if !rd.Named(clause) {
			continue
		}
		switch coreNodeType(rd, clause, lang) {
		case "extends_type_clause":
			appendHeritageListCore(span, "extends", rd, clause, lang, source, refs)
		case "class_heritage":
			if rd.ChildCount(clause) == 0 {
				continue
			}
			for _, part := range rd.Children(clause, partBuf[:0]) {
				if !rd.Named(part) {
					continue
				}
				switch coreNodeType(rd, part, lang) {
				case "extends_clause":
					base, okBase := coreChildByFieldName(rd, part, "value", lang)
					if !okBase {
						continue
					}
					end, okEnd := coreChildByFieldName(rd, part, "type_arguments", lang)
					if !okEnd {
						end = base
					}
					appendHeritageExpressionCore(span, "extends", rd, base, end, lang, source, refs)
				case "implements_clause":
					appendHeritageListCore(span, "implements", rd, part, lang, source, refs)
				default:
					// JavaScript puts its extends expression directly in class_heritage.
					appendHeritageExpressionCore(span, "extends", rd, part, part, lang, source, refs)
				}
			}
		}
	}
}

func appendHeritageListCore(span DefinitionSpan, kind string, rd ccore.NodeReader, clause ccore.Node, lang *Language, source []byte, refs *[]HeritageRef) {
	if rd.ChildCount(clause) == 0 {
		return
	}
	var kidBuf [16]ccore.Node
	for _, base := range rd.Children(clause, kidBuf[:0]) {
		if !rd.Named(base) {
			continue
		}
		appendHeritageExpressionCore(span, kind, rd, base, base, lang, source, refs)
	}
}

func appendHeritageExpressionCore(span DefinitionSpan, kind string, rd ccore.NodeReader, base, end ccore.Node, lang *Language, source []byte, refs *[]HeritageRef) {
	if base.Null() || end.Null() || rd.Extra(base) || rd.IsError(base) || rd.Missing(base) || rd.Missing(end) {
		return
	}
	startByte, endByte := rd.StartByte(base), rd.EndByte(end)
	if startByte > endByte || uint64(endByte) > uint64(len(source)) {
		return
	}
	*refs = append(*refs, HeritageRef{
		Lang: span.Lang, Kind: kind, Name: span.Name, NodeType: span.NodeType,
		StartByte: span.StartByte, EndByte: span.EndByte,
		Parent: string(source[startByte:endByte]), ParentNodeType: coreNodeType(rd, base, lang),
		ParentStartByte: startByte, ParentEndByte: endByte,
	})
}
