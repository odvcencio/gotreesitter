// Package declarationfacts compiles grammar-owned declaration rules and projects
// their facts without depending on the parser or its public facade.
package declarationfacts

// Rule describes a declaration using direct name fields and exact parent paths.
// Ancestors lists parents nearest first; the last is the optional container.
// ContainerTypeField must link the container to the preceding ancestor.
// TypeField/TypeNodeType optionally constrain the node's direct type child.
// The first applicable rule wins; missing grammar data fails closed.
type Rule struct {
	NodeType, Kind, NameField, NameNodeType                       string
	Ancestors                                                     []string
	TypeField, TypeNodeType, Shape                                string
	ContainerNameField, ContainerNameNodeType, ContainerTypeField string
	// BaseName selects an embedded type through TypeNames; BaseNameField is
	// empty for a node with one named child. A non-empty BaseNameField emits one
	// fact for every direct child in that field. ExcludeNames filters bare constraint terms.
	BaseName      bool
	BaseNameField string
	Embedded      bool
	ExcludeNames  []string
	TypeNames     []TypeNameRule
	// ContainerPath replaces fixed container ownership with recursive exact paths.
	ContainerPath []ContainerRule
	// ParentChildField and ParentChildNodeType, set together, require the direct
	// parent to have a direct child in that field with that node type. They
	// separate declarations that share a parent node type, such as a keyword token.
	ParentChildField, ParentChildNodeType string
	// NameSelf makes the matched node its own name; NameNodeType must equal
	// NodeType and NameField stays empty. Its name range is the node range.
	NameSelf bool
	// NameWrappers holds binding patterns; only names reached through these wrappers emit facts.
	NameWrappers []string
	// AnnotationField and AnnotationWrapper select an optional type annotation
	// on a NameField declaration. Set both together. The wrapper's single
	// named child supplies the type range.
	// Unlike TypeField and TypeNodeType, this does not filter declarations.
	AnnotationField, AnnotationWrapper string
	// NamePaths selects specific binding fields or additional name leaves inside
	// patterns. NamePaths requires NameField and excludes NameSelf and BaseName.
	NamePaths []TypeNameRule
	// AllowAnonymousContainer keeps the last ancestor's range with an empty
	// container name when no named ContainerPath matches.
	AllowAnonymousContainer bool
}

// Fact describes one declared name. Equal construct ranges mean siblings;
// each name retains its own name range. Metadata is zero when not applicable.
type Fact struct {
	Lang, Kind, Name, NodeType                     string
	StartByte, EndByte, NameStartByte, NameEndByte uint32
	Shape                                          string `json:",omitempty"`
	Container                                      string `json:",omitempty"`
	ContainerStartByte                             uint32 `json:",omitempty"`
	ContainerEndByte                               uint32 `json:",omitempty"`
	Embedded                                       bool   `json:",omitempty"`
	Type                                           string `json:",omitempty"`
	TypeStartByte                                  uint32 `json:",omitempty"`
	TypeEndByte                                    uint32 `json:",omitempty"`
}

// Grammar resolves the symbol and field data needed to compile rules.
type Grammar struct {
	Names  []string
	Symbol func(string) (uint16, bool)
	Field  func(string) (uint16, bool)
}

// NodeReader is the compile-time-specialized reader seam used by fact
// extractors. Passing the reader per extraction call keeps compiled programs
// immutable and safe for concurrent use across independent trees.
type NodeReader[N comparable] interface {
	Lang() string
	NodeSymbol(N) uint16
	NodeParent(N) N
	NodeChildCount(N) int
	NodeChild(N, int) N
	NodeField(N, int) uint16
	NodeMissing(N) bool
	NodeNamed(N) bool
	NodeText(N, []byte) string
	NodeTypeName(N) string
	NodeStartByte(N) uint32
	NodeEndByte(N) uint32
	EnterNode(N)
	LeaveNode()
}

// Reader adapts the parser's node representation without materializing wrappers.
type Reader[N comparable] struct {
	Language           string
	Symbol             func(N) uint16
	Parent             func(N) N
	ChildCount         func(N) int
	Child              func(N, int) N
	Field              func(N, int) uint16
	Missing            func(N) bool
	Named              func(N) bool
	Text               func(N, []byte) string
	NodeType           func(N) string
	StartByte, EndByte func(N) uint32
}

func (r Reader[N]) Lang() string                  { return r.Language }
func (r Reader[N]) NodeSymbol(n N) uint16         { return r.Symbol(n) }
func (r Reader[N]) NodeParent(n N) N              { return r.Parent(n) }
func (r Reader[N]) NodeChildCount(n N) int        { return r.ChildCount(n) }
func (r Reader[N]) NodeChild(n N, i int) N        { return r.Child(n, i) }
func (r Reader[N]) NodeField(n N, i int) uint16   { return r.Field(n, i) }
func (r Reader[N]) NodeMissing(n N) bool          { return r.Missing(n) }
func (r Reader[N]) NodeNamed(n N) bool            { return r.Named(n) }
func (r Reader[N]) NodeText(n N, s []byte) string { return r.Text(n, s) }
func (r Reader[N]) NodeTypeName(n N) string       { return r.NodeType(n) }
func (r Reader[N]) NodeStartByte(n N) uint32      { return r.StartByte(n) }
func (r Reader[N]) NodeEndByte(n N) uint32        { return r.EndByte(n) }
func (r Reader[N]) EnterNode(N)                   {}
func (r Reader[N]) LeaveNode()                    {}

type compiledRule struct {
	kind, shape                            string
	nameField                              uint16
	nameType                               SymbolSet
	ancestors                              []SymbolSet
	typeField                              uint16
	typeNode                               SymbolSet
	annotationField                        uint16
	annotationWrapper                      SymbolSet
	containerNameField, containerTypeField uint16
	containerNameType                      SymbolSet
	baseName                               bool
	baseNameField                          uint16
	embedded                               bool
	excludeNames                           []string
	parentField                            uint16
	parentTypes                            SymbolSet
	wrappers                               SymbolSet
	namePaths                              map[uint16]compiledName
	allowAnonymousContainer                bool
	nameSelf                               bool
}

// Program holds immutable compiled rules. Concurrent extractions need separate
// destination slices and per-call readers. Compile returns nil when no rule can be resolved.
type Program struct {
	rules map[uint16][]compiledRule
	names map[uint16][]*Names
}

// Compile resolves grammar data once and owns all retained ancestor storage.
// A rule whose node type, field name or other node type does not resolve in
// grammar is dropped without an error, so a grammar that lacks a name gets no
// facts from that rule. Compile returns nil when no rule resolves.
func Compile(grammar Grammar, rules []Rule) *Program {
	var program *Program
	for _, rule := range rules {
		compiled, ok := compileRule(grammar, rule)
		names, validNames := CompileNames(grammar, rule.TypeNames, rule.ContainerPath)
		ok = ok && validNames
		if !ok {
			continue
		}
		set, _ := ResolveSymbols(grammar, rule.NodeType)
		for symbol := range set {
			if program == nil {
				program = &Program{rules: make(map[uint16][]compiledRule), names: make(map[uint16][]*Names)}
			}
			program.rules[uint16(symbol)] = append(program.rules[uint16(symbol)], compiled)
			program.names[uint16(symbol)] = append(program.names[uint16(symbol)], names)
		}
	}
	return program
}

func compileRule(grammar Grammar, rule Rule) (compiledRule, bool) {
	var compiled compiledRule
	if rule.Kind == "" || rule.NodeType == "" || (!rule.BaseName && ((rule.NameField == "" && !rule.NameSelf) || rule.NameNodeType == "")) {
		return compiled, false
	}
	if rule.NameSelf && (rule.NameNodeType != rule.NodeType || rule.NameField != "" || rule.BaseName) {
		return compiled, false
	}
	compiled.nameSelf = rule.NameSelf
	if rule.AllowAnonymousContainer && (len(rule.ContainerPath) == 0 || len(rule.Ancestors) == 0) {
		return compiled, false
	}
	compiled.allowAnonymousContainer = rule.AllowAnonymousContainer
	if rule.ParentChildField != "" || rule.ParentChildNodeType != "" {
		var ok bool
		if compiled.parentField, ok = grammar.Field(rule.ParentChildField); !ok {
			return compiled, false
		}
		if compiled.parentTypes, ok = ResolveSymbols(grammar, rule.ParentChildNodeType); !ok {
			return compiled, false
		}
	}
	if _, ok := grammar.Symbol(rule.NodeType); !ok {
		return compiled, false
	}
	var ok bool
	compiled.kind, compiled.shape = rule.Kind, rule.Shape
	if rule.Kind != "type" {
		compiled.shape = ""
	}
	if rule.NameField != "" {
		if compiled.nameField, ok = grammar.Field(rule.NameField); !ok {
			return compiled, false
		}
	}
	if rule.NameNodeType != "" {
		if compiled.nameType, ok = ResolveSymbols(grammar, rule.NameNodeType); !ok {
			return compiled, false
		}
	}
	compiled.baseName, compiled.embedded = rule.BaseName, rule.Embedded
	compiled.excludeNames = append([]string(nil), rule.ExcludeNames...)
	if rule.BaseNameField != "" {
		if compiled.baseNameField, ok = grammar.Field(rule.BaseNameField); !ok {
			return compiled, false
		}
	}
	if compiled.wrappers, ok = ResolveSymbolSet(grammar, rule.NameWrappers...); !ok {
		return compiled, false
	}
	if len(rule.NamePaths) != 0 {
		if rule.NameSelf || rule.BaseName {
			return compiled, false
		}
		paths, valid := CompileNames(grammar, rule.NamePaths, nil)
		if !valid {
			return compiled, false
		}
		compiled.namePaths = paths.types
	}
	for _, ancestor := range rule.Ancestors {
		symbol, ok := ResolveSymbols(grammar, ancestor)
		if !ok {
			return compiled, false
		}
		compiled.ancestors = append(compiled.ancestors, symbol)
	}
	if rule.AnnotationField != "" || rule.AnnotationWrapper != "" {
		if rule.NameSelf || rule.BaseName || rule.AnnotationField == "" || rule.AnnotationWrapper == "" {
			return compiled, false
		}
		if compiled.annotationField, ok = grammar.Field(rule.AnnotationField); !ok {
			return compiled, false
		}
		if compiled.annotationWrapper, ok = ResolveSymbols(grammar, rule.AnnotationWrapper); !ok {
			return compiled, false
		}
	}
	if rule.TypeField != "" || rule.TypeNodeType != "" {
		if compiled.typeField, ok = grammar.Field(rule.TypeField); !ok {
			return compiled, false
		}
		if compiled.typeNode, ok = ResolveSymbols(grammar, rule.TypeNodeType); !ok {
			return compiled, false
		}
	}
	if rule.ContainerNameField != "" || rule.ContainerNameNodeType != "" || rule.ContainerTypeField != "" {
		if len(compiled.ancestors) < 2 {
			return compiled, false
		}
		if compiled.containerNameField, ok = grammar.Field(rule.ContainerNameField); !ok {
			return compiled, false
		}
		if compiled.containerNameType, ok = ResolveSymbols(grammar, rule.ContainerNameNodeType); !ok {
			return compiled, false
		}
		if compiled.containerTypeField, ok = grammar.Field(rule.ContainerTypeField); !ok {
			return compiled, false
		}
	}
	return compiled, true
}

// Extract appends facts in source-tree order using r for this extraction.
// A nil program, zero root, or nil destination does nothing.
func Extract[N comparable, R NodeReader[N]](p *Program, r R, root N, source []byte, dst *[]Fact) {
	var zero N
	if p == nil || root == zero || dst == nil {
		return
	}
	walk(p, r, root, source, dst)
}

func walk[N comparable, R NodeReader[N]](p *Program, r R, n N, source []byte, dst *[]Fact) {
	var zero N
	if n == zero {
		return
	}
	r.EnterNode(n)
	appendFacts(p, r, n, source, dst)
	for i, count := 0, r.NodeChildCount(n); i < count; i++ {
		walk(p, r, r.NodeChild(n, i), source, dst)
	}
	r.LeaveNode()
}

func childByField[N comparable, R NodeReader[N]](r R, n N, field uint16) N {
	for i, count := 0, r.NodeChildCount(n); i < count; i++ {
		if r.NodeField(n, i) == field {
			return r.NodeChild(n, i)
		}
	}
	var zero N
	return zero
}

func appendFacts[N comparable, R NodeReader[N]](p *Program, r R, n N, source []byte, dst *[]Fact) {
	var zero N
	sym := r.NodeSymbol(n)
	for index, rule := range p.rules[sym] {
		if rule.typeField != 0 {
			typ := childByField(r, n, rule.typeField)
			if typ == zero || !rule.typeNode[r.NodeSymbol(typ)] {
				continue
			}
		}
		ancestor, child := n, n
		matches := true
		for _, symbol := range rule.ancestors {
			child, ancestor = ancestor, r.NodeParent(ancestor)
			if ancestor == zero || !HasSymbol(symbol, r.NodeSymbol(ancestor)) {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		if rule.parentField != 0 && !HasFieldChild(r, r.NodeParent(n), rule.parentField, rule.parentTypes) {
			continue
		}
		names := p.names[sym][index]
		var containers []Container[N]
		if len(names.containers) > 0 {
			containers = Containers(names, r, ancestor, source)
			if len(containers) == 0 {
				if !rule.allowAnonymousContainer {
					continue
				}
				containers = []Container[N]{{Node: ancestor}}
			}
		}
		var containerName string
		if rule.containerNameField != 0 {
			// A named ancestor must declare this exact body, not an anonymous body
			// nested inside it. Never infer ownership from the nearest name alone.
			if childByField(r, ancestor, rule.containerTypeField) != child {
				continue
			}
			name := singleName(r, ancestor, rule.containerNameField, rule.containerNameType)
			if name == zero {
				continue
			}
			containerName = r.NodeText(name, source)
			if containerName == "" || containerName == "_" {
				continue
			}
		}
		if rule.baseName {
			// Named fields must never also become embeddings.
			if rule.nameField != 0 && childByField(r, n, rule.nameField) != zero {
				continue
			}
			emitted := false
			typ := SingleChild(r, n)
			for i, count := 0, r.NodeChildCount(n); ; i++ {
				if rule.baseNameField != 0 {
					for i < count && r.NodeField(n, i) != rule.baseNameField {
						i++
					}
					if i >= count {
						break
					}
					typ = r.NodeChild(n, i)
				}
				if appendBase(r, n, typ, rule, names, containerName, ancestor, containers, source, dst) {
					emitted = true
				}
				if rule.baseNameField == 0 {
					break
				}
			}
			if emitted {
				return
			}
			continue
		}
		if rule.nameSelf {
			name := r.NodeText(n, source)
			if r.NodeMissing(n) || name == "" || name == "_" {
				continue
			}
			fact := Fact{Lang: r.Lang(), Kind: rule.kind, Name: name, NodeType: r.NodeTypeName(n), StartByte: r.NodeStartByte(n), EndByte: r.NodeEndByte(n),
				NameStartByte: r.NodeStartByte(n), NameEndByte: r.NodeEndByte(n), Shape: rule.shape, Container: containerName}
			if containerName != "" {
				fact.ContainerStartByte, fact.ContainerEndByte = r.NodeStartByte(ancestor), r.NodeEndByte(ancestor)
			}
			appendContainers(r, fact, containers, dst)
			return
		}
		before := len(*dst)
		for i, count := 0, r.NodeChildCount(n); i < count; i++ {
			if r.NodeField(n, i) == rule.nameField {
				appendName(r, &rule, r.NodeChild(n, i), n, ancestor, true, containerName, containers, source, dst)
			}
		}
		if len(*dst) > before {
			return
		}
	}
}

// appendBase emits one embedding for typ and reports whether it did.
func appendBase[N comparable, R NodeReader[N]](r R, n, typ N, rule compiledRule, names *Names, containerName string, ancestor N, containers []Container[N], source []byte, dst *[]Fact) bool {
	var zero N
	nameNode := Base(names, r, typ)
	if nameNode == zero {
		return false
	}
	name := r.NodeText(nameNode, source)
	excluded := name == "" || name == "_"
	// A qualified identifier is a named reference, even when its base
	// spelling matches a predeclared constraint term.
	if nameNode == typ {
		for _, term := range rule.excludeNames {
			if name == term {
				excluded = true
			}
		}
	}
	if excluded {
		return false
	}
	f := Fact{Lang: r.Lang(), Kind: rule.kind, Name: name, NodeType: r.NodeTypeName(n), StartByte: r.NodeStartByte(n), EndByte: r.NodeEndByte(n), NameStartByte: r.NodeStartByte(nameNode), NameEndByte: r.NodeEndByte(nameNode), Embedded: rule.embedded, Container: containerName}
	if containerName != "" {
		f.ContainerStartByte, f.ContainerEndByte = r.NodeStartByte(ancestor), r.NodeEndByte(ancestor)
	}
	appendContainers(r, f, containers, dst)
	return true
}

// appendName emits one fact for a name node, or one per binding inside a
// wrapper node. Nodes of other types and underscore names produce nothing.
func appendName[N comparable, R NodeReader[N]](r R, rule *compiledRule, nameNode, n, ancestor N, direct bool, containerName string, containers []Container[N], source []byte, dst *[]Fact) {
	var zero N
	if nameNode == zero || r.NodeMissing(nameNode) {
		return
	}
	if rule.wrappers[r.NodeSymbol(nameNode)] {
		r.EnterNode(nameNode)
		for i, count := 0, r.NodeChildCount(nameNode); i < count; i++ {
			appendName(r, rule, r.NodeChild(nameNode, i), n, ancestor, false, containerName, containers, source, dst)
		}
		r.LeaveNode()
		return
	}
	path, selected := rule.namePaths[r.NodeSymbol(nameNode)]
	if selected && !path.leaf {
		r.EnterNode(nameNode)
		var child N
		if path.field != 0 {
			child = ChildByField(r, nameNode, path.field)
		} else {
			child = SingleChild(r, nameNode)
		}
		appendName(r, rule, child, n, ancestor, false, containerName, containers, source, dst)
		r.LeaveNode()
		return
	}
	if !path.leaf && !rule.nameType[r.NodeSymbol(nameNode)] {
		return
	}
	name := r.NodeText(nameNode, source)
	if name == "" || name == "_" {
		return
	}
	fact := Fact{
		Lang: r.Lang(), Kind: rule.kind, Name: name, NodeType: r.NodeTypeName(n),
		StartByte: r.NodeStartByte(n), EndByte: r.NodeEndByte(n),
		NameStartByte: r.NodeStartByte(nameNode), NameEndByte: r.NodeEndByte(nameNode),
		Shape: rule.shape, Container: containerName,
	}
	// An annotation on a pattern describes the whole pattern, not each binding.
	if direct && rule.annotationField != 0 {
		wrapper := singleName(r, n, rule.annotationField, rule.annotationWrapper)
		if typ := SingleChild(r, wrapper); typ != zero {
			fact.Type = r.NodeText(typ, source)
			fact.TypeStartByte, fact.TypeEndByte = r.NodeStartByte(typ), r.NodeEndByte(typ)
		}
	}
	if containerName != "" {
		fact.ContainerStartByte, fact.ContainerEndByte = r.NodeStartByte(ancestor), r.NodeEndByte(ancestor)
	}
	appendContainers(r, fact, containers, dst)
}

func singleName[N comparable, R NodeReader[N]](r R, n N, field uint16, nodeType SymbolSet) N {
	var zero, name N
	for i, count := 0, r.NodeChildCount(n); i < count; i++ {
		if r.NodeField(n, i) != field {
			continue
		}
		candidate := r.NodeChild(n, i)
		if candidate == zero || !nodeType[r.NodeSymbol(candidate)] || r.NodeMissing(candidate) || name != zero {
			return zero
		}
		name = candidate
	}
	return name
}

func appendContainers[N comparable, R NodeReader[N]](r R, f Fact, containers []Container[N], dst *[]Fact) {
	if len(containers) == 0 {
		*dst = append(*dst, f)
		return
	}
	for _, c := range containers {
		f.Container = c.Name
		f.ContainerStartByte = r.NodeStartByte(c.Node)
		f.ContainerEndByte = r.NodeEndByte(c.Node)
		*dst = append(*dst, f)
	}
}

// ValidRule reports whether all of a rule's grammar references resolve.
func ValidRule(g Grammar, rule Rule) bool {
	_, ok := compileRule(g, rule)
	_, namesOK := CompileNames(g, rule.TypeNames, rule.ContainerPath)
	return ok && namesOK
}
