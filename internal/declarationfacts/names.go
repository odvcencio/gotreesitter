package declarationfacts

// TypeNameRule selects a base identifier through a grammar-owned type path.
// Leaf returns this node. Field follows one direct field; an empty Field on
// a non-leaf follows exactly one named child (excluding comments).
type TypeNameRule struct {
	NodeType, Field string
	Leaf            bool
}

// ContainerRule names the direct owner of a type body. Ancestors restrict its
// scope. ParentPath lists the exact path from a nested owner to its parent body.
// An empty ParentPath starts a container; otherwise names extend its dotted path.
// BodyWrappers allows exact type wrappers between body and owner.
type ContainerRule struct {
	NodeType, NameField, NameNodeType, TypeField string
	Ancestors, ParentPath                        []string
	BodyWrappers                                 []TypeNameRule
	// Self makes the node passed to Containers the owner itself, rather than a
	// body owned by it. TypeField is then optional and unused.
	Self bool
}

type compiledName struct {
	field uint16
	leaf  bool
}
type compiledContainer struct {
	nameField, typeField  uint16
	node, nameType        SymbolSet
	ancestors, parentPath []SymbolSet
	wrappers              map[uint16]compiledName
	self                  bool
}

// Names holds compiled base-name and container paths shared by fact projections.
// It is immutable and safe for concurrent use with per-call readers.
type Names struct {
	types      map[uint16]compiledName
	containers []compiledContainer
}

// CompileNames validates every referenced symbol and field, copying all paths.
func CompileNames(g Grammar, types []TypeNameRule, containers []ContainerRule) (*Names, bool) {
	p := &Names{types: make(map[uint16]compiledName)}
	for _, rule := range types {
		set, ok := ResolveSymbols(g, rule.NodeType)
		if !ok {
			return nil, false
		}
		var f uint16
		if rule.Field != "" {
			var ok bool
			f, ok = g.Field(rule.Field)
			if !ok {
				return nil, false
			}
		}
		for symbol := range set {
			p.types[symbol] = compiledName{f, rule.Leaf}
		}
	}
	for _, rule := range containers {
		var c compiledContainer
		var ok bool
		if c.node, ok = ResolveSymbols(g, rule.NodeType); !ok {
			return nil, false
		}
		if c.nameField, ok = g.Field(rule.NameField); !ok {
			return nil, false
		}
		if c.nameType, ok = ResolveSymbols(g, rule.NameNodeType); !ok {
			return nil, false
		}
		if c.typeField, ok = g.Field(rule.TypeField); !ok && !(rule.Self && rule.TypeField == "") {
			return nil, false
		}
		c.self = rule.Self
		for _, path := range []struct {
			names []string
			dst   *[]SymbolSet
		}{{rule.Ancestors, &c.ancestors}, {rule.ParentPath, &c.parentPath}} {
			for _, name := range path.names {
				sym, ok := ResolveSymbols(g, name)
				if !ok {
					return nil, false
				}
				*path.dst = append(*path.dst, sym)
			}
		}
		wrappers, valid := CompileNames(g, rule.BodyWrappers, nil)
		if !valid {
			return nil, false
		}
		c.wrappers = wrappers.types
		p.containers = append(p.containers, c)
	}
	return p, true
}

// ChildByField returns the first direct child with this field.
func ChildByField[N comparable, R NodeReader[N]](r R, n N, field uint16) N {
	var zero N
	if n == zero || field == 0 {
		return zero
	}
	for i, count := 0, r.NodeChildCount(n); i < count; i++ {
		if r.NodeField(n, i) == field {
			return r.NodeChild(n, i)
		}
	}
	return zero
}

// SingleChild returns the sole named, present, non-comment direct child.
func SingleChild[N comparable, R NodeReader[N]](r R, n N) N {
	var zero, result N
	if n == zero {
		return zero
	}
	for i, count := 0, r.NodeChildCount(n); i < count; i++ {
		c := r.NodeChild(n, i)
		if c == zero || !r.NodeNamed(c) || r.NodeTypeName(c) == "comment" {
			continue
		}
		if r.NodeMissing(c) || result != zero {
			return zero
		}
		result = c
	}
	return result
}

// Base selects an identifier through only the compiled grammar paths.
func Base[N comparable, R NodeReader[N]](p *Names, r R, n N) N {
	var zero N
	if p == nil || n == zero || r.NodeMissing(n) {
		return zero
	}
	rule, ok := p.types[r.NodeSymbol(n)]
	if !ok {
		return zero
	}
	if rule.leaf {
		return n
	}
	next := SingleChild(r, n)
	if rule.field != 0 {
		next = ChildByField(r, n, rule.field)
	}
	if next == n {
		return zero
	}
	return Base(p, r, next)
}

// HasType checks a node and its grammar-owned type path for a symbol.
// Wrappers may occur at any depth; traversal stops at a leaf or an unknown type.
func HasType[N comparable, R NodeReader[N]](p *Names, r R, n N, symbol uint16) bool {
	var zero N
	if p == nil || n == zero || r.NodeMissing(n) {
		return false
	}
	if r.NodeSymbol(n) == symbol {
		return true
	}
	rule, ok := p.types[r.NodeSymbol(n)]
	if !ok || rule.leaf {
		return false
	}
	next := SingleChild(r, n)
	if rule.field != 0 {
		next = ChildByField(r, n, rule.field)
	}
	return next != n && HasType(p, r, next, symbol)
}

// Container is a named syntax owner and its range-bearing node.
type Container[N comparable] struct {
	Name string
	Node N
}

// Containers finds exact owners of body and expands grouped names as siblings.
func Containers[N comparable, R NodeReader[N]](p *Names, r R, body N, source []byte) []Container[N] {
	var zero N
	if p == nil || body == zero {
		return nil
	}
	for _, rule := range p.containers {
		wrapped := body
		owner := body
		if !rule.self {
			owner = r.NodeParent(wrapped)
		}
		for owner != zero && !rule.self {
			wrapper, ok := rule.wrappers[r.NodeSymbol(owner)]
			if !ok {
				break
			}
			child := SingleChild(r, owner)
			if wrapper.field != 0 {
				child = ChildByField(r, owner, wrapper.field)
			}
			if child != wrapped {
				break
			}
			wrapped = owner
			owner = r.NodeParent(wrapped)
		}
		if owner == zero {
			continue
		}
		if !HasSymbol(rule.node, r.NodeSymbol(owner)) || (!rule.self && ChildByField(r, owner, rule.typeField) != wrapped) {
			continue
		}
		if !MatchesAncestors(r, owner, rule.ancestors) {
			continue
		}
		var parents []Container[N]
		if len(rule.parentPath) > 0 {
			parent := owner
			for _, sym := range rule.parentPath {
				parent = r.NodeParent(parent)
				if parent == zero || !HasSymbol(sym, r.NodeSymbol(parent)) {
					parent = zero
					break
				}
			}
			if parent == zero {
				continue
			}
			parents = Containers(p, r, parent, source)
			if len(parents) == 0 {
				continue
			}
		}
		var result []Container[N]
		for i, count := 0, r.NodeChildCount(owner); i < count; i++ {
			name := r.NodeChild(owner, i)
			if r.NodeField(owner, i) != rule.nameField || name == zero || !HasSymbol(rule.nameType, r.NodeSymbol(name)) || r.NodeMissing(name) {
				continue
			}
			text := r.NodeText(name, source)
			if text == "" || text == "_" {
				continue
			}
			if len(parents) == 0 {
				result = append(result, Container[N]{text, owner})
			} else {
				for _, parent := range parents {
					result = append(result, Container[N]{parent.Name + "." + text, owner})
				}
			}
		}
		return result
	}
	return nil
}

// SymbolSet includes every grammar symbol for one or more node names.
// Grammar names are not unique: named nodes and anonymous tokens can share them.
type SymbolSet map[uint16]bool

// ResolveSymbols returns all symbols with name, including duplicate names.
// The resolver must accept the name; missing grammar data fails closed.
func ResolveSymbols(g Grammar, name string) (SymbolSet, bool) {
	sym, ok := g.Symbol(name)
	if !ok {
		return nil, false
	}
	set := make(SymbolSet)
	for i, n := range g.Names {
		if n == name {
			set[uint16(i)] = true
		}
	}
	if len(set) == 0 {
		set[sym] = true
	}
	return set, true
}

// ResolveSymbolSet combines node names; empty optional names are skipped.
func ResolveSymbolSet(g Grammar, names ...string) (SymbolSet, bool) {
	var result SymbolSet
	for _, name := range names {
		if name == "" {
			continue
		}
		set, ok := ResolveSymbols(g, name)
		if !ok {
			return nil, false
		}
		if result == nil {
			result = make(SymbolSet)
		}
		for sym := range set {
			result[sym] = true
		}
	}
	return result, true
}

// HasSymbol reports whether set contains symbol.
func HasSymbol(set SymbolSet, symbol uint16) bool { return set[symbol] }

// HasFieldChild reports whether n has a direct child in field whose symbol is
// one of symbols.
func HasFieldChild[N comparable, R NodeReader[N]](r R, n N, field uint16, symbols SymbolSet) bool {
	var zero N
	if n == zero || field == 0 {
		return false
	}
	for i, count := 0, r.NodeChildCount(n); i < count; i++ {
		if r.NodeField(n, i) != field {
			continue
		}
		child := r.NodeChild(n, i)
		if child != zero && !r.NodeMissing(child) && HasSymbol(symbols, r.NodeSymbol(child)) {
			return true
		}
	}
	return false
}

// MatchesAncestors checks an exact parent chain, nearest first.
func MatchesAncestors[N comparable, R NodeReader[N]](r R, n N, path []SymbolSet) bool {
	var zero N
	for _, symbol := range path {
		n = r.NodeParent(n)
		if n == zero || !HasSymbol(symbol, r.NodeSymbol(n)) {
			return false
		}
	}
	return true
}
