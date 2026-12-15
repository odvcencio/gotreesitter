package gotreesitter

import (
	"fmt"
	"strings"
	"sync"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/declarationfacts"
	"github.com/odvcencio/gotreesitter/internal/syntaxfacts"
)

// FactKind selects the outputs that a FactProgram emits.
type FactKind uint8

const (
	// FactDefinitions selects declaration spans.
	FactDefinitions FactKind = 1 << iota
	// FactCalls selects call-site references.
	FactCalls
	// FactHeritage selects inheritance and base-class references.
	FactHeritage
	// FactImports selects package and dependency declarations.
	FactImports

	// FactDeclarations selects grammar-owned declaration facts and type shapes.
	// It requires WithDeclarationRules and emits into FactSet.Declarations.
	// Combine it with FactDefinitions to retain ordinary function/method facts.
	FactDeclarations

	// FactSignatures selects grammar-owned function and method signatures.
	// It requires WithSignatureRules. Grammar rows may name bound function values;
	// unbound function literals and function types are excluded.
	FactSignatures
	// FactCallArguments selects direct call arguments, independently of FactCalls.
	// It requires WithCallArgumentRules. JavaScript, TypeScript and TSX constructor
	// arguments use the new_expression range, including when FactConstructorCalls is off.
	FactCallArguments
	// FactConstructorCalls emits JS, TS and TSX new expressions into Calls, independently of FactCalls.
	FactConstructorCalls

	// FactAll selects the original fact kinds. FactDeclarations is opt-in and
	// intentionally excluded to preserve existing results.
	FactAll = FactDefinitions | FactCalls | FactHeritage | FactImports
)

// FactSet contains the language-neutral facts emitted by a FactProgram.
type FactSet struct {
	Definitions []DefinitionSpan
	Calls       []CallRef
	Heritage    []HeritageRef
	Imports     []ImportRef
	// Declarations is opt-in and leaves Definitions unchanged.
	Declarations  []DeclarationFact  `json:",omitempty"`
	Signatures    []SignatureFact    `json:",omitempty"`
	CallArguments []CallArgumentFact `json:",omitempty"`
}

// FactProgram is a compiled, reusable syntax-fact extractor.
//
// Each grammar symbol indexes one packed instruction. Extraction executes the
// ordinary selected operations during one tree traversal. A program only
// accepts trees built with the Language value supplied to NewFactProgram.
// FactDeclarations is opt-in: attach grammar-owned rows with
// WithDeclarationRules to populate Declarations in a separate internal pass.
// Definitions stays unchanged even when both bits are selected. FactAll
// retains the original selection. Signatures and call arguments likewise require
// their bits and grammar-owned options. Disabled kinds add no traversal.
type FactProgram struct {
	language      *Language
	kinds         FactKind
	code          []factInstruction
	fields        factProgramFields
	importer      factImporter
	hasOperations bool
	declarations  *declarationfacts.Program
	signatures    *syntaxfacts.Signatures
	arguments     *syntaxfacts.Arguments
}

type factInstruction uint16

const factDefinitionKindMask factInstruction = 0x000f

const (
	factOpCall factInstruction = 1 << (4 + iota)
	factOpHeritage
	factOpImport
	factRoleDefinitionName
	factRoleCallName
	factRoleCallTargetSkip
	factOpConstructor
)

const factOperationMask = factDefinitionKindMask | factOpCall | factOpHeritage | factOpImport | factOpConstructor

type factDefinitionKind uint16

const (
	factDefinitionNone factDefinitionKind = iota
	factDefinitionFunction
	factDefinitionMethod
	factDefinitionType
	factDefinitionClass
	factDefinitionInterface
	factDefinitionEnum
	factDefinitionRecord
	factDefinitionConstructor
)

type factImporter uint8

const (
	factImporterNone factImporter = iota
	factImporterGo
	factImporterJava
	factImporterPython
	factImporterStarlark
)

type factProgramFields struct {
	definitionName FieldID
	callTarget     [3]FieldID
	expressionName [4]FieldID
}

// NewFactProgram compiles a reusable extractor with the original constructor
// signature. FactAll retains the original outputs. Use
// NewFactProgramWithOptions to attach opt-in grammar-owned declaration rules.
func NewFactProgram(lang *Language, kinds FactKind) (*FactProgram, error) {
	return NewFactProgramWithOptions(lang, kinds)
}

// NewFactProgramWithOptions compiles selected facts and applies opts in order.
// FactDeclarations emits grammar-owned facts into FactSet.Declarations without
// changing Definitions. Attach rows with WithDeclarationRules; unsupported
// grammar data is dropped. Without the bit, no declaration program is compiled.
func NewFactProgramWithOptions(lang *Language, kinds FactKind, opts ...FactProgramOption) (*FactProgram, error) {
	if lang == nil {
		return nil, fmt.Errorf("fact program: language is nil")
	}

	program := &FactProgram{
		language: lang,
		kinds:    kinds,
		code:     make([]factInstruction, len(lang.SymbolNames)),
		importer: factImporterForLanguage(lang.Name, kinds),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(program)
		}
	}
	program.compileFields()
	program.compileInstructions()
	return program, nil
}

// DeclarationRule describes one declaration shape using grammar data only.
// By default, names must be direct children in NameField with exactly NameNodeType.
// Every nonblank name emits a sibling span covering the whole NodeType node.
// A rule never searches descendants for a guessed name. BaseName instead follows
// TypeNames through a direct BaseNameField (or one named child), emitting an
// embedding after stripping type wrappers. ExcludeNames omits constraint terms.
//
// Ancestors lists an exact parent chain, nearest first. ContainerNameField
// and ContainerNameNodeType select a single name on its last ancestor;
// ContainerTypeField must link that ancestor to the preceding ancestor.
// ContainerPath optionally replaces this fixed ownership with exact recursive
// paths, producing dotted names and retaining the direct owner's range.
// AllowAnonymousContainer retains the last ancestor's range with an empty
// name if no ContainerPath matches. It requires both Ancestors and ContainerPath.
// Without either container selection the rule has no container.
//
// TypeField/TypeNodeType optionally constrain the declaration's direct type
// child. Shape is set only on Kind "type". For several matching rules on one
// node, the first applicable rule wins. Missing grammar data fails closed.
// ParentChildField/ParentChildNodeType select a direct parent field child (for
// example the const/let keyword). NameSelf names the matched node; NameWrappers
// traverses all children of the specified wrappers. NamePaths follows one
// field or sole named child at a time and can select additional name leaves.
type DeclarationRule = declarationfacts.Rule

// FactProgramOption configures a FactProgram.
type FactProgramOption func(*FactProgram)

// WithDeclarationRules attaches grammar-owned declaration rules. A later
// option replaces earlier rules. The option has no effect unless
// FactDeclarations is selected; ordinary programs compile no extra operations
// and allocate no rule storage. NewFactProgramWithOptions owns the compiled data.
func WithDeclarationRules(rules []DeclarationRule) FactProgramOption {
	return func(p *FactProgram) {
		if p.kinds&FactDeclarations == 0 {
			return
		}
		p.declarations = declarationfacts.Compile(p.factGrammar(), rules)
	}
}

// Kinds returns the outputs selected when the program was compiled.
func (p *FactProgram) Kinds() FactKind {
	if p == nil {
		return 0
	}
	return p.kinds
}

// Extract emits ordinary facts in one traversal and, when enabled, declaration
// facts in a separate internal pass. It returns an empty set for a nil tree or
// a tree built with a different Language value.
func (p *FactProgram) Extract(tree *Tree) FactSet {
	if p == nil || tree == nil || tree.Language() != p.language || (!p.hasOperations && p.declarations == nil && p.signatures == nil && p.arguments == nil) {
		return FactSet{}
	}
	root := tree.RootNode()
	if root == nil {
		return FactSet{}
	}

	var facts FactSet
	p.extractTo(tree, root, &facts)
	return facts
}

// ExtractInto replaces dst with the selected facts and reuses its slice storage.
// It clears previous entries, including facts from kinds that this program excludes.
// A nil program, invalid tree, or language mismatch leaves dst empty with its capacity retained.
// A nil dst has no effect.
//
// Results share storage with dst. Clone the result slices before the next extraction to retain them.
// Use a separate destination for each concurrent extraction.
// Signature parameter and modifier slices are freshly allocated; only the
// outer Signatures slice is reused. Clearing a signature releases its nested
// slices and strings.
// Assign FactSet{} to *dst when its retained storage is no longer needed.
func (p *FactProgram) ExtractInto(tree *Tree, dst *FactSet) {
	if dst == nil {
		return
	}
	clear(dst.Signatures)
	clear(dst.CallArguments)
	clear(dst.Declarations)
	clear(dst.Definitions)
	clear(dst.Calls)
	clear(dst.Heritage)
	clear(dst.Imports)
	dst.Signatures = dst.Signatures[:0]
	dst.CallArguments = dst.CallArguments[:0]
	dst.Declarations = dst.Declarations[:0]
	dst.Definitions = dst.Definitions[:0]
	dst.Calls = dst.Calls[:0]
	dst.Heritage = dst.Heritage[:0]
	dst.Imports = dst.Imports[:0]

	if p == nil || tree == nil || tree.Language() != p.language || (!p.hasOperations && p.declarations == nil && p.signatures == nil && p.arguments == nil) {
		return
	}
	root := tree.RootNode()
	if root == nil {
		return
	}
	p.extractTo(tree, root, dst)
}

func (p *FactProgram) extractTo(tree *Tree, root *Node, dst *FactSet) {
	source := tree.Source()
	if rd, _, startVal, ok := directCoreTreeRoot(tree); ok {
		if p.hasOperations {
			p.extractCoreNode(rd, startVal, source, p.importer != factImporterNone, dst)
		}
		if p.declarations != nil || p.signatures != nil || p.arguments != nil {
			walk := acquireCoreFactWalk()
			defer releaseCoreFactWalk(walk)
			if startFact, ok := walk.init(rd, p.language, root); ok {
				if p.declarations != nil {
					declarationfacts.Extract(p.declarations, walk, startFact, source, &dst.Declarations)
				}
				if p.signatures != nil {
					syntaxfacts.ExtractSignatures(p.signatures, walk, startFact, source, &dst.Signatures)
				}
				if p.arguments != nil {
					syntaxfacts.ExtractArguments(p.arguments, walk, startFact, source, func(id coreFactID, src []byte) bool {
						return p.acceptArgumentCallCore(rd, walk.nodeVal(id), src)
					}, &dst.CallArguments)
				}
				return
			}
			reader := publicFactReader{lang: p.language}
			if p.declarations != nil {
				declarationfacts.Extract(p.declarations, reader, root, source, &dst.Declarations)
			}
			if p.signatures != nil {
				syntaxfacts.ExtractSignatures(p.signatures, reader, root, source, &dst.Signatures)
			}
			if p.arguments != nil {
				syntaxfacts.ExtractArguments(p.arguments, reader, root, source, p.acceptArgumentCall, &dst.CallArguments)
			}
		}
		return
	}

	if p.hasOperations {
		p.extractNode(root, source, p.importer != factImporterNone, dst)
	}
	reader := publicFactReader{lang: p.language}
	if p.declarations != nil {
		declarationfacts.Extract(p.declarations, reader, root, source, &dst.Declarations)
	}
	if p.signatures != nil {
		syntaxfacts.ExtractSignatures(p.signatures, reader, root, source, &dst.Signatures)
	}
	if p.arguments != nil {
		syntaxfacts.ExtractArguments(p.arguments, reader, root, source, p.acceptArgumentCall, &dst.CallArguments)
	}
}

// ExtractBound emits selected facts from a BoundTree.
// It uses the same guards and traversal as Extract.
func (p *FactProgram) ExtractBound(tree *BoundTree) FactSet {
	if tree == nil {
		return p.Extract(nil)
	}
	return p.Extract(boundTreeInner(tree))
}

func (p *FactProgram) compileFields() {
	if p == nil || p.language == nil {
		return
	}
	if p.kinds&(FactDefinitions|FactHeritage) != 0 {
		p.fields.definitionName = factFieldByName(p.language, "name")
	}
	if p.kinds&(FactCalls|FactCallArguments) != 0 {
		p.fields.callTarget = [3]FieldID{
			factFieldByName(p.language, "function"),
			factFieldByName(p.language, "name"),
			factFieldByName(p.language, "constructor"),
		}
		p.fields.expressionName = [4]FieldID{
			factFieldByName(p.language, "name"),
			factFieldByName(p.language, "field"),
			factFieldByName(p.language, "attribute"),
			factFieldByName(p.language, "property"),
		}
	}
}

func factFieldByName(lang *Language, name string) FieldID {
	field, _ := lang.FieldByName(name)
	return field
}

func (p *FactProgram) compileInstructions() {
	for symbol, rawName := range p.language.SymbolNames {
		nodeType := unescapePunctuationSymbolName(rawName)
		instruction := p.compileInstruction(nodeType)
		p.code[symbol] = instruction
		if instruction&factOperationMask != 0 {
			p.hasOperations = true
		}
	}
}

func (p *FactProgram) compileInstruction(nodeType string) factInstruction {
	var instruction factInstruction
	if p.kinds&(FactDefinitions|FactHeritage) != 0 {
		kind := factDefinitionKindForName(definitionKind(p.language.Name, nodeType))
		instruction |= factInstruction(kind)
		if p.kinds&FactHeritage != 0 && factDefinitionHasHeritage(p.language.Name, kind) {
			instruction |= factOpHeritage
		}
		if factDefinitionNameNodeType(nodeType) {
			instruction |= factRoleDefinitionName
		}
	}
	if p.kinds&(FactCalls|FactCallArguments) != 0 {
		if p.kinds&FactCalls != 0 && isCallCandidate(p.language.Name, nodeType) {
			instruction |= factOpCall
		}
		if factCallNameNodeType(nodeType) {
			instruction |= factRoleCallName
		}
		if factCallTargetSkipNodeType(nodeType) {
			instruction |= factRoleCallTargetSkip
		}
	}
	if p.kinds&FactConstructorCalls != 0 && nodeType == "new_expression" {
		switch p.language.Name {
		case "javascript", "typescript", "tsx":
			instruction |= factOpConstructor
		}
	}
	if p.kinds&FactImports != 0 && factImportNodeType(p.importer, nodeType) {
		instruction |= factOpImport
	}
	return instruction
}

func factDefinitionKindForName(kind string) factDefinitionKind {
	switch kind {
	case "function":
		return factDefinitionFunction
	case "method":
		return factDefinitionMethod
	case "type":
		return factDefinitionType
	case "class":
		return factDefinitionClass
	case "interface":
		return factDefinitionInterface
	case "enum":
		return factDefinitionEnum
	case "record":
		return factDefinitionRecord
	case "constructor":
		return factDefinitionConstructor
	default:
		return factDefinitionNone
	}
}

// String returns the definition kind name, or "" for factDefinitionNone and unknown kinds.
func (k factDefinitionKind) String() string {
	switch k {
	case factDefinitionFunction:
		return "function"
	case factDefinitionMethod:
		return "method"
	case factDefinitionType:
		return "type"
	case factDefinitionClass:
		return "class"
	case factDefinitionInterface:
		return "interface"
	case factDefinitionEnum:
		return "enum"
	case factDefinitionRecord:
		return "record"
	case factDefinitionConstructor:
		return "constructor"
	default:
		return ""
	}
}

func factDefinitionHasHeritage(langName string, kind factDefinitionKind) bool {
	switch langName {
	case "java":
		return kind == factDefinitionClass || kind == factDefinitionInterface || kind == factDefinitionRecord || kind == factDefinitionEnum
	case "python", "javascript", "typescript", "tsx":
		return kind == factDefinitionClass || kind == factDefinitionInterface
	default:
		return false
	}
}

func factDefinitionNameNodeType(nodeType string) bool {
	switch nodeType {
	case "type_identifier", "identifier", "field_identifier", "property_identifier":
		return true
	default:
		return false
	}
}

func factCallNameNodeType(nodeType string) bool {
	switch nodeType {
	case "field_identifier", "property_identifier", "identifier", "type_identifier":
		return true
	default:
		return false
	}
}

func factCallTargetSkipNodeType(nodeType string) bool {
	switch nodeType {
	case "argument_list", "arguments", "type_arguments", "(", ")":
		return true
	default:
		return false
	}
}

func factImporterForLanguage(langName string, kinds FactKind) factImporter {
	if kinds&FactImports == 0 {
		return factImporterNone
	}
	switch langName {
	case "go":
		return factImporterGo
	case "java":
		return factImporterJava
	case "python":
		return factImporterPython
	case "starlark":
		return factImporterStarlark
	default:
		return factImporterNone
	}
}

func factImportNodeType(importer factImporter, nodeType string) bool {
	switch importer {
	case factImporterGo:
		return nodeType == "package_clause" || nodeType == "import_declaration"
	case factImporterJava:
		return nodeType == "package_declaration" || nodeType == "import_declaration"
	case factImporterPython:
		switch nodeType {
		case "import_statement", "import_from_statement", "future_import_statement":
			return true
		}
	case factImporterStarlark:
		return nodeType == "call"
	}
	return false
}

func (p *FactProgram) instruction(n *Node) factInstruction {
	if n == nil {
		return 0
	}
	symbol := int(n.Symbol())
	if symbol >= len(p.code) {
		return 0
	}
	return p.code[symbol]
}

func (p *FactProgram) extractNode(n *Node, source []byte, importsActive bool, facts *FactSet) {
	if n == nil {
		return
	}
	instruction := p.instruction(n)
	definitionKind := factDefinitionKind(instruction & factDefinitionKindMask)
	if definitionKind != factDefinitionNone {
		if span, ok := p.definitionSpan(n, definitionKind, source); ok {
			if p.kinds&FactDefinitions != 0 {
				facts.Definitions = append(facts.Definitions, span)
			}
			if instruction&factOpHeritage != 0 {
				appendHeritageForNodeWithSpan(span, n, p.language, source, &facts.Heritage)
			}
		}
	}
	if instruction&factOpConstructor != 0 {
		facts.Calls = append(facts.Calls, constructorRef(n, p.language, source))
	}
	if instruction&factOpCall != 0 {
		if ref, ok := p.callRef(n, source); ok {
			facts.Calls = append(facts.Calls, ref)
		}
	}

	descendImports := importsActive
	if importsActive && instruction&factOpImport != 0 {
		descendImports = p.extractImportNode(n, source, &facts.Imports)
	}
	if !descendImports && p.kinds&^FactImports == 0 {
		return
	}

	childCount := nodeChildCountNoMaterialize(n)
	for i := 0; i < childCount; i++ {
		p.extractNode(nodeChildAtForParentAPI(n, i), source, descendImports, facts)
	}
}

func (p *FactProgram) definitionSpan(n *Node, kind factDefinitionKind, source []byte) (DefinitionSpan, bool) {
	nameNode := factChildByField(n, p.fields.definitionName)
	if nameNode == nil {
		nameNode = p.firstDescendantWithRole(n, factRoleDefinitionName)
	}
	if nameNode == nil {
		return DefinitionSpan{}, false
	}
	name := strings.TrimSpace(nameNode.Text(source))
	if name == "" {
		return DefinitionSpan{}, false
	}
	return DefinitionSpan{
		Lang:          p.language.Name,
		Kind:          kind.String(),
		Name:          name,
		NodeType:      n.Type(p.language),
		StartByte:     n.StartByte(),
		EndByte:       n.EndByte(),
		NameStartByte: nameNode.StartByte(),
		NameEndByte:   nameNode.EndByte(),
	}, true
}

func (p *FactProgram) callRef(n *Node, source []byte) (CallRef, bool) {
	if p.language.Name == "go" && n.Type(p.language) != "call_expression" {
		return callRefForNode(n, p.language, source)
	}
	target := factChildByAnyField(n, p.fields.callTarget[:])
	if target == nil {
		childCount := nodeChildCountNoMaterialize(n)
		for i := 0; i < childCount; i++ {
			child := nodeChildAtForParentAPI(n, i)
			if child == nil || p.instruction(child)&factRoleCallTargetSkip != 0 {
				continue
			}
			target = child
			break
		}
	}
	if p.language.Name == "go" && target != nil && target.Type(p.language) == "index_expression" {
		target = target.ChildByFieldName("operand", p.language)
	}
	name, receiver, nameStart, nameEnd := p.expressionName(target, source)
	if name == "" {
		return CallRef{}, false
	}
	return CallRef{
		Lang:          p.language.Name,
		Kind:          "call",
		Name:          name,
		Receiver:      receiver,
		NodeType:      n.Type(p.language),
		StartByte:     n.StartByte(),
		EndByte:       n.EndByte(),
		NameStartByte: nameStart,
		NameEndByte:   nameEnd,
	}, true
}

func (p *FactProgram) expressionName(n *Node, source []byte) (name, receiver string, nameStart, nameEnd uint32) {
	if n == nil {
		return "", "", 0, 0
	}
	nameNode := factChildByAnyField(n, p.fields.expressionName[:])
	if nameNode == nil {
		nameNode = p.lastDescendantWithRole(n, factRoleCallName)
	}
	if nameNode != nil {
		name = strings.TrimSpace(nameNode.Text(source))
		nameStart = nameNode.StartByte()
		nameEnd = nameNode.EndByte()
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
	if index := strings.LastIndex(text, name); index >= 0 {
		nameStart = n.StartByte() + uint32(index)
		nameEnd = nameStart + uint32(len(name))
		receiver = strings.TrimRight(strings.TrimSpace(text[:index]), ".")
	}
	return name, receiver, nameStart, nameEnd
}

func factChildByAnyField(n *Node, fields []FieldID) *Node {
	for _, field := range fields {
		if child := factChildByField(n, field); child != nil {
			return child
		}
	}
	return nil
}

func factChildByField(n *Node, field FieldID) *Node {
	if n == nil || field == 0 {
		return nil
	}
	childCount := nodeChildCountNoMaterialize(n)
	for i := 0; i < childCount; i++ {
		if nodeFieldIDAt(n, i) == field {
			return nodeChildAtForParentAPI(n, i)
		}
	}
	return nil
}

func (p *FactProgram) firstDescendantWithRole(n *Node, role factInstruction) *Node {
	if n == nil {
		return nil
	}
	if p.instruction(n)&role != 0 {
		return n
	}
	childCount := nodeChildCountNoMaterialize(n)
	for i := 0; i < childCount; i++ {
		if found := p.firstDescendantWithRole(nodeChildAtForParentAPI(n, i), role); found != nil {
			return found
		}
	}
	return nil
}

func (p *FactProgram) lastDescendantWithRole(n *Node, role factInstruction) *Node {
	if n == nil {
		return nil
	}
	var found *Node
	if p.instruction(n)&role != 0 {
		found = n
	}
	childCount := nodeChildCountNoMaterialize(n)
	for i := 0; i < childCount; i++ {
		if childFound := p.lastDescendantWithRole(nodeChildAtForParentAPI(n, i), role); childFound != nil {
			found = childFound
		}
	}
	return found
}

func (p *FactProgram) extractImportNode(n *Node, source []byte, refs *[]ImportRef) bool {
	switch p.importer {
	case factImporterGo:
		return extractGoImportNode(n, p.language, source, refs)
	case factImporterJava:
		return extractJavaImportNode(n, p.language, source, refs)
	case factImporterPython:
		return extractPythonImportNode(n, p.language, source, refs)
	case factImporterStarlark:
		return extractStarlarkImportNode(n, p.language, source, refs)
	default:
		return true
	}
}

// TypeNameRule selects a base type identifier through grammar-owned paths.
type TypeNameRule = declarationfacts.TypeNameRule

// ContainerRule describes exact, optionally recursive type-body ownership.
type ContainerRule = declarationfacts.ContainerRule

// SignatureRule describes a grammar-owned declared function or method.
type SignatureRule = syntaxfacts.SignatureRule

// ParameterRule describes one grouped or unnamed parameter declaration.
type ParameterRule = syntaxfacts.ParameterRule

// ExpressionKindRule maps a grammar node type to a normalized argument kind.
type ExpressionKindRule = syntaxfacts.ExpressionKindRule

// CallArgumentRule selects a call's direct argument list and expression kinds.
type CallArgumentRule = syntaxfacts.CallArgumentRule

// WithSignatureRules replaces signature rules when FactSignatures is selected.
// With the bit off, it retains no rows and compiles no instructions.
func WithSignatureRules(rules []SignatureRule) FactProgramOption {
	return func(p *FactProgram) {
		if p.kinds&FactSignatures != 0 {
			p.signatures = syntaxfacts.CompileSignatures(p.factGrammar(), rules)
		}
	}
}

// WithCallArgumentRules replaces argument rules when FactCallArguments is selected.
// Ordinary call ranges join Calls even when FactCalls is off. Standalone
// constructor arguments use the new_expression range and can join FactConstructorCalls. With
// the bit off, it retains no rows and adds no extraction pass.
func WithCallArgumentRules(rules []CallArgumentRule) FactProgramOption {
	return func(p *FactProgram) {
		if p.kinds&FactCallArguments != 0 {
			p.arguments = syntaxfacts.CompileArguments(p.factGrammar(), rules)
		}
	}
}

func (p *FactProgram) factGrammar() declarationfacts.Grammar {
	lang := p.language
	return declarationfacts.Grammar{Names: lang.SymbolNames,
		Symbol: func(name string) (uint16, bool) { s, ok := lang.SymbolByName(name); return uint16(s), ok },
		Field:  func(name string) (uint16, bool) { f, ok := lang.FieldByName(name); return uint16(f), ok }}
}

type publicFactReader struct {
	lang *Language
}

func (r publicFactReader) Lang() string               { return r.lang.Name }
func (r publicFactReader) NodeSymbol(n *Node) uint16  { return uint16(n.Symbol()) }
func (r publicFactReader) NodeParent(n *Node) *Node   { return n.Parent() }
func (r publicFactReader) NodeChildCount(n *Node) int { return nodeChildCountNoMaterialize(n) }
func (r publicFactReader) NodeChild(n *Node, i int) *Node {
	return nodeChildAtForParentAPI(n, i)
}
func (r publicFactReader) NodeField(n *Node, i int) uint16   { return uint16(nodeFieldIDAt(n, i)) }
func (r publicFactReader) NodeMissing(n *Node) bool          { return n.IsMissing() }
func (r publicFactReader) NodeNamed(n *Node) bool            { return n.IsNamed() }
func (r publicFactReader) NodeText(n *Node, s []byte) string { return n.Text(s) }
func (r publicFactReader) NodeTypeName(n *Node) string       { return n.Type(r.lang) }
func (r publicFactReader) NodeStartByte(n *Node) uint32      { return n.StartByte() }
func (r publicFactReader) NodeEndByte(n *Node) uint32        { return n.EndByte() }
func (r publicFactReader) EnterNode(*Node)                   {}
func (r publicFactReader) LeaveNode()                        {}

// coreFactID is a compact 4-byte index into coreFactWalk's LIFO arena.
// Zero represents the null node; valid IDs start at 1.
type coreFactID uint32

type coreKidSpan struct {
	start uint32
	count uint32
}

type coreFactWalk struct {
	rd      ccore.NodeReader
	lang    *Language
	vals    []ccore.Node
	parents []coreFactID
	kids    []coreKidSpan
	stack   []int
}

var coreFactWalkPool = sync.Pool{
	New: func() any {
		return &coreFactWalk{}
	},
}

const (
	coreFactWalkMaxPoolVals  = 8192
	coreFactWalkMaxPoolStack = 256
)

func acquireCoreFactWalk() *coreFactWalk {
	return coreFactWalkPool.Get().(*coreFactWalk)
}

func releaseCoreFactWalk(w *coreFactWalk) {
	if w == nil {
		return
	}
	w.rd = ccore.NodeReader{}
	w.lang = nil
	if cap(w.vals) > coreFactWalkMaxPoolVals || cap(w.parents) > coreFactWalkMaxPoolVals || cap(w.kids) > coreFactWalkMaxPoolVals {
		w.vals = nil
		w.parents = nil
		w.kids = nil
	} else {
		w.vals = w.vals[:0]
		w.parents = w.parents[:0]
		w.kids = w.kids[:0]
	}
	if cap(w.stack) > coreFactWalkMaxPoolStack {
		w.stack = nil
	} else {
		w.stack = w.stack[:0]
	}
	coreFactWalkPool.Put(w)
}

var _ declarationfacts.NodeReader[coreFactID] = (*coreFactWalk)(nil)

func (w *coreFactWalk) init(rd ccore.NodeReader, lang *Language, root *Node) (coreFactID, bool) {
	w.rd = rd
	w.lang = lang
	w.vals = append(w.vals[:0], ccore.Node{})
	w.parents = append(w.parents[:0], 0)
	w.kids = append(w.kids[:0], coreKidSpan{})
	w.stack = w.stack[:0]
	var chainBuf [32]ccore.Node
	chain, ok := nodeCoreChain(root, chainBuf[:0])
	if !ok || len(chain) == 0 {
		return 0, false
	}
	if len(chain) == 1 {
		w.vals = append(w.vals, chain[0])
		w.parents = append(w.parents, 0)
		w.kids = append(w.kids, coreKidSpan{})
		return 1, true
	}
	w.vals = append(w.vals, chain[0])
	w.parents = append(w.parents, 0)
	w.kids = append(w.kids, coreKidSpan{})
	cur := coreFactID(1)
	for step := 0; step < len(chain)-1; step++ {
		w.EnterNode(cur)
		ord := int(chain[step+1].Ordinal)
		next := w.NodeChild(cur, ord)
		if next == 0 {
			return 0, false
		}
		nv := w.vals[next]
		if nv.H == 0 || nv.H != chain[step+1].H || nv.Start != chain[step+1].Start {
			return 0, false
		}
		cur = next
	}
	return cur, true
}

func (w *coreFactWalk) nodeVal(id coreFactID) ccore.Node {
	if id == 0 || int(id) >= len(w.vals) {
		return ccore.Node{}
	}
	return w.vals[id]
}

func (w *coreFactWalk) Lang() string { return w.lang.Name }

func (w *coreFactWalk) NodeSymbol(id coreFactID) uint16 {
	if id == 0 || int(id) >= len(w.vals) {
		return 0
	}
	return uint16(w.rd.Symbol(w.vals[id]))
}

func (w *coreFactWalk) NodeParent(id coreFactID) coreFactID {
	if id == 0 || int(id) >= len(w.parents) {
		return 0
	}
	return w.parents[id]
}

func (w *coreFactWalk) NodeChildCount(id coreFactID) int {
	if id == 0 || int(id) >= len(w.vals) {
		return 0
	}
	return int(w.rd.ChildCount(w.vals[id]))
}

func (w *coreFactWalk) appendChildren(id coreFactID) (int, int) {
	start := len(w.vals)
	w.vals = w.rd.Children(w.vals[id], w.vals)
	count := len(w.vals) - start
	if count == 0 {
		return start, 0
	}
	need := len(w.vals)
	if cap(w.parents) < need {
		newCap := cap(w.parents) * 2
		if newCap < need {
			newCap = need
		}
		grown := make([]coreFactID, len(w.parents), newCap)
		copy(grown, w.parents)
		w.parents = grown
	}
	w.parents = w.parents[:need]
	if cap(w.kids) < need {
		newCap := cap(w.kids) * 2
		if newCap < need {
			newCap = need
		}
		grown := make([]coreKidSpan, len(w.kids), newCap)
		copy(grown, w.kids)
		w.kids = grown
	}
	w.kids = w.kids[:need]
	for i := start; i < need; i++ {
		w.parents[i] = id
		w.kids[i] = coreKidSpan{}
	}
	return start, count
}

func (w *coreFactWalk) childrenRange(id coreFactID) (int, int) {
	if id == 0 || int(id) >= len(w.vals) {
		return 0, 0
	}
	if span := w.kids[id]; span.count > 0 {
		start, count := int(span.start), int(span.count)
		if start+count <= len(w.vals) && w.parents[start] == id && w.parents[start+count-1] == id {
			return start, count
		}
	}
	start, count := w.appendChildren(id)
	if count > 0 {
		w.kids[id] = coreKidSpan{start: uint32(start), count: uint32(count)}
	}
	return start, count
}

func (w *coreFactWalk) NodeChild(id coreFactID, i int) coreFactID {
	if id == 0 || i < 0 {
		return 0
	}
	start, count := w.childrenRange(id)
	if i >= count {
		return 0
	}
	return coreFactID(start + i)
}

func (w *coreFactWalk) NodeField(id coreFactID, i int) uint16 {
	if id == 0 || i < 0 {
		return 0
	}
	start, count := w.childrenRange(id)
	if i >= count {
		return 0
	}
	return w.vals[start+i].Field
}

func (w *coreFactWalk) NodeMissing(id coreFactID) bool {
	return id != 0 && int(id) < len(w.vals) && w.rd.Missing(w.vals[id])
}

func (w *coreFactWalk) NodeNamed(id coreFactID) bool {
	return id != 0 && int(id) < len(w.vals) && w.rd.Named(w.vals[id])
}

func (w *coreFactWalk) NodeText(id coreFactID, source []byte) string {
	if id == 0 || int(id) >= len(w.vals) {
		return ""
	}
	return coreNodeText(w.rd, w.vals[id], source)
}

func (w *coreFactWalk) NodeTypeName(id coreFactID) string {
	if id == 0 || int(id) >= len(w.vals) {
		return ""
	}
	return coreNodeType(w.rd, w.vals[id], w.lang)
}

func (w *coreFactWalk) NodeStartByte(id coreFactID) uint32 {
	if id == 0 || int(id) >= len(w.vals) {
		return 0
	}
	return w.rd.StartByte(w.vals[id])
}

func (w *coreFactWalk) NodeEndByte(id coreFactID) uint32 {
	if id == 0 || int(id) >= len(w.vals) {
		return 0
	}
	return w.rd.EndByte(w.vals[id])
}

func (w *coreFactWalk) EnterNode(id coreFactID) {
	_ = id
	w.stack = append(w.stack, len(w.vals))
}

func (w *coreFactWalk) LeaveNode() {
	topIdx := len(w.stack) - 1
	if topIdx < 0 {
		return
	}
	mark := w.stack[topIdx]
	w.stack = w.stack[:topIdx]
	if mark < len(w.vals) {
		w.vals = w.vals[:mark]
		w.parents = w.parents[:mark]
		w.kids = w.kids[:mark]
	}
}

func (p *FactProgram) instructionCore(rd ccore.NodeReader, n ccore.Node) factInstruction {
	if n.Null() {
		return 0
	}
	symbol := int(rd.Symbol(n))
	if symbol >= len(p.code) {
		return 0
	}
	return p.code[symbol]
}

func (p *FactProgram) extractCoreNode(rd ccore.NodeReader, root ccore.Node, source []byte, importsActive bool, facts *FactSet) {
	if root.Null() {
		return
	}
	onlyImports := p.kinds&^FactImports == 0
	suppressDepth := -1
	rd.WalkVisible(root, func(n ccore.Node, depth int) bool {
		if suppressDepth >= 0 && depth <= suppressDepth {
			suppressDepth = -1
		}
		instruction := p.instructionCore(rd, n)
		if instruction == 0 {
			return true
		}
		defKind := factDefinitionKind(instruction & factDefinitionKindMask)
		if defKind != factDefinitionNone {
			if span, ok := p.definitionSpanCore(rd, n, defKind, source); ok {
				if p.kinds&FactDefinitions != 0 {
					facts.Definitions = append(facts.Definitions, span)
				}
				if instruction&factOpHeritage != 0 {
					appendHeritageForCoreNodeWithSpan(span, rd, n, p.language, source, &facts.Heritage)
				}
			}
		}
		if instruction&factOpConstructor != 0 {
			facts.Calls = append(facts.Calls, constructorRefCore(rd, n, p.language, source))
		}
		if instruction&factOpCall != 0 {
			if ref, ok := p.callRefCore(rd, n, source); ok {
				facts.Calls = append(facts.Calls, ref)
			}
		}
		if importsActive && suppressDepth < 0 && instruction&factOpImport != 0 {
			if !p.extractImportCoreNode(rd, n, source, &facts.Imports) {
				if onlyImports {
					return false
				}
				suppressDepth = depth
			}
		}
		return true
	})
}

func (p *FactProgram) definitionSpanCore(rd ccore.NodeReader, n ccore.Node, kind factDefinitionKind, source []byte) (DefinitionSpan, bool) {
	nameNode, ok := factChildByFieldCore(rd, n, p.fields.definitionName)
	if !ok {
		nameNode, ok = p.firstDescendantWithRoleCore(rd, n, factRoleDefinitionName)
	}
	if !ok {
		return DefinitionSpan{}, false
	}
	name := strings.TrimSpace(coreNodeText(rd, nameNode, source))
	if name == "" {
		return DefinitionSpan{}, false
	}
	return DefinitionSpan{
		Lang:          p.language.Name,
		Kind:          kind.String(),
		Name:          name,
		NodeType:      coreNodeType(rd, n, p.language),
		StartByte:     rd.StartByte(n),
		EndByte:       rd.EndByte(n),
		NameStartByte: rd.StartByte(nameNode),
		NameEndByte:   rd.EndByte(nameNode),
	}, true
}

func (p *FactProgram) callRefCore(rd ccore.NodeReader, n ccore.Node, source []byte) (CallRef, bool) {
	if p.language.Name == "go" && coreNodeType(rd, n, p.language) != "call_expression" {
		return callRefForCoreNode(rd, n, p.language, source)
	}
	target, ok := factChildByAnyFieldCore(rd, n, p.fields.callTarget[:])
	if !ok && rd.ChildCount(n) > 0 {
		var kidBuf [16]ccore.Node
		for _, child := range rd.Children(n, kidBuf[:0]) {
			if p.instructionCore(rd, child)&factRoleCallTargetSkip != 0 {
				continue
			}
			target = child
			ok = true
			break
		}
	}
	if !ok {
		target = ccore.Node{}
	}
	if p.language.Name == "go" && !target.Null() && coreNodeType(rd, target, p.language) == "index_expression" {
		target, _ = coreChildByFieldName(rd, target, "operand", p.language)
	}
	name, receiver, nameStart, nameEnd := p.expressionNameCore(rd, target, source)
	if name == "" {
		return CallRef{}, false
	}
	return CallRef{
		Lang:          p.language.Name,
		Kind:          "call",
		Name:          name,
		Receiver:      receiver,
		NodeType:      coreNodeType(rd, n, p.language),
		StartByte:     rd.StartByte(n),
		EndByte:       rd.EndByte(n),
		NameStartByte: nameStart,
		NameEndByte:   nameEnd,
	}, true
}

func (p *FactProgram) expressionNameCore(rd ccore.NodeReader, n ccore.Node, source []byte) (name, receiver string, nameStart, nameEnd uint32) {
	if n.Null() {
		return "", "", 0, 0
	}
	nameNode, ok := factChildByAnyFieldCore(rd, n, p.fields.expressionName[:])
	if !ok {
		nameNode, ok = p.lastDescendantWithRoleCore(rd, n, factRoleCallName)
	}
	if ok {
		name = strings.TrimSpace(coreNodeText(rd, nameNode, source))
		nameStart = rd.StartByte(nameNode)
		nameEnd = rd.EndByte(nameNode)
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
	if index := strings.LastIndex(text, name); index >= 0 {
		nameStart = rd.StartByte(n) + uint32(index)
		nameEnd = nameStart + uint32(len(name))
		receiver = strings.TrimRight(strings.TrimSpace(text[:index]), ".")
	}
	return name, receiver, nameStart, nameEnd
}

func factChildByAnyFieldCore(rd ccore.NodeReader, n ccore.Node, fields []FieldID) (ccore.Node, bool) {
	if n.Null() || rd.ChildCount(n) == 0 {
		return ccore.Node{}, false
	}
	var kidBuf [16]ccore.Node
	kids := rd.Children(n, kidBuf[:0])
	for _, field := range fields {
		if field == 0 {
			continue
		}
		for _, child := range kids {
			if FieldID(child.Field) == field {
				return child, true
			}
		}
	}
	return ccore.Node{}, false
}

func factChildByFieldCore(rd ccore.NodeReader, n ccore.Node, field FieldID) (ccore.Node, bool) {
	if n.Null() || field == 0 || rd.ChildCount(n) == 0 {
		return ccore.Node{}, false
	}
	var kidBuf [16]ccore.Node
	for _, child := range rd.Children(n, kidBuf[:0]) {
		if FieldID(child.Field) == field {
			return child, true
		}
	}
	return ccore.Node{}, false
}

func (p *FactProgram) firstDescendantWithRoleCore(rd ccore.NodeReader, n ccore.Node, role factInstruction) (ccore.Node, bool) {
	if n.Null() {
		return ccore.Node{}, false
	}
	var found ccore.Node
	foundOK := false
	rd.WalkVisible(n, func(cur ccore.Node, _ int) bool {
		if foundOK {
			return false
		}
		if p.instructionCore(rd, cur)&role != 0 {
			found = cur
			foundOK = true
			return false
		}
		return true
	})
	return found, foundOK
}

func (p *FactProgram) lastDescendantWithRoleCore(rd ccore.NodeReader, n ccore.Node, role factInstruction) (ccore.Node, bool) {
	if n.Null() {
		return ccore.Node{}, false
	}
	var found ccore.Node
	foundOK := false
	rd.WalkVisible(n, func(cur ccore.Node, _ int) bool {
		if p.instructionCore(rd, cur)&role != 0 {
			found = cur
			foundOK = true
		}
		return true
	})
	return found, foundOK
}

func (p *FactProgram) extractImportCoreNode(rd ccore.NodeReader, n ccore.Node, source []byte, refs *[]ImportRef) bool {
	switch p.importer {
	case factImporterGo:
		return extractGoImportCoreNode(rd, n, p.language, source, refs)
	case factImporterJava:
		return extractJavaImportCoreNode(rd, n, p.language, source, refs)
	case factImporterPython:
		return extractPythonImportCoreNode(rd, n, p.language, source, refs)
	case factImporterStarlark:
		return extractStarlarkImportCoreNode(rd, n, p.language, source, refs)
	default:
		return true
	}
}

func (p *FactProgram) acceptArgumentCall(n *Node, source []byte) bool {
	if !isCallNode(p.language.Name, n.Type(p.language)) {
		return false
	}
	_, ok := p.callRef(n, source)
	return ok
}

func (p *FactProgram) acceptArgumentCallCore(rd ccore.NodeReader, n ccore.Node, source []byte) bool {
	if !isCallNode(p.language.Name, coreNodeType(rd, n, p.language)) {
		return false
	}
	_, ok := p.callRefCore(rd, n, source)
	return ok
}
