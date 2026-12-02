package syntaxfacts

import "github.com/odvcencio/gotreesitter/internal/declarationfacts"

// CallArgumentFact projects a direct call argument. Ordinary call ranges join CallRef.
// JavaScript, TypeScript and TSX new_expression arguments are standalone: their
// call range is the new expression range and joins no CallRef.
// Spread keeps the wrapper's real NodeType and full range, including the ellipsis;
// Kind classifies the wrapped operand. Zero-argument calls produce no entries.
type CallArgumentFact struct {
	CallStartByte, CallEndByte uint32
	Index                      int
	Kind, NodeType             string
	StartByte, EndByte         uint32
	Spread                     bool
}

// ExpressionKindRule maps a grammar node type to a normalized expression kind.
// Unmapped named nodes are "other".
type ExpressionKindRule struct{ NodeType, Kind string }

// CallArgumentRule selects direct named children of a call's argument list.
// Comments are excluded. SpreadNodeType and SpreadNodeTypes wrap one operand.
type CallArgumentRule struct {
	NodeType, ArgumentsField, ListNodeType, SpreadNodeType string
	Kinds                                                  []ExpressionKindRule
	SpreadNodeTypes                                        []string
	// Standalone emits arguments with the matched node range and no CallRef join.
	Standalone bool
}

type compiledArguments struct {
	field      uint16
	list       declarationfacts.SymbolSet
	spread     declarationfacts.SymbolSet
	standalone bool
	kinds      map[uint16]string
}

// Arguments holds immutable call-argument instructions.
// Concurrent extractions need separate destination slices and per-call readers.
type Arguments struct {
	rules map[uint16]compiledArguments
}

func compileArguments(g declarationfacts.Grammar, rule CallArgumentRule) (compiledArguments, bool) {
	var c compiledArguments
	var ok bool
	if _, ok = g.Symbol(rule.NodeType); !ok {
		return c, false
	}
	if c.field, ok = g.Field(rule.ArgumentsField); !ok {
		return c, false
	}
	if c.list, ok = declarationfacts.ResolveSymbols(g, rule.ListNodeType); !ok {
		return c, false
	}
	c.standalone = rule.Standalone
	if c.spread, ok = declarationfacts.ResolveSymbolSet(g, append([]string{rule.SpreadNodeType}, rule.SpreadNodeTypes...)...); !ok {
		return c, false
	}
	c.kinds = make(map[uint16]string)
	for _, row := range rule.Kinds {
		if row.Kind == "" {
			return c, false
		}
		if _, ok = g.Symbol(row.NodeType); !ok {
			return c, false
		}
		set, _ := declarationfacts.ResolveSymbols(g, row.NodeType)
		for sym := range set {
			c.kinds[sym] = row.Kind
		}
	}
	return c, true
}

// ValidCallArgumentRule checks all referenced grammar data.
func ValidCallArgumentRule(g declarationfacts.Grammar, rule CallArgumentRule) bool {
	_, ok := compileArguments(g, rule)
	return ok
}

// CompileArguments owns rows. No valid rows returns nil.
func CompileArguments(g declarationfacts.Grammar, rules []CallArgumentRule) *Arguments {
	var p *Arguments
	for _, rule := range rules {
		c, ok := compileArguments(g, rule)
		if !ok {
			continue
		}
		if p == nil {
			p = &Arguments{rules: make(map[uint16]compiledArguments)}
		}
		set, _ := declarationfacts.ResolveSymbols(g, rule.NodeType)
		for sym := range set {
			p.rules[sym] = c
		}
	}
	return p
}

// ExtractArguments appends arguments when accept recognizes the same call as
// CallRef, or when the row is Standalone.
// It visits nested calls independently; each call's arguments are in source order.
func ExtractArguments[N comparable, R declarationfacts.NodeReader[N]](p *Arguments, r R, root N, source []byte, accept func(N, []byte) bool, dst *[]CallArgumentFact) {
	var zero N
	if p == nil || root == zero || dst == nil {
		return
	}
	walkArguments(p, r, root, source, accept, dst)
}

func walkArguments[N comparable, R declarationfacts.NodeReader[N]](p *Arguments, r R, n N, source []byte, accept func(N, []byte) bool, dst *[]CallArgumentFact) {
	var zero N
	if n == zero {
		return
	}
	r.EnterNode(n)
	if rule, ok := p.rules[r.NodeSymbol(n)]; ok && (rule.standalone || accept(n, source)) {
		list := declarationfacts.ChildByField(r, n, rule.field)
		if list != zero && rule.list[r.NodeSymbol(list)] {
			r.EnterNode(list)
			index := 0
			for i, count := 0, r.NodeChildCount(list); i < count; i++ {
				arg := r.NodeChild(list, i)
				if arg == zero || !r.NodeNamed(arg) || r.NodeTypeName(arg) == "comment" || r.NodeMissing(arg) {
					continue
				}
				operand := arg
				spread := rule.spread[r.NodeSymbol(arg)]
				if spread {
					r.EnterNode(arg)
					operand = declarationfacts.SingleChild(r, arg)
				}
				kind := "other"
				if operand != zero {
					if mapped := rule.kinds[r.NodeSymbol(operand)]; mapped != "" {
						kind = mapped
					}
				}
				*dst = append(*dst, CallArgumentFact{CallStartByte: r.NodeStartByte(n), CallEndByte: r.NodeEndByte(n), Index: index, Kind: kind, NodeType: r.NodeTypeName(arg), StartByte: r.NodeStartByte(arg), EndByte: r.NodeEndByte(arg), Spread: spread})
				if spread {
					r.LeaveNode()
				}
				index++
			}
			r.LeaveNode()
		}
	}
	for i, count := 0, r.NodeChildCount(n); i < count; i++ {
		walkArguments(p, r, r.NodeChild(n, i), source, accept, dst)
	}
	r.LeaveNode()
}
