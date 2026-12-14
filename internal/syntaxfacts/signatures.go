// Package syntaxfacts projects opt-in signature and argument facts from
// grammar-owned rows. It depends on node readers, rather than the parser.
package syntaxfacts

import "github.com/odvcencio/gotreesitter/internal/declarationfacts"

// ParameterFact preserves one parameter name and its exact source type.
// Unnamed entries have empty Name and zero name ranges. Type excludes the
// variadic ellipsis; the declaration range includes it. Pointer is receivers only.
// A parameter without a written type has empty Type and zero type ranges.
// Optional marks a parameter that the source declares optional with "?"; it is
// not set for defaults.
type ParameterFact struct {
	Name, Type                 string
	NameStartByte, NameEndByte uint32
	TypeStartByte, TypeEndByte uint32
	Variadic, Pointer          bool
	StartByte, EndByte         uint32
	Optional                   bool `json:",omitempty"`
}

// ModifierFact records the spelling and byte range of one explicit modifier.
// NodeType is the grammar node type of the modifier, for example
// "accessibility_modifier" for "public", "protected" and "private", so a
// caller can classify a modifier without comparing text.
type ModifierFact struct {
	Text, NodeType     string
	StartByte, EndByte uint32
}

// SignatureFact describes a declared function or method. Its slices are
// independently allocated for each extraction, including ExtractInto.
type SignatureFact struct {
	Lang, Kind, Name, Container, NodeType          string
	StartByte, EndByte, NameStartByte, NameEndByte uint32
	Receiver, TypeParameters, Parameters, Results  []ParameterFact
	Modifiers                                      []ModifierFact `json:",omitempty"`
}

// ParameterRule describes one direct, possibly grouped parameter declaration.
//
// NameSelf uses the declaration as its name; other name/type selectors must
// be empty. Otherwise NameField selects direct children; an empty field selects
// NameNodeType and NameNodeTypes children. AnonymousPatterns preserve unnamed
// positions. Missing names stay unnamed when a type selector is configured.
// TypeField may be empty; TypeOptional also permits an absent configured field.
// Variadic marks the whole row. VariadicNodeTypes marks selected name wrappers;
// UnwrapVariadic strips their wrapper for the name (rest patterns), otherwise
// the name retains its spelling (Python stars). Optional is for TypeScript "?".
type ParameterRule struct {
	NodeType, NameField, NameNodeType, TypeField string
	Variadic                                     bool
	TypeOptional, Optional                       bool
	VariadicNodeTypes                            []string
	UnwrapVariadic                               bool
	NameSelf                                     bool
	NameNodeTypes                                []string
	AnonymousPatterns                            []string
}

// SignatureRule selects a declaration and its direct signature fields.
// ListNodeTypes distinguish parameter lists from a single unnamed result type.
// TypeNames strip receiver wrappers; ContainerPath names interface owners.
// TypeWrapperNodeTypes lists node types, such as a type annotation, that wrap a
// type: the fact keeps the wrapper's single named child as the type.
// DelegateField and DelegateNodeTypes, set together, read the type parameters,
// parameters and results from the child in DelegateField (for example the
// function value bound by a variable declarator) while the fact still names
// and spans the matched node. SingleParameterField names a field holding one
// bare parameter name instead of a list. ParentChildField and
// ParentChildNodeType, set together, require the direct parent to have a
// direct child in that field with that node type.
// ModifierNodeTypes selects direct children before the declaration name.
// RequireContainer skips a match unless ContainerPath resolves an owner.
// All referenced grammar data must resolve or the entire row is dropped.
type SignatureRule struct {
	NodeType, Kind, NameField, NameNodeType                           string
	ReceiverField, TypeParametersField, ParametersField, ResultsField string
	PointerNodeType                                                   string
	ListNodeTypes, Ancestors                                          []string
	Parameters                                                        []ParameterRule
	TypeNames                                                         []declarationfacts.TypeNameRule
	ContainerPath                                                     []declarationfacts.ContainerRule
	TypeWrapperNodeTypes                                              []string
	DelegateField                                                     string
	DelegateNodeTypes                                                 []string
	SingleParameterField                                              string
	RequireContainer                                                  bool
	ParentChildField, ParentChildNodeType                             string
	ModifierNodeTypes                                                 []string
}

type compiledParameter struct {
	name, typ                                              uint16
	nameTypes, variadicTypes, anonymous                    declarationfacts.SymbolSet
	variadic, typeOptional, optional, self, unwrapVariadic bool
}
type compiledSignature struct {
	kind                                                   string
	name, receiver, types, params, results, pointer        uint16
	nameTypes, lists, wrappers, delegateTypes, parentTypes declarationfacts.SymbolSet
	modifiers                                              declarationfacts.SymbolSet
	parameters                                             map[uint16][]compiledParameter
	ancestors                                              []declarationfacts.SymbolSet
	names                                                  *declarationfacts.Names
	delegate, single, parentField                          uint16
	requireContainer                                       bool
}

// Signatures holds immutable compiled instructions for declarations.
// Concurrent extractions need separate destination slices and per-call readers.
type Signatures struct {
	rules map[uint16][]compiledSignature
}

// compileSignature resolves the node types and field names of rule in g. It
// returns false when the rule has no Kind, no ListNodeTypes or no Parameters,
// or when any node type or field it names does not resolve. The caller drops
// such a rule without an error.
func compileSignature(g declarationfacts.Grammar, rule SignatureRule) (compiledSignature, bool) {
	var c compiledSignature
	var ok bool
	if rule.Kind == "" || len(rule.ListNodeTypes) == 0 || len(rule.Parameters) == 0 {
		return c, false
	}
	if _, ok = g.Symbol(rule.NodeType); !ok {
		return c, false
	}
	c.kind = rule.Kind
	if c.name, ok = g.Field(rule.NameField); !ok {
		return c, false
	}
	if c.nameTypes, ok = declarationfacts.ResolveSymbols(g, rule.NameNodeType); !ok {
		return c, false
	}
	for _, f := range []struct {
		name string
		dst  *uint16
	}{{rule.ReceiverField, &c.receiver}, {rule.TypeParametersField, &c.types}, {rule.ParametersField, &c.params}, {rule.ResultsField, &c.results}} {
		if f.name != "" {
			if *f.dst, ok = g.Field(f.name); !ok {
				return c, false
			}
		}
	}
	if rule.PointerNodeType != "" {
		if c.pointer, ok = g.Symbol(rule.PointerNodeType); !ok {
			return c, false
		}
	}
	if c.lists, ok = declarationfacts.ResolveSymbolSet(g, rule.ListNodeTypes...); !ok {
		return c, false
	}
	if c.modifiers, ok = declarationfacts.ResolveSymbolSet(g, rule.ModifierNodeTypes...); !ok {
		return c, false
	}
	c.parameters = make(map[uint16][]compiledParameter)
	for _, row := range rule.Parameters {
		nodes, valid := declarationfacts.ResolveSymbols(g, row.NodeType)
		if !valid {
			return c, false
		}
		param := compiledParameter{variadic: row.Variadic, typeOptional: row.TypeOptional, optional: row.Optional, self: row.NameSelf, unwrapVariadic: row.UnwrapVariadic}
		if row.NameSelf {
			if row.NameField != "" || row.TypeField != "" || row.NameNodeType != "" || len(row.NameNodeTypes) != 0 || len(row.VariadicNodeTypes) != 0 || len(row.AnonymousPatterns) != 0 || row.UnwrapVariadic {
				return c, false
			}
		} else {
			if row.NameField != "" {
				if param.name, ok = g.Field(row.NameField); !ok {
					return c, false
				}
			}
			if param.nameTypes, ok = declarationfacts.ResolveSymbolSet(g, append([]string{row.NameNodeType}, row.NameNodeTypes...)...); !ok || len(param.nameTypes) == 0 {
				return c, false
			}
			if row.TypeField != "" {
				if param.typ, ok = g.Field(row.TypeField); !ok {
					return c, false
				}
			}
			if param.variadicTypes, ok = declarationfacts.ResolveSymbolSet(g, row.VariadicNodeTypes...); !ok {
				return c, false
			}
			if row.UnwrapVariadic && len(param.variadicTypes) == 0 {
				return c, false
			}
			if param.anonymous, ok = declarationfacts.ResolveSymbolSet(g, row.AnonymousPatterns...); !ok {
				return c, false
			}
		}
		for sym := range nodes {
			c.parameters[sym] = append(c.parameters[sym], param)
		}
	}
	if c.wrappers, ok = declarationfacts.ResolveSymbolSet(g, rule.TypeWrapperNodeTypes...); !ok {
		return c, false
	}
	if rule.DelegateField != "" || len(rule.DelegateNodeTypes) > 0 {
		if len(rule.DelegateNodeTypes) == 0 {
			return c, false
		}
		if c.delegate, ok = g.Field(rule.DelegateField); !ok {
			return c, false
		}
		if c.delegateTypes, ok = declarationfacts.ResolveSymbolSet(g, rule.DelegateNodeTypes...); !ok {
			return c, false
		}
	}
	if rule.SingleParameterField != "" {
		if c.single, ok = g.Field(rule.SingleParameterField); !ok {
			return c, false
		}
	}
	if rule.ParentChildField != "" || rule.ParentChildNodeType != "" {
		if c.parentField, ok = g.Field(rule.ParentChildField); !ok {
			return c, false
		}
		if c.parentTypes, ok = declarationfacts.ResolveSymbols(g, rule.ParentChildNodeType); !ok {
			return c, false
		}
	}
	for _, name := range rule.Ancestors {
		sym, ok := declarationfacts.ResolveSymbols(g, name)
		if !ok {
			return c, false
		}
		c.ancestors = append(c.ancestors, sym)
	}
	c.requireContainer = rule.RequireContainer
	c.names, ok = declarationfacts.CompileNames(g, rule.TypeNames, rule.ContainerPath)
	return c, ok
}

// ValidSignatureRule checks all referenced grammar data.
func ValidSignatureRule(g declarationfacts.Grammar, rule SignatureRule) bool {
	_, ok := compileSignature(g, rule)
	return ok
}

// CompileSignatures resolves and owns rows. It drops a row that does not
// compile (see compileSignature) without an error. An empty valid set returns nil.
func CompileSignatures(g declarationfacts.Grammar, rules []SignatureRule) *Signatures {
	var p *Signatures
	for _, rule := range rules {
		c, ok := compileSignature(g, rule)
		if !ok {
			continue
		}
		if p == nil {
			p = &Signatures{rules: make(map[uint16][]compiledSignature)}
		}
		set, _ := declarationfacts.ResolveSymbols(g, rule.NodeType)
		for sym := range set {
			p.rules[sym] = append(p.rules[sym], c)
		}
	}
	return p
}

// ExtractSignatures appends signatures in source-tree order using r for this call.
func ExtractSignatures[N comparable, R declarationfacts.NodeReader[N]](p *Signatures, r R, root N, source []byte, dst *[]SignatureFact) {
	var zero N
	if p == nil || root == zero || dst == nil {
		return
	}
	walkSignatures(p, r, root, source, dst)
}

func walkSignatures[N comparable, R declarationfacts.NodeReader[N]](p *Signatures, r R, n N, source []byte, dst *[]SignatureFact) {
	var zero N
	if n == zero {
		return
	}
	r.EnterNode(n)
	for _, c := range p.rules[r.NodeSymbol(n)] {
		if !declarationfacts.MatchesAncestors(r, n, c.ancestors) {
			continue
		}
		if c.parentField != 0 && !declarationfacts.HasFieldChild(r, r.NodeParent(n), c.parentField, c.parentTypes) {
			continue
		}
		name := declarationfacts.ChildByField(r, n, c.name)
		if name == zero || !c.nameTypes[r.NodeSymbol(name)] || r.NodeMissing(name) {
			continue
		}
		src := n
		if c.delegate != 0 {
			src = declarationfacts.ChildByField(r, n, c.delegate)
			if src == zero || r.NodeMissing(src) || !c.delegateTypes[r.NodeSymbol(src)] {
				continue
			}
		}
		nameText := r.NodeText(name, source)
		if nameText == "" {
			continue
		}
		f := SignatureFact{Lang: r.Lang(), Kind: c.kind, Name: nameText, NodeType: r.NodeTypeName(n), StartByte: r.NodeStartByte(n), EndByte: r.NodeEndByte(n), NameStartByte: r.NodeStartByte(name), NameEndByte: r.NodeEndByte(name)}
		receiver := declarationfacts.ChildByField(r, src, c.receiver)
		f.Receiver = extractParameters(r, receiver, source, c, true)
		if len(f.Receiver) > 1 {
			continue
		}
		if receiver != zero {
			r.EnterNode(receiver)
			param := declarationfacts.SingleChild(r, receiver)
			var typ N
			if rows := c.parameters[r.NodeSymbol(param)]; len(rows) > 0 {
				typ = declarationfacts.ChildByField(r, param, rows[0].typ)
			}
			base := declarationfacts.Base(c.names, r, typ)
			if base != zero {
				f.Container = r.NodeText(base, source)
			}
			r.LeaveNode()
		} else {
			body := n
			for range c.ancestors {
				body = r.NodeParent(body)
			}
			owners := declarationfacts.Containers(c.names, r, body, source)
			if len(owners) == 0 && c.requireContainer {
				continue
			}
			if len(owners) > 0 {
				f.Container = owners[0].Name
			}
		}
		if len(c.modifiers) != 0 {
			childCount := r.NodeChildCount(n)
			modifierCount := 0
			for i := 0; i < childCount; i++ {
				child := r.NodeChild(n, i)
				if child == name {
					break
				}
				if c.modifiers[r.NodeSymbol(child)] && !r.NodeMissing(child) {
					modifierCount++
				}
			}
			if modifierCount > 0 {
				f.Modifiers = make([]ModifierFact, 0, modifierCount)
				for i := 0; i < childCount; i++ {
					child := r.NodeChild(n, i)
					if child == name {
						break
					}
					if c.modifiers[r.NodeSymbol(child)] && !r.NodeMissing(child) {
						f.Modifiers = append(f.Modifiers, ModifierFact{
							Text:      r.NodeText(child, source),
							NodeType:  r.NodeTypeName(child),
							StartByte: r.NodeStartByte(child), EndByte: r.NodeEndByte(child),
						})
					}
				}
			}
		}
		f.TypeParameters = extractParameters(r, declarationfacts.ChildByField(r, src, c.types), source, c, false)
		f.Parameters = extractParameters(r, declarationfacts.ChildByField(r, src, c.params), source, c, false)
		if bare := declarationfacts.ChildByField(r, src, c.single); bare != zero && !r.NodeMissing(bare) {
			r.EnterNode(bare)
			f.Parameters = extractParameter(r, bare, source, c, false)
			r.LeaveNode()
		}
		f.Results = extractParameters(r, declarationfacts.ChildByField(r, src, c.results), source, c, false)
		*dst = append(*dst, f)
		break
	}
	for i, count := 0, r.NodeChildCount(n); i < count; i++ {
		walkSignatures(p, r, r.NodeChild(n, i), source, dst)
	}
	r.LeaveNode()
}

func extractParameters[N comparable, R declarationfacts.NodeReader[N]](r R, n N, source []byte, c compiledSignature, receiver bool) []ParameterFact {
	var zero N
	if n == zero || r.NodeMissing(n) {
		return nil
	}
	if !c.lists[r.NodeSymbol(n)] {
		if c.wrappers[r.NodeSymbol(n)] {
			r.EnterNode(n)
			inner := declarationfacts.SingleChild(r, n)
			if inner == zero {
				r.LeaveNode()
				return nil
			}
			fact := ParameterFact{Type: r.NodeText(inner, source), TypeStartByte: r.NodeStartByte(inner), TypeEndByte: r.NodeEndByte(inner), StartByte: r.NodeStartByte(inner), EndByte: r.NodeEndByte(inner)}
			r.LeaveNode()
			return []ParameterFact{fact}
		}
		return []ParameterFact{{Type: r.NodeText(n, source), TypeStartByte: r.NodeStartByte(n), TypeEndByte: r.NodeEndByte(n), StartByte: r.NodeStartByte(n), EndByte: r.NodeEndByte(n)}}
	}
	r.EnterNode(n)
	var facts []ParameterFact
	for i, count := 0, r.NodeChildCount(n); i < count; i++ {
		decl := r.NodeChild(n, i)
		if decl != zero && !r.NodeMissing(decl) {
			r.EnterNode(decl)
			facts = append(facts, extractParameter(r, decl, source, c, receiver)...)
			r.LeaveNode()
		}
	}
	r.LeaveNode()
	return facts
}

// extractParameter tries rows in order. A row can preserve an unnamed parameter,
// name the whole node, or select direct names by field or symbol set.
func extractParameter[N comparable, R declarationfacts.NodeReader[N]](r R, decl N, source []byte, c compiledSignature, receiver bool) []ParameterFact {
	var zero N
	for _, rule := range c.parameters[r.NodeSymbol(decl)] {
		var typ N
		if rule.typ != 0 {
			typ = declarationfacts.ChildByField(r, decl, rule.typ)
			if typ != zero && r.NodeMissing(typ) {
				typ = zero
			}
			if typ != zero && c.wrappers[r.NodeSymbol(typ)] {
				typ = declarationfacts.SingleChild(r, typ)
			}
			if typ == zero && !rule.typeOptional {
				continue
			}
		}
		f := ParameterFact{StartByte: r.NodeStartByte(decl), EndByte: r.NodeEndByte(decl), Variadic: rule.variadic, Optional: rule.optional}
		if typ != zero {
			f.Type, f.TypeStartByte, f.TypeEndByte = r.NodeText(typ, source), r.NodeStartByte(typ), r.NodeEndByte(typ)
			f.Pointer = receiver && declarationfacts.HasType(c.names, r, typ, c.pointer)
		}
		if rule.self {
			f.Name, f.NameStartByte, f.NameEndByte = r.NodeText(decl, source), r.NodeStartByte(decl), r.NodeEndByte(decl)
			return []ParameterFact{f}
		}
		var facts []ParameterFact
		selected := false
		for i, count := 0, r.NodeChildCount(decl); i < count; i++ {
			name := r.NodeChild(decl, i)
			if rule.name != 0 {
				if r.NodeField(decl, i) != rule.name {
					continue
				}
			} else if name == zero || (!rule.nameTypes[r.NodeSymbol(name)] && !rule.variadicTypes[r.NodeSymbol(name)] && !rule.anonymous[r.NodeSymbol(name)]) {
				continue
			}
			selected = true
			if name == zero || r.NodeMissing(name) {
				continue
			}
			param := f
			if rule.variadicTypes[r.NodeSymbol(name)] {
				param.Variadic = true
				if rule.unwrapVariadic {
					name = declarationfacts.SingleChild(r, name)
				}
			}
			if name == zero || r.NodeMissing(name) {
				continue
			}
			switch {
			case rule.nameTypes[r.NodeSymbol(name)]:
				param.Name, param.NameStartByte, param.NameEndByte = r.NodeText(name, source), r.NodeStartByte(name), r.NodeEndByte(name)
				facts = append(facts, param)
			case rule.anonymous[r.NodeSymbol(name)]:
				facts = append(facts, param)
			}
		}
		if !selected && (rule.typ != 0 || rule.typeOptional) {
			facts = append(facts, f)
		}
		if len(facts) > 0 {
			return facts
		}
	}
	return nil
}
