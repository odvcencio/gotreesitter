package ccore

import "math"

// WalkStep is what a step of a Walk reached (C TreeCursorStep, C/tree_cursor.h).
type WalkStep uint8

const (
	WalkNone    WalkStep = iota // nothing: the walk stays where it is
	WalkHidden                  // a hidden node with visible nodes below it
	WalkVisible                 // a visible node
	WalkParent                  // no later sibling: the visible parent
)

// View is what a Walk reports about the node it is on.
type View struct {
	StartByte, EndByte uint32
	Symbol             Symbol // the alias, else the symbol of the record
	Named              bool   // of a hidden node, what its record says: false for a repetition
	Missing            bool
	Children           bool // there is a visible node below
	// Odd marks an extent that no text has, such as bytes without a row or a column.
	// Tree.Edit makes one from an edit whose points do not fit its bytes.
	Odd bool
}

// Walk visits a tree in the order of C's tree cursor (C/tree_cursor.c): visible
// nodes, and hidden nodes that have visible nodes below them. It serves the query
// cursor, which looks at every node once. Each step therefore reads a record once,
// and the walk remembers its place in every child list, where C finds the place
// again (ts_tree_cursor_goto_sibling_internal, C/tree_cursor.c:316).
//
// A Walk is valid as long as its NodeReader is.
type Walk struct {
	r      NodeReader
	levels []walkLevel
	kept   []Kept   // kept[0] is the start node
	moved  []uint32 // scratch of Forget
}

// NewWalk returns a Walk with room for some levels. It gets more when it needs them.
func NewWalk(levels int) *Walk { return &Walk{levels: make([]walkLevel, 0, levels)} }

// walkLevel is a child list and the place of the walk in it.
type walkLevel struct {
	kids       []Handle
	seq        []Symbol // the alias sequence of prod; nil in most
	h          Handle   // the child that the walk is on, or below
	start, end Length   // of h
	next       uint32   // index in kids after h
	structural uint32   // how many children before next are not extras
	vis, named uint32   // visible and named nodes below the visible parent up to h, h or what is below it included
	visAll     uint32   // the same up to the last child of the visible parent
	namedAll   uint32
	index      uint32 // Node.Index of h, or for a hidden h that of the first visible node below it
	after      uint32 // the index after h and all that is below it
	list       uint32 // the start of kids: see Store.ChildSlots
	kept       uint32 // the kept node of h, or 0
	prod       uint16 // the production of the node that has kids
	alias      Symbol // of h
	visible    bool   // h is visible, or has an alias
	extra      bool   // h is an extra
}

// Kept is a node that Keep recorded.
type Kept struct {
	Node        Node   // as NodeReader.Child gives it
	Parent      uint32 // Node.Index of its visible parent
	list, index uint32 // the child list that holds the node, and its place there
}

// Reset puts the walk on start.
func (w *Walk) Reset(r NodeReader, start Node) {
	w.r = r
	if cap(w.levels) == 0 {
		w.levels = make([]walkLevel, 0, 32)
	}
	clear(w.levels[:cap(w.levels)])
	w.levels, w.kept = w.levels[:0], append(w.kept[:0], Kept{Node: start})
	if start.H == 0 {
		return
	}
	alias := start.Alias
	if r.S.extra(start.H) {
		alias = 0
	}
	w.levels = append(w.levels, walkLevel{
		h: start.H, start: start.Start, end: lenAdd(start.Start, r.S.size(start.H)), alias: alias, visible: true,
		index: start.Index, after: start.Index + 1 + r.S.visibleDescendants(start.H),
	})
}

// Clear drops the tree. It keeps the buffers unless they are larger than given.
func (w *Walk) Clear(maxLevels, maxKept int) {
	w.r = NodeReader{}
	clear(w.levels[:cap(w.levels)])
	w.levels, w.kept = w.levels[:0], w.kept[:0]
	if cap(w.levels) > maxLevels {
		w.levels = nil
	}
	if cap(w.kept) > maxKept {
		w.kept, w.moved = nil, nil
	}
}

// oddExtent reports an extent that C's range checks can treat differently from its
// bytes: see View.Odd.
func oddExtent(start, end Length) bool {
	return end.row|end.col == 0 && end.bytes != 0 || start.bytes == math.MaxUint32 || start.row == math.MaxUint32
}

// Start reports the start node, which the walk must be on.
func (w *Walk) Start(v *View) {
	l, s := &w.levels[0], w.r.S
	n := Node{H: l.h, Alias: l.alias}
	*v = View{
		StartByte: l.start.bytes, EndByte: l.end.bytes, Symbol: w.r.Symbol(n), Named: w.r.Named(n),
		Missing: s.missing(l.h), Children: s.VisibleChildCount(l.h) != 0, Odd: oddExtent(l.start, l.end),
	}
}

// Down goes to the first child (C ts_tree_cursor_goto_first_child_internal,
// C/tree_cursor.c:195).
func (w *Walk) Down(v *View) WalkStep {
	depth := len(w.levels)
	above := &w.levels[depth-1]
	h := above.h
	if h&1 != 0 {
		return WalkNone
	}
	s := w.r.S
	r := s.rec(h)
	if r.childCount == 0 || r.visibleChildCount == 0 {
		return WalkNone
	}
	if depth == cap(w.levels) {
		w.levels = append(w.levels, walkLevel{})
		above = &w.levels[depth-1]
	} else {
		w.levels = w.levels[:depth+1]
	}
	l := &w.levels[depth]
	l.kids, l.list = s.kidSpan(r.childrenStart, r.childCount), r.childrenStart
	l.prod = s.recMeta(h).productionID
	l.seq = w.r.seqOf(l.prod)
	l.first(above)
	if above.visible {
		l.vis, l.named, l.visAll, l.namedAll = 0, 0, r.visibleChildCount, r.namedChildCount
	} else { // the children of a hidden node take its place
		l.vis, l.named = above.vis-r.visibleChildCount, above.named-r.namedChildCount
		l.visAll, l.namedAll = above.visAll, above.namedAll
	}
	step := w.scan(l, v)
	if step == WalkNone {
		w.levels = w.levels[:depth]
	}
	return step
}

// first puts l before the first child of the node on the level above.
func (l *walkLevel) first(above *walkLevel) {
	l.next, l.structural, l.end, l.after = 0, 0, above.start, above.index
	if above.visible {
		l.after++
	}
}

// Next goes to the next sibling (C ts_tree_cursor_goto_next_sibling_internal,
// C/tree_cursor.c:352), or if there is none to the visible parent (C
// ts_tree_cursor_goto_parent, C/tree_cursor.c:415). Of the parent it reports only
// the start byte. On the start node there is nothing to go to.
func (w *Walk) Next(v *View) WalkStep {
	for i := len(w.levels) - 1; i > 0; {
		l := &w.levels[i]
		if l.vis < l.visAll && int(l.next) < len(l.kids) {
			if step := w.scan(l, v); step != WalkNone {
				w.levels = w.levels[:i+1]
				return step
			}
		}
		i--
		if above := &w.levels[i]; above.visible {
			w.levels = w.levels[:i+1]
			v.StartByte = above.start.bytes
			return WalkParent
		}
	}
	return WalkNone
}

// scan goes to the next child of a list that is visible or has visible nodes below
// it (C ts_tree_cursor_child_iterator_next, C/tree_cursor.c:65).
func (w *Walk) scan(l *walkLevel, v *View) WalkStep {
	s := w.r.S
	pos, structural := l.end, l.structural
	for i := int(l.next); i < len(l.kids); i++ {
		h := l.kids[i]
		var end Length
		var sym Symbol
		var visible, named, extra, missing bool
		var below, namedBelow, descendants uint32
		if h&1 != 0 {
			if i > 0 {
				pos = lenAdd(pos, s.padding(h))
			}
			size := uint32(h >> 56)
			end = Length{bytes: pos.bytes + size, row: pos.row, col: pos.col + size}
			sym = Symbol(h>>8) & 0xff
			visible, named = uint64(h)&inlVisible != 0, uint64(h)&inlNamed != 0
			extra, missing = uint64(h)&inlExtra != 0, uint64(h)&inlMissing != 0
		} else {
			r := s.rec(h)
			if i > 0 {
				pos = lenAdd(pos, r.padding)
			}
			end = lenAdd(pos, r.size)
			sym = r.symbol
			visible, named = r.flags&heapVisible != 0, r.flags&heapNamed != 0
			extra, missing = r.flags&heapExtra != 0, r.flags&heapMissing != 0
			if r.childCount != 0 {
				below, namedBelow, descendants = r.visibleChildCount, r.namedChildCount, r.visibleDescendantCount
			}
		}
		var alias Symbol
		if !extra {
			if int(structural) < len(l.seq) {
				if alias = l.seq[structural]; alias != 0 {
					sym, visible, named = alias, true, w.r.meta(alias).Named
				}
			}
			structural++
		}
		if !visible && below == 0 {
			pos = end
			continue
		}
		l.h, l.start, l.end = h, pos, end
		l.next, l.structural, l.kept = uint32(i)+1, structural, 0
		l.alias, l.visible, l.extra = alias, visible, extra
		l.index = l.after
		l.after += descendants
		v.StartByte, v.EndByte, v.Symbol, v.Named, v.Missing = pos.bytes, end.bytes, sym, named, missing
		v.Children, v.Odd = below != 0, oddExtent(pos, end)
		if visible {
			l.after++
			l.vis++
			if named {
				l.named++
			}
			return WalkVisible
		}
		l.vis += below
		l.named += namedBelow
		return WalkHidden
	}
	return WalkNone
}

// Goto goes to the visible node with the given Node.Index, or reports that there is none at
// or below the start node (C ts_tree_cursor_goto_descendant, C/tree_cursor.c:426). It then
// is on some other node. Where C reads a list of children from its start, Goto goes on from
// where the walk is in it, so visits in document order take no longer than one walk.
func (w *Walk) Goto(index uint32) bool {
	top := len(w.levels) - 1
	if top < 0 || index < w.levels[0].index || index >= w.levels[0].after {
		return false
	}
	for index < w.levels[top].index || index >= w.levels[top].after {
		top--
	}
	var v View
	step := WalkVisible
	if list := top + 1; list < len(w.levels) && index >= w.levels[list].after {
		w.levels = w.levels[:list+1]
		step = w.scan(&w.levels[list], &v)
	} else {
		w.levels = w.levels[:list]
	}
	for step != WalkNone {
		switch l := &w.levels[len(w.levels)-1]; {
		case index >= l.after:
			step = w.scan(l, &v)
		case l.visible && l.index == index:
			return true
		default:
			step = w.Down(&v)
		}
	}
	return false
}

// FirstChild goes to the first visible child of the current node (C ts_tree_cursor_goto_first_child,
// C/tree_cursor.c:213), or stays and reports that there is none.
func (w *Walk) FirstChild() bool {
	var v View
	return w.visible(w.Down(&v))
}

// NextSibling goes to the next visible sibling of the current visible node (C
// ts_tree_cursor_goto_next_sibling, C/tree_cursor.c:356). If there is none, the walk is on the
// visible parent afterwards.
func (w *Walk) NextSibling() bool {
	var v View
	return w.visible(w.Next(&v))
}

// visible goes down from a hidden node to the first visible one, and reports whether the walk
// is on a visible node that is not the parent.
func (w *Walk) visible(step WalkStep) bool {
	for step == WalkHidden {
		var v View
		step = w.Down(&v)
	}
	return step == WalkVisible
}

// Siblings calls visit for the visible nodes in the child list that holds the current node,
// which is below the start node: for all children of its visible parent, unless hidden nodes
// hold some of them. The walk stays where it is.
func (w *Walk) Siblings(visit func(index uint32, h Handle, start Length)) {
	top := len(w.levels) - 1
	l := w.levels[top]
	l.first(&w.levels[top-1])
	var v View
	for step := w.scan(&l, &v); step != WalkNone; step = w.scan(&l, &v) {
		if step == WalkVisible {
			visit(l.index, l.h, l.start)
		}
	}
}

// Index returns Node.Index of the current node.
func (w *Walk) Index() uint32 { return w.levels[len(w.levels)-1].index }

// ParentIndex returns Node.Index of the visible parent. The walk must be below the start node.
func (w *Walk) ParentIndex() uint32 { return w.levels[w.parent()].index }

// Named reports whether the current visible node is named.
func (w *Walk) Named() bool {
	l := &w.levels[len(w.levels)-1]
	return w.r.Named(Node{H: l.h, Alias: l.alias})
}

// AtStart reports whether the walk is on the start node.
func (w *Walk) AtStart() bool { return len(w.levels) == 1 }

// parent returns the index of the level that is on the visible parent.
func (w *Walk) parent() int { return w.above(len(w.levels) - 1) }

func (w *Walk) above(level int) int {
	for level--; !w.levels[level].visible; level-- {
	}
	return level
}

// Level returns the level of the current node. The start node is on level 0. Each level
// below that has a child of the node on the level above it, which can be hidden.
func (w *Walk) Level() int { return len(w.levels) - 1 }

// Above returns the visible node above the one on a level, which is not 0, and the level
// of that node. Only H and Alias of it are set.
func (w *Walk) Above(level int) (Node, int) {
	level = w.above(level)
	return Node{H: w.levels[level].h, Alias: w.levels[level].alias}, level
}

// Range returns where the current node starts and ends.
func (w *Walk) Range() (start, end Length) {
	l := &w.levels[len(w.levels)-1]
	return l.start, l.end
}

// ParentRange returns where the visible parent (C ts_tree_cursor_parent_node,
// C/tree_cursor.c:637) starts and ends. The start node has none.
func (w *Walk) ParentRange() (start, end Length, ok bool) {
	if w.AtStart() {
		return Length{}, Length{}, false
	}
	l := &w.levels[w.parent()]
	return l.start, l.end, true
}

// ParentIsError reports whether the visible parent is an error node.
func (w *Walk) ParentIsError() bool {
	if w.AtStart() {
		return false
	}
	l := &w.levels[w.parent()]
	return w.r.IsError(Node{H: l.h, Alias: l.alias})
}

// Handle returns the record of the current node.
func (w *Walk) Handle() Handle { return w.levels[len(w.levels)-1].h }

// endsStatus reports whether the levels that C ts_tree_cursor_current_status
// (C/tree_cursor.c:506) looks at end below l. C asks the metadata of an alias here,
// and shows every aliased node elsewhere.
func (w *Walk) endsStatus(l *walkLevel) bool {
	return l.visible && (l.alias == 0 || w.r.meta(l.alias).Visible)
}

// LaterSiblings reports whether visible nodes, and named ones, follow the current
// visible node below its visible parent (has_later_siblings and
// has_later_named_siblings of C ts_tree_cursor_current_status, C/tree_cursor.c:506).
func (w *Walk) LaterSiblings() (later, named bool) {
	l := &w.levels[len(w.levels)-1]
	if t := w.r.T; t == nil || t.Base == nil || !t.Base.hiddenAlias {
		return l.vis < l.visAll, l.named < l.namedAll
	}
	return w.scanLaterSiblings()
}

// scanLaterSiblings is LaterSiblings as C finds it. The counts of a record include
// every aliased child, so they serve only when all aliases are visible symbols.
func (w *Walk) scanLaterSiblings() (later, named bool) {
	s, top := w.r.S, len(w.levels)-1
	for i := top; i > 0; i-- {
		l := &w.levels[i]
		if i != top && w.endsStatus(l) {
			break
		}
		structural := int(l.structural)
		for _, h := range l.kids[l.next:] {
			visible, isNamed := s.visible(h), s.named(h)
			if !s.extra(h) {
				if structural < len(l.seq) && l.seq[structural] != 0 {
					m := w.r.meta(l.seq[structural])
					visible, isNamed = m.Visible, m.Named
				}
				structural++
			}
			if !visible {
				if s.VisibleChildCount(h) == 0 {
					continue
				}
				isNamed = s.NamedChildCount(h) > 0
			}
			if later = true; isNamed {
				return true, true
			}
		}
	}
	return later, false
}

// Field returns the field of the current node, and whether a later sibling can have
// it too (field_id and can_have_later_siblings_with_this_field of C
// ts_tree_cursor_current_status, C/tree_cursor.c:600).
func (w *Walk) Field() (field uint16, again bool) {
	top := len(w.levels) - 1
	for i := top; i > 0; i-- {
		l := &w.levels[i]
		if i != top && w.endsStatus(l) {
			break
		}
		if w.r.laterAtLevel(fieldLevel{l.prod, int(l.structural) - 1, l.extra}, &field) {
			again = true
		}
	}
	return field, again
}

// HiddenSymbols appends the symbol of the current node and those of the hidden nodes
// between it and its visible parent, which can be supertypes
// (C/tree_cursor.c:549).
func (w *Walk) HiddenSymbols(dst []Symbol) []Symbol {
	top := len(w.levels) - 1
	for i := top; i > 0; i-- {
		l := &w.levels[i]
		if i != top && w.endsStatus(l) {
			break
		}
		dst = append(dst, w.r.Symbol(Node{H: l.h, Alias: l.alias}))
	}
	return dst
}

// Keep records the current visible node, so that a caller can have it after the walk went
// on. It returns the number of the node in this record, which Kept takes. The start node is
// number 0.
func (w *Walk) Keep() uint32 { return w.keep(len(w.levels) - 1) }

// KeepParent is Keep for the visible parent.
func (w *Walk) KeepParent() uint32 { return w.keep(w.parent()) }

func (w *Walk) keep(level int) uint32 {
	l := &w.levels[level]
	if level != 0 && l.kept == 0 {
		w.kept = append(w.kept, Kept{list: l.list, index: l.next - 1})
		l.kept = uint32(len(w.kept) - 1)
		k := &w.kept[l.kept]
		k.Parent = w.Read(level, &k.Node)
	}
	return l.kept
}

// Read sets n to the visible node on a level below the start node, as NodeReader.Child
// gives it, and returns Node.Index of its visible parent.
func (w *Walk) Read(level int, n *Node) (parent uint32) {
	l := &w.levels[level]
	// Field by field: scan has often just stored these so, and a wider load waits for that.
	n.Start.bytes, n.Start.row, n.Start.col = l.start.bytes, l.start.row, l.start.col
	n.H, n.Alias, n.Ordinal, n.Index, n.Field, n.CField = l.h, l.alias, l.vis-1, l.index, 0, 0
	above := w.above(level)
	var in Inherited
	for i := above + 1; i < level; i++ {
		hidden := &w.levels[i]
		in = w.r.PassHidden(in, hidden.prod, int(hidden.structural)-1, hidden.h)
	}
	w.r.SetInherited(n, in, l.prod, int(l.structural)-1) // an extra counts as the child before it, as in NodeReader.Child
	return w.levels[above].index
}

// Kept returns the node that Keep gave a number. The pointer is good until the next
// Keep or Forget.
func (w *Walk) Kept(id uint32) *Kept { return &w.kept[id] }

// SameSlot reports whether two kept nodes are one node in C, where the id of a node is
// the address of the slot that holds it (C/node.c:20).
func (w *Walk) SameSlot(a, b uint32) bool {
	x, y := &w.kept[a], &w.kept[b]
	return x.Node.H == y.Node.H && x.list == y.list && x.index == y.index && x.Node.Start == y.Node.Start && x.Node.Alias == y.Node.Alias
}

// KeptCount returns how many nodes are recorded, the start node included.
func (w *Walk) KeptCount() int { return len(w.kept) }

// MarkNone takes back every Mark.
func (w *Walk) MarkNone() {
	if cap(w.moved) < len(w.kept) {
		w.moved = make([]uint32, cap(w.kept))
	}
	w.moved = w.moved[:len(w.kept)]
	clear(w.moved)
}

// Mark says that the caller still needs a kept node after the next Forget. Call MarkNone
// before the first Mark.
func (w *Walk) Mark(id uint32) { w.moved[id] = 1 }

// Forget drops the kept nodes that are not marked and numbers the others again;
// Moved gives their new numbers.
func (w *Walk) Forget() {
	n := uint32(1)
	for id := 1; id < len(w.kept); id++ {
		if w.moved[id] != 0 {
			w.kept[n], w.moved[id] = w.kept[id], n
			n++
		}
	}
	w.moved[0] = 0
	w.kept = w.kept[:n]
	for i := range w.levels {
		l := &w.levels[i]
		l.kept = w.moved[l.kept]
	}
}

// Moved returns the number that a marked node has after Forget.
func (w *Walk) Moved(id uint32) uint32 { return w.moved[id] }
