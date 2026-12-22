package ccore

// Value nodes: C's TSNode as a Go value (C/node.c, C/tree.c; the vendored copy
// is cgo_harness/internal/coracle/src).
//
// A Node is a handle, the position of its slot, its start, its alias and what
// the path to it decided (field, cursor field, supertype mask, ordinal). A
// NodeReader reads the store and the tables and holds no state.
//
// Allocation: the indexed and scalar readers (RootNode, Child, NamedChild, the
// counts and every accessor) allocate nothing. Children allocates when dst has
// too little capacity for the visible children, and when the hidden nodes
// between a visible parent and its visible children are nested more than 15
// deep (its traversal stack is a local array of 16 frames and then grows on the
// heap). A caller that needs no allocation at any depth uses Child.
//
// Lifetime: a Node belongs to the tree and the reader it was read from. An
// Edit or a Release of that tree invalidates it. Nothing detects a stale node
// (Null does not): the caller keeps the tree, and the reader's store view,
// alive and does not use a node after either call. A reparse into the same
// store does not invalidate the nodes of an old tree that is unchanged and
// still held.
//
// The functions port C/node.c: ts_node_child (:593) and ts_node_named_child
// (:597) through ts_node__child (:139), the child iterator (:57, :80),
// ts_node__is_relevant (:109), ts_node__relevant_child_count (:123),
// ts_node__descendant_for_byte_range (:353) and _for_point_range (:399),
// ts_node_field_name_for_child (:689) and ts_node_field_name_for_named_child
// (:731) with ts_node__field_name_from_language (:673).

// FieldEntry is one entry of a production's field map (C TSFieldMapEntry).
type FieldEntry struct {
	FieldID    uint16
	ChildIndex uint8
	Inherited  bool
}

// NodeTables is the language data the node readers need beyond Tables.
// The root adapter builds one per language next to the Tables it shares.
type NodeTables struct {
	// SymbolCount is the grammar's declared symbol count. A zero value means
	// unavailable; NextParseState declines rather than infer it from metadata.
	SymbolCount  uint32
	Base         *Tables     // symbol metadata and alias sequences
	FieldSlices  [][2]uint16 // [production id] -> (first entry, entry count)
	FieldEntries []FieldEntry
	SuperBit     []uint32 // [symbol] -> the bit of a hidden supertype symbol in a node's mask; 0 for any other symbol
}

// Node is C's TSNode (C/node.c:20, ts_node_new) with what the path to it decided.
//
// Lifetime: a Node belongs to the tree and the reader it was read from. An Edit or a
// Release of that tree invalidates it, and nothing detects a stale node (Null does
// not). The caller keeps the tree, and the store view that Tree.Reader returns,
// alive. A reparse into the same store does not invalidate the nodes of an old tree
// that is unchanged and still held.
type Node struct {
	H       Handle
	Start   Length
	Alias   Symbol
	Mask    uint32 // supertype bits of the hidden nodes between the visible parent and this node
	Field   uint16 // field the node fills in its visible parent (C ts_node_field_name_for_child); 0 for none
	CField  uint16 // field of the node as the tree cursor reports it (C ts_tree_cursor_current_field_id); 0 for none
	Ordinal uint32 // index among the visible children of the visible parent
	Index   uint32 // how many visible nodes come before it in document order: C's descendant index (C/tree_cursor.h); 0 for the root
}

// Null reports whether n is C's null node.
func (n Node) Null() bool { return n.H == 0 } // C ts_node_is_null (C/node.c:497)

// NodeReader reads value nodes of one tree. It holds no state; copy it freely.
//
// Lifetime: S is the store view of one tree (Tree.Reader). The reader and every Node
// read through it are valid only while that tree is held and neither edited nor
// released (see Node); nothing detects a stale reader or node.
type NodeReader struct {
	S *Store
	T *NodeTables
}

// NewNodeReader returns a reader over a store view (Tree.Reader) and tables.
func NewNodeReader(s *Store, t *NodeTables) NodeReader { return NodeReader{S: s, T: t} }

// RootNode is C ts_tree_root_node (C/tree.c:55): the root at its padding.
// A released tree has root handle 0 and gives the null node.
func (r NodeReader) RootNode(root Handle) Node {
	if root == 0 {
		return Node{}
	}
	return Node{H: root, Start: r.S.padding(root)}
}

// ---- accessors (C/node.c ts_node_*) ----

const (
	errorSymbol       Symbol = 0xFFFF // ts_builtin_sym_error
	errorRepeatSymbol Symbol = 0xFFFE // ts_builtin_sym_error_repeat
)

// meta is C ts_language_symbol_metadata (C/language.c:215): the built-in error
// symbol is visible and named, and the error-repeat symbol is neither.
func (r NodeReader) meta(sym Symbol) SymbolMeta {
	switch sym {
	case errorSymbol:
		return SymbolMeta{Visible: true, Named: true}
	case errorRepeatSymbol:
		return SymbolMeta{}
	}
	if m := r.T.Base.Meta; int(sym) < len(m) {
		return m[sym]
	}
	return SymbolMeta{}
}

// Symbol is C ts_node_symbol (C/node.c:457) before the public symbol map: the alias, else the record's symbol.
func (r NodeReader) Symbol(n Node) Symbol {
	if n.Alias != 0 {
		return n.Alias
	}
	return r.S.symbol(n.H)
}

// GrammarSymbol is C ts_node_grammar_symbol (C/node.c:473): the record's symbol, ignoring the alias.
func (r NodeReader) GrammarSymbol(n Node) Symbol { return r.S.symbol(n.H) }

// Named is C ts_node_is_named (C/node.c:505).
func (r NodeReader) Named(n Node) bool {
	if n.Alias != 0 {
		return r.meta(n.Alias).Named
	}
	return r.S.named(n.H)
}

// Extra is C ts_node_is_extra (C/node.c:501).
func (r NodeReader) Extra(n Node) bool { return r.S.extra(n.H) }

// Missing is C ts_node_is_missing (C/node.c:512).
func (r NodeReader) Missing(n Node) bool { return r.S.missing(n.H) }

// HasChanges is C ts_node_has_changes (C/node.c:516).
func (r NodeReader) HasChanges(n Node) bool { return r.S.hasChanges(n.H) }

// HasError is C ts_node_has_error (C/node.c:520): the error cost is above 0.
func (r NodeReader) HasError(n Node) bool { return r.S.errorCost(n.H) > 0 }

// IsError is C ts_node_is_error (C/node.c:524).
func (r NodeReader) IsError(n Node) bool { return r.Symbol(n) == errorSymbol }

// ParseState is C ts_node_parse_state (C/node.c:533).
func (r NodeReader) ParseState(n Node) uint16 { return r.S.parseState(n.H) }

// NextParseState is C ts_node_next_parse_state. It uses the grammar
// symbol, not an alias, and the last parse action for a terminal.
func (r NodeReader) NextParseState(n Node) uint16 {
	if n.H == 0 || r.S == nil || r.T == nil || r.T.Base == nil {
		return 0
	}
	state := r.ParseState(n)
	if state == stateNone {
		return stateNone
	}
	t := r.T.Base
	sym := r.GrammarSymbol(n)
	if uint32(state) >= t.StateCount || sym == symError || sym == symErrorRepeat || uint32(sym) >= r.T.SymbolCount {
		return 0
	}
	if uint32(sym) >= t.TokenCount {
		gotoState := uint32(t.ActionIndex(uint32(state), sym))
		if wide := t.LargeStateGotos[uint64(state)<<32|uint64(sym)]; wide != 0 {
			gotoState = wide
		}
		if gotoState >= t.StateCount || gotoState >= uint32(stateNone) {
			return 0
		}
		return uint16(gotoState)
	}
	index := t.ActionIndex(uint32(state), sym)
	if index == 0 || int(index) >= len(t.Actions) {
		return 0
	}
	actions := t.Actions[index].Actions
	if len(actions) == 0 {
		return 0
	}
	last := actions[len(actions)-1]
	if last.Type != ActionShift {
		return 0
	}
	if last.Extra {
		return state
	}
	if last.State >= t.StateCount || last.State >= uint32(stateNone) {
		return 0
	}
	return uint16(last.State)
}

// StartByte is C ts_node_start_byte (C/node.c:39).
func (r NodeReader) StartByte(n Node) uint32 { return n.Start.bytes }

// StartPoint is C ts_node_start_point (C/node.c:43).
func (r NodeReader) StartPoint(n Node) (row, col uint32) { return n.Start.row, n.Start.col }

// End is the end of the node (C ts_node_end_byte and ts_node_end_point, C/node.c:449, :453).
func (r NodeReader) End(n Node) Length { return lenAdd(n.Start, r.S.size(n.H)) }

// EndByte is C ts_node_end_byte (C/node.c:449).
func (r NodeReader) EndByte(n Node) uint32 { return n.Start.bytes + r.S.size(n.H).bytes }

// ChildCount is C ts_node_child_count (C/node.c:786).
func (r NodeReader) ChildCount(n Node) uint32 { return r.S.VisibleChildCount(n.H) }

// NamedChildCount is C ts_node_named_child_count (C/node.c:795).
func (r NodeReader) NamedChildCount(n Node) uint32 { return r.S.NamedChildCount(n.H) }

// ---- the child iterator (C/node.c NodeChildIterator) ----

// childIter is C NodeChildIterator (C/node.c:8-15).
type childIter struct {
	r          NodeReader
	list       uint32
	count      uint32
	idx        uint32
	structural uint32
	prod       uint16
	seq        []Symbol
	pos        Length
	index      uint32 // Node.Index of the next visible node
}

// iterate is C ts_node_iterate_children (C/node.c:57). The first visible node below n has
// the given index: see firstBelow.
func (r NodeReader) iterate(n Node, index uint32) childIter {
	list, count := r.S.ChildSlots(n.H)
	if count == 0 {
		return childIter{r: r}
	}
	prod := r.S.ProductionID(n.H)
	it := childIter{r: r, list: list, count: count, prod: prod, pos: n.Start, index: index}
	it.seq = r.seqOf(prod)
	return it
}

// firstBelow returns the index of the first visible node below n. Of a hidden node, Index is
// that number already (C ts_tree_cursor_iterate_children, C/tree_cursor.c:49).
func firstBelow(n *Node, visible bool) uint32 {
	if visible {
		return n.Index + 1
	}
	return n.Index
}

// next is C ts_node_child_iterator_next (C/node.c:80).
func (it *childIter) next(out *Node) bool {
	if it.idx >= it.count {
		return false
	}
	s := it.r.S
	child := s.ChildHandle(it.list, it.count, it.idx)
	var alias Symbol
	if !s.extra(child) {
		if it.seq != nil && int(it.structural) < len(it.seq) {
			alias = it.seq[it.structural]
		}
		it.structural++
	}
	if it.idx > 0 {
		it.pos = lenAdd(it.pos, s.padding(child))
	}
	*out = Node{H: child, Start: it.pos, Alias: alias, Index: it.index}
	it.pos = lenAdd(it.pos, s.size(child))
	it.idx++
	it.index += s.visibleDescendants(child) // C/tree_cursor.c:88
	if alias != 0 || s.visible(child) {
		it.index++
	}
	return true
}

// ownField is C ts_node__field_name_from_language (C/node.c:673): the field of a production at
// a structural child index, ignoring inherited entries. -1 matches nothing.
func (r NodeReader) ownField(prod uint16, structural int) uint16 {
	t := r.T
	if int(prod) >= len(t.FieldSlices) {
		return 0
	}
	sl := t.FieldSlices[prod]
	end := int(sl[0]) + int(sl[1])
	if end > len(t.FieldEntries) {
		return 0
	}
	for _, e := range t.FieldEntries[sl[0]:end] {
		if !e.Inherited && int(e.ChildIndex) == structural {
			return e.FieldID
		}
	}
	return 0
}

// relevant is C ts_node__is_relevant (C/node.c:109).
func (r NodeReader) relevant(n *Node, anon bool) bool {
	if anon {
		return r.S.visible(n.H) || n.Alias != 0
	}
	if n.Alias != 0 {
		return r.meta(n.Alias).Named
	}
	return r.S.visible(n.H) && r.S.named(n.H)
}

// relevantCount is C ts_node__relevant_child_count (C/node.c:123).
func (r NodeReader) relevantCount(n *Node, anon bool) uint32 {
	if anon {
		return r.S.VisibleChildCount(n.H)
	}
	return r.S.NamedChildCount(n.H)
}

func (r NodeReader) superBit(h Handle) uint32 {
	sym := r.S.symbol(h)
	if int(sym) < len(r.T.SuperBit) {
		return r.T.SuperBit[sym]
	}
	return 0
}

// Inherited holds what the hidden nodes on a descent pass to the visible node
// below them. The zero value belongs to the children of a visible node.
type Inherited struct {
	field, cField uint16
	mask          uint32
}

// PassHidden returns in after the descent goes through hidden, the child at index
// structural of a node with production prod. Field inheritance is that of
// ts_node_field_name_for_child (C/node.c:689) and, for the cursor field, of
// C/tree_cursor.c:664.
func (r NodeReader) PassHidden(in Inherited, prod uint16, structural int, hidden Handle) Inherited {
	f := r.ownField(prod, structural)
	if f != 0 {
		in.field = f
	}
	if r.S.extra(hidden) {
		in.cField = 0
	} else if f != 0 {
		in.cField = f
	}
	in.mask |= r.superBit(hidden)
	return in
}

// SetInherited sets Field, CField and Mask of n, the child at index structural
// of a node with production prod, to what Child gives.
func (r NodeReader) SetInherited(n *Node, in Inherited, prod uint16, structural int) {
	n.Mask = in.mask
	if r.S.extra(n.H) {
		return
	}
	f := r.ownField(prod, structural)
	n.Field, n.CField = f, f
	if f == 0 {
		n.Field, n.CField = in.field, in.cField
	}
}

// child is C ts_node__child (C/node.c:139) with the field, cursor field, mask and
// ordinal the descent finds. The field of ts_node_field_name_for_child (:689) and
// _for_named_child (:731) keeps its inheritance across any descent. The cursor
// field, the mask and the ordinal belong to the node's visible parent, as in
// C/tree_cursor.c:664 and :506, so a descent through a visible node (the named
// walk can enter an anonymous visible node that holds named children, as C does)
// starts them again.
func (r NodeReader) child(self Node, target uint32, anon bool) (Node, bool) {
	n, ok, _ := r.childQ(self, target, anon)
	return n, ok
}

// childQ is child, and reports whether the named walk met an anonymous visible
// child that holds named children (the quirk of C/node.c:139): C then numbers
// the named children differently from the named visible children in sequence.
func (r NodeReader) childQ(self Node, target uint32, anon bool) (Node, bool, bool) {
	quirk := false
	cur, below := self, self.Index+1
	var in Inherited
	var vis uint32
	for {
		it := r.iterate(cur, below)
		var child Node
		index := uint32(0)
		descended := false
		for it.next(&child) {
			relA := r.relevant(&child, true)
			if r.relevant(&child, anon) {
				if index == target {
					child.Ordinal = vis
					r.SetInherited(&child, in, it.prod, int(it.structural)-1)
					return child, true, quirk
				}
				index++
				vis++
				continue
			}
			gi := target - index
			gc := r.relevantCount(&child, anon)
			if !anon && relA && gc > 0 {
				quirk = true
			}
			if gi < gc {
				in = r.PassHidden(in, it.prod, int(it.structural)-1, child.H)
				if relA { // a visible node: it is the visible parent of what follows
					in.cField, in.mask, vis = 0, 0, 0
				}
				cur, below = child, firstBelow(&child, relA)
				target = gi
				descended = true
				break
			}
			index += gc
			if relA {
				vis++
			} else {
				vis += r.S.VisibleChildCount(child.H)
			}
		}
		if !descended {
			return Node{}, false, quirk
		}
	}
}

// Descend goes from n into the child that side gives 0, from there into the next one, and
// so on, through hidden nodes as well (C ts_node__descendant_for_byte_range, C/node.c:353,
// and ts_node__descendant_for_point_range, :399). Of the children in order, side gives those
// before the one to go into a negative number, and a positive number to one that is after the
// place where it would be. Descend appends to path the visible nodes that it goes through, as
// Child gives them, and ends with the last relevant one, which C returns. If there is none it
// appends nothing, and C returns n.
func (r NodeReader) Descend(n Node, anon bool, side func(start, end Length) int, path []Node) []Node {
	relevant, below := len(path), n.Index+1
	var in Inherited
	var vis uint32
	for {
		it := r.iterate(n, below)
		var child Node
		for {
			if !it.next(&child) {
				return path[:relevant]
			}
			where := side(child.Start, it.pos)
			if where > 0 {
				return path[:relevant]
			}
			if where == 0 {
				break
			}
			if r.relevant(&child, true) {
				vis++
			} else {
				vis += r.S.VisibleChildCount(child.H)
			}
		}
		visible := r.relevant(&child, true)
		if visible {
			child.Ordinal = vis
			r.SetInherited(&child, in, it.prod, int(it.structural)-1)
			path = append(path, child)
			if anon || r.relevant(&child, false) {
				relevant = len(path)
			}
			in, vis = Inherited{}, 0
		} else {
			in = r.PassHidden(in, it.prod, int(it.structural)-1, child.H)
		}
		n, below = child, firstBelow(&child, visible)
	}
}

// fieldLevel is one level of the walk that C ts_tree_cursor_current_status makes from a
// visible node up through the hidden nodes above it: the production of the parent at
// that level, the structural index of the entry within it, and whether the entry is an extra.
type fieldLevel struct {
	prod  uint16
	idx   int
	extra bool
}

// CanHaveLaterSiblingsWithThisField is the can_have_later_siblings_with_this_field answer
// of C ts_tree_cursor_current_status (C/tree_cursor.c:506, set at :617) for the i-th visible
// child of self. The field is the one the cursor reports for the child (the first level,
// from the child upward, with a non-inherited entry for its index, C/tree_cursor.c:600-607).
// The answer is true when, at any level up to the visible parent, the parent's production
// has another entry for that field at a later structural index, inherited entries included
// (C/tree_cursor.c:609-621). C's query cursor uses it to decide whether a state may keep
// waiting for a later sibling that fills the same field (C/query.c:4298). ok is false when
// the child does not exist.
func (r NodeReader) CanHaveLaterSiblingsWithThisField(self Node, target uint32) (later, ok bool) {
	var inline [16]fieldLevel
	levels := inline[:0]
	cur := self
	for {
		it := r.iterate(cur, 0)
		var child Node
		index := uint32(0)
		descended := false
		for it.next(&child) {
			if r.relevant(&child, true) {
				if index == target {
					levels = append(levels, fieldLevel{it.prod, int(it.structural) - 1, r.S.extra(child.H)})
					return r.laterFromLevels(levels), true
				}
				index++
				continue
			}
			gc := r.relevantCount(&child, true)
			if gi := target - index; gi < gc {
				levels = append(levels, fieldLevel{it.prod, int(it.structural) - 1, r.S.extra(child.H)})
				cur, target, descended = child, gi, true
				break
			}
			index += gc
		}
		if !descended {
			return false, false
		}
	}
}

// laterFromLevels runs C/tree_cursor.c:506-621 over the levels, child first.
func (r NodeReader) laterFromLevels(levels []fieldLevel) bool {
	var field uint16
	for i := len(levels) - 1; i >= 0; i-- {
		if r.laterAtLevel(levels[i], &field) {
			return true
		}
	}
	return false
}

func (r NodeReader) laterAtLevel(lv fieldLevel, field *uint16) bool {
	if lv.extra {
		return false
	}
	if *field == 0 {
		*field = r.ownField(lv.prod, lv.idx)
	}
	t := r.T
	if *field == 0 || int(lv.prod) >= len(t.FieldSlices) {
		return false
	}
	sl := t.FieldSlices[lv.prod]
	end := int(sl[0]) + int(sl[1])
	if end > len(t.FieldEntries) {
		return false
	}
	for _, e := range t.FieldEntries[sl[0]:end] {
		if e.FieldID == *field && int(e.ChildIndex) > lv.idx {
			return true
		}
	}
	return false
}

// VisitFieldStops visits visible children for which C/tree_cursor.c:506-621
// gives a field and no later sibling with that field. It walks the raw child
// lists once so materialization can preserve the answer after flattening.
func (r NodeReader) VisitFieldStops(self Node, ledger *Ledger, visit func(uint32) bool) bool {
	type frame struct {
		it    childIter
		level fieldLevel // this hidden node's entry in its parent's child list
	}
	var inline [16]frame
	frames := append(inline[:0], frame{it: r.iterate(self, 0)})
	var i uint32
	for len(frames) > 0 {
		top := &frames[len(frames)-1]
		var child Node
		if !top.it.next(&child) {
			frames = frames[:len(frames)-1]
			continue
		}
		level := fieldLevel{top.it.prod, int(top.it.structural) - 1, r.S.extra(child.H)}
		if r.relevant(&child, true) {
			var field uint16
			later := r.laterAtLevel(level, &field)
			for j := len(frames) - 1; j > 0 && !later; j-- {
				later = r.laterAtLevel(frames[j].level, &field)
			}
			if field != 0 && !later && !visit(i) {
				return false
			}
			i++
		} else if r.relevantCount(&child, true) > 0 {
			var ok bool
			frames, ok = Push(ledger, frames, frame{it: r.iterate(child, 0), level: level})
			if !ok {
				return false
			}
		}
	}
	return true
}

// Child is C ts_node_child (C/node.c:593): the child at index i among the visible children.
func (r NodeReader) Child(n Node, i uint32) (Node, bool) { return r.child(n, i, true) }

// NamedChildChecked follows C ts_node_named_child (C/node.c:597) and reports
// whether its walk crossed an anonymous visible child with named descendants.
func (r NodeReader) NamedChildChecked(n Node, i uint32) (Node, bool, bool) {
	return r.childQ(n, i, false)
}

// NamedChild is C ts_node_named_child (C/node.c:597).
func (r NodeReader) NamedChild(n Node, i uint32) (Node, bool) { return r.child(n, i, false) }

// Children appends every visible child of n to dst, in order, in one pass, and
// returns the extended slice. Each child carries what Child would give it.
func (r NodeReader) Children(n Node, dst []Node) []Node {
	dst, _ = r.ChildrenHidden(n, dst)
	return dst
}

func ownFieldIn(fields []FieldEntry, structural int) uint16 {
	for _, e := range fields {
		if !e.Inherited && int(e.ChildIndex) == structural {
			return e.FieldID
		}
	}
	return 0
}

// ChildrenHidden is Children, and also reports whether a hidden child with
// children passed a field down to its own children (a hidden node that the
// parent's field map names, or one that inherits a field).
func (r NodeReader) ChildrenHidden(n Node, dst []Node) ([]Node, bool) {
	if n.H == 0 {
		return dst, false
	}
	s := r.S
	list, count := s.ChildSlots(n.H)
	if count == 0 {
		return dst, false
	}
	visTotal := int(s.VisibleChildCount(n.H))
	if visTotal == 0 {
		return dst, false
	}
	if cap(dst)-len(dst) < visTotal {
		newCap := cap(dst) * 2
		if newCap < len(dst)+visTotal {
			newCap = len(dst) + visTotal
		}
		grown := make([]Node, len(dst), newCap)
		copy(grown, dst)
		dst = grown
	}
	prod := s.ProductionID(n.H)
	t := r.T
	seq := r.seqOf(prod)
	var fields []FieldEntry
	if int(prod) < len(t.FieldSlices) {
		sl := t.FieldSlices[prod]
		if end := int(sl[0]) + int(sl[1]); sl[1] > 0 && end <= len(t.FieldEntries) {
			fields = t.FieldEntries[int(sl[0]):end]
		}
	}
	pos := n.Start
	structural := uint32(0)
	vis, index := uint32(0), n.Index+1
	hidden := false
	for i := uint32(0); i < count; i++ {
		child := s.ChildHandle(list, count, i)
		extra := s.extra(child)
		var alias Symbol
		if !extra {
			if int(structural) < len(seq) {
				alias = seq[structural]
			}
			structural++
		}
		if i > 0 {
			pos = lenAdd(pos, s.padding(child))
		}
		if s.visible(child) || alias != 0 {
			var f uint16
			if !extra && len(fields) > 0 {
				f = ownFieldIn(fields, int(structural)-1)
			}
			dst = append(dst, Node{
				H:       child,
				Start:   pos,
				Alias:   alias,
				Field:   f,
				CField:  f,
				Ordinal: vis,
				Index:   index,
			})
			vis++
			index += 1 + s.visibleDescendants(child)
		} else if s.VisibleChildCount(child) > 0 {
			var f uint16
			if len(fields) > 0 {
				f = ownFieldIn(fields, int(structural)-1)
			}
			inh := f
			if inh != 0 {
				hidden = true
			}
			cur := f
			if extra {
				cur = 0
			}
			var subHidden bool
			dst, vis, subHidden = r.childrenHiddenSubtree(Node{H: child, Start: pos, Index: index}, inh, cur, r.superBit(child), vis, dst)
			if subHidden {
				hidden = true
			}
			index += s.visibleDescendants(child)
		}
		pos = lenAdd(pos, s.size(child))
	}
	return dst, hidden
}

// childrenHiddenSubtree flattens a hidden subtree with visible descendants
// iteratively, matching C ts_node_child_iterator_next (C/node.c:80).
func (r NodeReader) childrenHiddenSubtree(n Node, inherited, curInh uint16, mask uint32, vis uint32, dst []Node) ([]Node, uint32, bool) {
	type frame struct {
		it        childIter
		inherited uint16
		curInh    uint16
		mask      uint32
	}
	var stack [15]frame
	st := append(stack[:0], frame{
		it:        r.iterate(n, n.Index),
		inherited: inherited,
		curInh:    curInh,
		mask:      mask,
	})
	hidden := false
	for len(st) > 0 {
		top := &st[len(st)-1]
		var child Node
		if !top.it.next(&child) {
			st = st[:len(st)-1]
			continue
		}
		if r.relevant(&child, true) {
			child.Mask = top.mask
			child.Ordinal = vis
			vis++
			if !r.S.extra(child.H) {
				f := r.ownField(top.it.prod, int(top.it.structural)-1)
				child.Field, child.CField = f, f
				if f == 0 {
					child.Field, child.CField = top.inherited, top.curInh
				}
			}
			dst = append(dst, child)
		} else if r.relevantCount(&child, true) > 0 {
			f := r.ownField(top.it.prod, int(top.it.structural)-1)
			inh := top.inherited
			if f != 0 {
				inh = f
			}
			if inh != 0 {
				hidden = true
			}
			cur := top.curInh
			if r.S.extra(child.H) {
				cur = 0
			} else if f != 0 {
				cur = f
			}
			next := frame{it: r.iterate(child, child.Index), inherited: inh, curInh: cur, mask: top.mask | r.superBit(child.H)}
			st = append(st, next) // top is not used after this
		}
	}
	return dst, vis, hidden
}

// WalkVisible visits n and its visible descendants in C pre-order
// (C/node.c:80 ts_node_child_iterator_next, C/node.c:568 ts_node__child),
// flattening hidden nodes and applying parent production aliases without
// allocating child slices or computing per-child fields. Depth is 0 for n and
// increments by 1 for each visible level. Returning false skips descending into
// that node's children.
func (r NodeReader) WalkVisible(n Node, visit func(Node, int) bool) {
	if n.Null() {
		return
	}
	if !visit(n, 0) {
		return
	}
	if r.S.VisibleChildCount(n.H) == 0 {
		return
	}
	r.walkVisibleChildren(n, n.Index+1, 1, visit)
}

func (r NodeReader) walkVisibleChildren(n Node, index uint32, depth int, visit func(Node, int) bool) {
	s := r.S
	list, count := s.ChildSlots(n.H)
	if count == 0 {
		return
	}
	prod := s.ProductionID(n.H)
	seq := r.seqOf(prod)
	pos := n.Start
	structural := uint32(0)
	for i := uint32(0); i < count; i++ {
		child := s.ChildHandle(list, count, i)
		var alias Symbol
		if !s.extra(child) {
			if int(structural) < len(seq) {
				alias = seq[structural]
			}
			structural++
		}
		if i > 0 {
			pos = lenAdd(pos, s.padding(child))
		}
		node := Node{H: child, Start: pos, Alias: alias, Index: index}
		if s.visible(child) || alias != 0 {
			index++
			if visit(node, depth) && s.VisibleChildCount(child) > 0 {
				r.walkVisibleChildren(node, index, depth+1, visit)
			}
		} else if s.VisibleChildCount(child) > 0 {
			r.walkVisibleChildren(node, index, depth, visit)
		}
		index += s.visibleDescendants(child)
		pos = lenAdd(pos, s.size(child))
	}
}

// ChildByFieldID is C ts_node_child_by_field_id (C/node.c:601). It resolves
// direct visible non-inherited fields without allocating a path slice, falling
// back to FieldPath for hidden or inherited fields.
func (r NodeReader) ChildByFieldID(n Node, f uint16) (Node, bool) {
	if n.Null() || f == 0 {
		return Node{}, false
	}
	s := r.S
	if s.VisibleChildCount(n.H) == 0 {
		return Node{}, false
	}
	prod := s.ProductionID(n.H)
	t := r.T
	if int(prod) >= len(t.FieldSlices) {
		return Node{}, false
	}
	sl := t.FieldSlices[prod]
	end := int(sl[0]) + int(sl[1])
	if sl[1] == 0 || end > len(t.FieldEntries) {
		return Node{}, false
	}
	entries := t.FieldEntries[sl[0]:end]
	firstIdx := -1
	for i := range entries {
		if entries[i].FieldID == f {
			firstIdx = i
			break
		}
	}
	if firstIdx < 0 {
		return Node{}, false
	}
	first := entries[firstIdx]
	if !first.Inherited {
		list, count := s.ChildSlots(n.H)
		seq := r.seqOf(prod)
		pos := n.Start
		sidx := 0
		vis, index := uint32(0), n.Index+1
		for i := uint32(0); i < count; i++ {
			child := s.ChildHandle(list, count, i)
			if i > 0 {
				pos = lenAdd(pos, s.padding(child))
			}
			extra := s.extra(child)
			var alias Symbol
			curSidx := -1
			if !extra {
				curSidx = sidx
				if sidx < len(seq) {
					alias = seq[sidx]
				}
				sidx++
			}
			relA := s.visible(child) || alias != 0
			if !extra && curSidx == int(first.ChildIndex) {
				if relA {
					own := ownFieldIn(entries, curSidx)
					return Node{
						H:       child,
						Start:   pos,
						Alias:   alias,
						Field:   own,
						CField:  own,
						Ordinal: vis,
						Index:   index,
					}, true
				}
				break
			}
			if relA {
				vis++
				index++
			} else {
				vis += s.VisibleChildCount(child)
			}
			index += s.visibleDescendants(child)
			pos = lenAdd(pos, s.size(child))
		}
	}
	path, found := r.FieldPath(n, f)
	if !found {
		return Node{}, false
	}
	cur := n
	for _, idx := range path {
		var ok bool
		cur, ok = r.Child(cur, uint32(idx))
		if !ok {
			return Node{}, false
		}
	}
	return cur, true
}

// ---- field search (C/node.c:601, ts_node_child_by_field_id) ----

type fieldFrame struct {
	h        Handle
	sub      []FieldEntry
	seq      []Symbol
	children []Handle
	ci       int   // next raw child
	k        int   // current entry of sub
	sidx     int   // structural index of the next non-extra child
	vbase    int32 // visible children before the next raw child
	offset   int32 // index of this node's first visible child among the visible children of the node the search began at (or of the visible node it entered)
	contrib  int32 // visible children of the raw child a recursive call is working on
	restore  int   // length of the path when the call was made
}

// seqOf is C ts_language_alias_sequence (C/language.h:224-231), used by the
// inherited field descent of C/node.c:626: production 0 has no alias sequence.
func (r NodeReader) seqOf(prod uint16) []Symbol {
	if prod != 0 && int(prod) < len(r.T.Base.Alias) {
		return r.T.Base.Alias[prod]
	}
	return nil
}

func (r NodeReader) relevantAt(child Handle, seq []Symbol, structural int) bool {
	return r.S.visible(child) || (structural >= 0 && structural < len(seq) && seq[structural] != 0)
}

func (r NodeReader) newFieldFrame(h Handle, f uint16, offset int32) (fieldFrame, bool) {
	if f == 0 || r.S.VisibleChildCount(h) == 0 { // C/node.c:603 ts_node_child_count: the visible count
		return fieldFrame{}, false
	}
	prod := r.S.ProductionID(h)
	var sub []FieldEntry
	t := r.T
	if int(prod) < len(t.FieldSlices) {
		sl := t.FieldSlices[prod]
		if end := int(sl[0]) + int(sl[1]); end <= len(t.FieldEntries) {
			for _, e := range t.FieldEntries[sl[0]:end] {
				if e.FieldID == f {
					sub = append(sub, e)
				}
			}
		}
	}
	if len(sub) == 0 {
		return fieldFrame{}, false
	}
	return fieldFrame{h: h, sub: sub, seq: r.seqOf(prod), children: r.S.Children(h), offset: offset}, true
}

// FieldPath is C ts_node_child_by_field_id (C/node.c:601): it returns the path of
// visible-child indexes from n to the node C finds for field f, or false. The
// path names positions, never handles (an inline leaf is a value and can appear
// in several slots). The search is iterative: its depth is not limited, and the
// recursive call of C, for a hidden or visible child that inherits the field
// when it is not the last candidate, is a frame on the heap.
func (r NodeReader) FieldPath(n Node, f uint16) ([]int32, bool) {
	var path []int32
	var stack []fieldFrame
	cur, ok := r.newFieldFrame(n.H, f, 0)
	for {
		if !ok { // the current call found nothing: return to the caller, which goes on with its next candidate
			if len(stack) == 0 {
				return nil, false
			}
			cur = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			path = path[:cur.restore]
			cur.k++
			if cur.k == len(cur.sub) {
				continue // the caller has no candidate left either
			}
			cur.vbase += cur.contrib
			ok = true
		}
		finished := true
		for cur.ci < len(cur.children) {
			child := cur.children[cur.ci]
			cur.ci++
			var relA bool
			var sidx int
			extra := r.S.extra(child)
			if extra {
				sidx = -1
			} else {
				sidx = cur.sidx
				cur.sidx++
			}
			relA = r.relevantAt(child, cur.seq, sidx)
			contrib := int32(0)
			if relA {
				contrib = 1
			} else {
				contrib = int32(r.S.VisibleChildCount(child))
			}
			if extra || sidx < int(cur.sub[cur.k].ChildIndex) {
				cur.vbase += contrib
				continue
			}
			e := cur.sub[cur.k]
			switch {
			case e.Inherited:
				off := cur.offset + cur.vbase
				restore := len(path)
				if relA { // a visible node: the search continues inside it, from its own first child
					path = append(path, off)
					off = 0
				}
				nf, nok := r.newFieldFrame(child, f, off)
				if cur.k+1 == len(cur.sub) { // the last candidate: C goes on in place (a tail call)
					cur, ok = nf, nok
					finished = false
				} else {
					cur.contrib, cur.restore = contrib, restore
					stack = append(stack, cur)
					cur, ok = nf, nok
					finished = false
				}
			case relA:
				return append(path, cur.offset+cur.vbase), true
			case r.S.VisibleChildCount(child) > 0: // C/node.c:658: a node with visible children: its first one
				return append(path, cur.offset+cur.vbase), true
			default:
				cur.k++
				if cur.k < len(cur.sub) {
					cur.vbase += contrib
					continue
				}
			}
			break
		}
		if finished {
			ok = false
		}
	}
}
