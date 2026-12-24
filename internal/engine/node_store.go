package engine

import (
	"sync"
	"sync/atomic"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// nodeStore holds the Nodes below the root of a tree. A Node is made when somebody asks for
// it, and is from then on the one for its place in the tree. The store finds it by
// ccore.Node.Index.
//
// treeOwner.mu guards making Nodes and bringing them up to date. Finding one takes no lock, and
// neither does making one from places that a nodeMaker took under the lock. So a new Node
// becomes the one for its Index only by a CompareAndSwap from 0: see publish.
//
// The Nodes are in blocks and name each other by number, so a caller that holds a Node of a
// released tree keeps one block and no more.
type nodeStore struct {
	pages []atomic.Pointer[nodePage] // [Index / len(nodePage)] -> the places of those Nodes
	spare []nodePage
	used  int // how many pages there are, spare ones included
	nodes blockList[Node]
	kids  blockList[atomic.Uint32] // see Node.kids and childList
	made  int64                    // how many Nodes are new since the last unlockNodes

	walk      *ccore.Walk // finds nodes of the core by Index
	walkEdits uint32      // treeOwner.nodeEdits of the tree that walk is in
}

// nodePage has the place of a Node in nodeStore.nodes, or 0 for a Node that does not exist.
type nodePage [128]atomic.Uint32

// nodeWalks keeps the walks of released trees. A new one is small (1 KiB), because a tree
// keeps its walk until Release.
var nodeWalks = sync.Pool{New: func() any { return ccore.NewWalk(8) }}

const maxNodeWalkLevels = 128 // 16 KiB

// blockList holds values that do not move. A place is the number of a block and, in the low
// bits, the place in it. Block 0 does not exist, so that no value has the place 0.
type blockList[T any] struct {
	blocks atomic.Pointer[[][]T] // with room for more blocks
	local  [][]T                 // same slice as blocks, accessed only under treeOwner.mu
	last   uint32                // the number of the last block
	spare  []T                   // the free end of the last block
	next   uint32                // the place of spare[0]
}

const (
	placeBits    = 9
	maxNodeBlock = 128
	maxKidBlock  = 1 << placeBits // only a longer child list has a larger block, for itself
)

// at returns the value at a place that the caller read from an atomic, or made.
func (l *blockList[T]) at(place uint32) *T {
	return &(*l.blocks.Load())[place>>placeBits][place&(1<<placeBits-1)]
}

// run returns the values from a place to the end of its block.
func (l *blockList[T]) run(place uint32) []T {
	return (*l.blocks.Load())[place>>placeBits][place&(1<<placeBits-1):]
}

// atLocked returns the value at a place while holding treeOwner.mu.
func (l *blockList[T]) atLocked(place uint32) *T {
	return &l.local[place>>placeBits][place&(1<<placeBits-1)]
}

// runLocked returns the values from a place to the end of its block while holding treeOwner.mu.
func (l *blockList[T]) runLocked(place uint32) []T {
	return l.local[place>>placeBits][place&(1<<placeBits-1):]
}

// take gives out n values next to each other. The blocks double up to limit, so that a tree of
// which somebody reads one node does not pay for a hundred.
func (l *blockList[T]) take(n, limit int) (values []T, place uint32) {
	if n > len(l.spare) {
		block := make([]T, max(n, min(limit, 4<<min(l.last, 7))))
		blocks := l.local
		l.last++
		if int(l.last) >= len(blocks) {
			grown := make([][]T, 2*len(blocks)+4)
			copy(grown, blocks)
			grown[l.last] = block
			l.local = grown
			l.blocks.Store(&grown)
		} else {
			l.local[l.last] = block
		}
		l.spare, l.next = block, l.last<<placeBits
	}
	values, place = l.spare[:n:n], l.next
	l.spare, l.next = l.spare[n:], l.next+uint32(n)
	return values, place
}

// giveBack takes back the values from a place on, which take gave out and nobody used. It
// leaves them if something behind them was given out since.
func (l *blockList[T]) giveBack(place uint32, n int) {
	if place+uint32(n) == l.next {
		l.spare, l.next = l.runLocked(place), place
	}
}

// place returns where the Node with an Index is, or 0.
func (s *nodeStore) place(index uint32) uint32 {
	number := index / uint32(len(nodePage{}))
	if uint64(number) >= uint64(len(s.pages)) {
		return 0
	}
	page := s.pages[number].Load()
	if page == nil {
		return 0
	}
	return page[index%uint32(len(page))].Load()
}

// slotLocked returns the index-table slot for index, allocating a page if needed.
// The caller must hold treeOwner.mu.
func (s *nodeStore) slotLocked(index uint32) *atomic.Uint32 {
	number := index / uint32(len(nodePage{}))
	page := s.pages[number].Load()
	if page == nil {
		if len(s.spare) == 0 {
			s.spare = make([]nodePage, max(1, min(s.used, len(s.pages)-s.used)))
			s.used += len(s.spare)
		}
		page, s.spare = &s.spare[0], s.spare[1:]
		s.pages[number].Store(page)
	}
	return &page[index%uint32(len(page))]
}

// nodeAt returns the Node with an Index if it exists.
func (o *treeOwner) nodeAt(index uint32) *Node {
	if index == 0 {
		return o.root
	}
	s := o.nodes.Load()
	if s == nil {
		return nil
	}
	place := s.place(index)
	if place == 0 {
		return nil
	}
	return s.nodes.at(place)
}

// lockNodes returns the store for a change, and makes it for the first Node below the root.
// The tree must be alive.
func (o *treeOwner) lockNodes() *nodeStore {
	o.mu.Lock()
	s := o.nodesLocal
	if s == nil {
		count := 1 + uint64(o.rd.S.VisibleDescendants(o.root.val.H))
		s = &nodeStore{pages: make([]atomic.Pointer[nodePage], (count+uint64(len(nodePage{}))-1)/uint64(len(nodePage{})))}
		o.nodesLocal = s
		o.nodes.Store(s)
	}
	return s
}

func (o *treeOwner) unlockNodes(s *nodeStore) {
	made := s.made
	s.made = 0
	o.mu.Unlock()
	ccoreCount(&ccoreViewsMade, made)
}

// publish makes the Node at a place the one for its slot. It returns the Node that the slot
// has then, and its place: another goroutine can have been faster.
func (s *nodeStore) publish(slot *atomic.Uint32, n *Node, place uint32) (*Node, uint32) {
	if slot.CompareAndSwap(0, place) {
		return n, place
	}
	place = slot.Load()
	return s.nodes.at(place), place
}

// newLocked returns a new Node and its place. The caller fills in val and up, and then
// publishes the Node.
func (o *treeOwner) newLocked(s *nodeStore) (*Node, uint32) {
	nodes, place := s.nodes.take(1, maxNodeBlock)
	n := &nodes[0]
	n.owner, n.edits = o, o.nodeEdits
	s.made++
	return n, place
}

// placeLocked returns the Node and place for c, which a reader gave as a child of the node
// with the Index up. It makes that Node if it does not exist.
func (o *treeOwner) placeLocked(s *nodeStore, c *ccore.Node, up uint32) (*Node, uint32) {
	slot := s.slotLocked(c.Index)
	if place := slot.Load(); place != 0 {
		return s.nodes.atLocked(place), place
	}
	n, place := o.newLocked(s)
	n.val, n.up = *c, up
	return s.publish(slot, n, place)
}

// nodeOf returns the Node for c, which a reader gave as a child of the node with the Index up.
func (o *treeOwner) nodeOf(c *ccore.Node, up uint32) *Node {
	if n := o.nodeAt(c.Index); n != nil {
		return n
	}
	s := o.lockNodes()
	n, _ := o.placeLocked(s, c, up)
	o.unlockNodes(s)
	return n
}

// nodeFor returns the Node with an Index, for a caller that has no core node for it.
func (o *treeOwner) nodeFor(index uint32) *Node {
	n := o.nodeAt(index)
	if n != nil || !o.isLiveCore() {
		return n
	}
	s := o.lockNodes()
	if walk := o.walkLocked(s); walk.Goto(index) {
		n, _ = o.hereLocked(s, walk)
	}
	o.unlockNodes(s)
	return n
}

// hereLocked is placeLocked for the node that walk is on, which is below the root.
func (o *treeOwner) hereLocked(s *nodeStore, walk *ccore.Walk) (*Node, uint32) {
	slot := s.slotLocked(walk.Index())
	if place := slot.Load(); place != 0 {
		return s.nodes.atLocked(place), place
	}
	n, place := o.newLocked(s)
	n.up = walk.Read(walk.Level(), &n.val)
	return s.publish(slot, n, place)
}

// nodeMaker makes Nodes for one query run. It takes the lock of the tree only for a new page
// and for places, of which it gets more each time. So a query that returns thousands of nodes
// takes the lock a few times, and one that stops early leaves no more places unused than it
// used.
type nodeMaker struct {
	o      *treeOwner
	s      *nodeStore
	page   *nodePage // the page with number, or nil before the first Node
	number uint32
	first  uint32 // the place of nodes[0]
	nodes  []Node // the places that it took last
	used   int    // how many of them are Nodes by now
	taken  int    // how many places it took in all
}

// slot returns the slot of an Index, which is not 0.
func (m *nodeMaker) slot(index uint32) *atomic.Uint32 {
	number, i := index/uint32(len(nodePage{})), index%uint32(len(nodePage{}))
	if m.page == nil || m.number != number {
		m.turn(index)
	}
	return &m.page[i]
}

// turn goes to the page of an Index.
func (m *nodeMaker) turn(index uint32) {
	m.number = index / uint32(len(nodePage{}))
	if m.s != nil {
		if m.page = m.s.pages[m.number].Load(); m.page != nil {
			return
		}
	}
	m.s = m.o.lockNodes()
	m.s.slotLocked(index)
	m.page = m.s.pages[m.number].Load()
	m.o.unlockNodes(m.s)
}

// spare returns a Node that nobody has yet. The caller fills in val and up, and then calls
// publish. The caller must have called slot before.
func (m *nodeMaker) spare() *Node {
	if m.used == len(m.nodes) {
		m.take()
	}
	return &m.nodes[m.used]
}

// take gets as many places as it got before in all, but not more than the last block has left:
// blockList.take would leave those out for a new block.
func (m *nodeMaker) take() {
	m.o.lockNodes()
	n := max(1, min(m.taken, maxNodeBlock))
	if left := len(m.s.nodes.spare); left != 0 {
		n = min(n, left)
	}
	m.nodes, m.first = m.s.nodes.take(n, maxNodeBlock)
	m.o.unlockNodes(m.s)
	m.used, m.taken = 0, m.taken+n
	for i := range m.nodes {
		m.nodes[i].owner, m.nodes[i].edits = m.o, m.o.nodeEdits
	}
}

// publish returns the Node for a slot, which is n unless another goroutine was faster.
func (m *nodeMaker) publish(slot *atomic.Uint32, n *Node) *Node {
	if !slot.CompareAndSwap(0, m.first+uint32(m.used)) {
		return m.s.nodes.at(slot.Load())
	}
	m.used++
	ccoreCount(&ccoreViewsMade, 1)
	return n
}

// finish gives back the places that are left. It is for the end of a run; one that stops
// earlier keeps them.
func (m *nodeMaker) finish() {
	left := len(m.nodes) - m.used
	if left == 0 {
		return
	}
	m.o.mu.Lock()
	if m.s == m.o.nodesLocal {
		m.s.nodes.giveBack(m.first+uint32(m.used), left)
	}
	m.o.mu.Unlock()
	m.nodes = m.nodes[:m.used]
}

// next returns the sibling after n. It comes right after n and all that is below n.
func (o *treeOwner) next(n *Node) (next *Node) {
	if n.val.Index == 0 || !o.isLiveCore() {
		return nil
	}
	index := n.val.Index + 1 + o.rd.S.VisibleDescendants(n.core().H)
	if next = o.nodeAt(index); next != nil {
		if next.up != n.up {
			return nil
		}
		return next
	}
	if index > o.rd.S.VisibleDescendants(o.root.core().H) {
		return nil
	}
	s := o.lockNodes()
	if walk := o.walkLocked(s); walk.Goto(n.val.Index) && walk.NextSibling() {
		next, _ = o.hereLocked(s, walk)
	}
	o.unlockNodes(s)
	return next
}

// prev returns the sibling before n. What comes right before n is the last node below that
// sibling, or the sibling itself, or for a first child the parent.
func (o *treeOwner) prev(n *Node) *Node {
	index := n.val.Index - 1
	if n.val.Index == 0 || index == n.up || !o.isLiveCore() {
		return nil
	}
	prev := o.nodeAt(index)
	for prev != nil && prev.up != n.up {
		prev = o.nodeAt(prev.up)
	}
	if prev != nil {
		return prev
	}
	s := o.lockNodes()
	if walk := o.walkLocked(s); walk.Goto(index) {
		for walk.ParentIndex() != n.up {
			walk.Goto(walk.ParentIndex())
		}
		prev, _ = o.hereLocked(s, walk)
	}
	o.unlockNodes(s)
	return prev
}

// walkLocked returns a walk through the tree as it is after the last edit. The walk keeps its
// place from one use to the next, so that Nodes in document order cost one walk in all.
func (o *treeOwner) walkLocked(s *nodeStore) *ccore.Walk {
	if s.walk == nil || s.walkEdits != o.nodeEdits {
		if s.walk == nil {
			s.walk = nodeWalks.Get().(*ccore.Walk)
		}
		s.walk.Reset(o.rd, o.root.val)
		s.walkEdits = o.nodeEdits
	}
	return s.walk
}

// childList says which children of a node a number counts.
type childList int

const (
	allChildren childList = iota
	namedChildren
)

// kid returns what child returned before, or nil.
func (n *Node) kid(c ccore.Node, i uint32, of childList) *Node {
	o := n.owner
	count := o.rd.ChildCount(c)
	if of == namedChildren {
		count = o.rd.NamedChildCount(c)
	}
	if i >= count {
		return nil
	}
	if of == allChildren && i == 0 {
		return o.nodeAt(c.Index + 1)
	}
	at := n.kids[of].Load()
	if at == 0 {
		return nil
	}
	s := o.nodes.Load()
	if s == nil {
		return nil
	}
	place := s.kids.run(at)[i].Load()
	if place == 0 {
		return nil
	}
	return s.nodes.at(place)
}

// child returns the i-th child of n, or its i-th named child. It goes on from the child before
// that one if it can, and sweeps backwards in one pass when reverse iteration is detected:
// then a loop over all children in either order takes linear time, however long the list is.
func (n *Node) child(c ccore.Node, i uint32, of childList) *Node {
	o := n.owner
	count := o.rd.ChildCount(c)
	if of == namedChildren {
		count = o.rd.NamedChildCount(c)
	}
	if i >= count {
		return nil
	}
	if of == allChildren && i == 0 {
		if kid := o.nodeAt(c.Index + 1); kid != nil {
			return kid
		}
		s := o.lockNodes()
		if place := s.place(c.Index + 1); place != 0 {
			res := s.nodes.atLocked(place)
			o.unlockNodes(s)
			return res
		}
		if k, ok := o.coreChild(c, 0, allChildren); ok {
			res, _ := o.placeLocked(s, &k, c.Index)
			o.unlockNodes(s)
			return res
		}
		o.unlockNodes(s)
		return nil
	}
	at := n.kids[of].Load()
	if at != 0 {
		if s := o.nodes.Load(); s == nil {
			return nil
		} else if place := s.kids.run(at)[i].Load(); place != 0 {
			return s.nodes.at(place)
		}
	}
	s := o.lockNodes()
	if at == 0 {
		at = n.kids[of].Load()
		if at == 0 {
			_, at = s.kids.take(int(count), maxKidBlock)
			n.kids[of].Store(at)
		}
	}
	kids := s.kids.runLocked(at)
	if place := kids[i].Load(); place != 0 {
		res := s.nodes.atLocked(place)
		o.unlockNodes(s)
		return res
	}
	var res *Node
	var place uint32
	if i >= 4 {
		if prev := kids[i-1].Load(); prev != 0 {
			walk := o.walkLocked(s)
			ok := walk.Goto(s.nodes.atLocked(prev).val.Index) && walk.NextSibling()
			for ok && of == namedChildren && !walk.Named() {
				ok = walk.NextSibling()
			}
			if ok {
				res, place = o.hereLocked(s, walk)
			}
		} else if i+3 < count && kids[i+1].Load() != 0 && kids[i+2].Load() != 0 && kids[i+3].Load() != 0 {
			var scratch [16]ccore.Node
			all := o.rd.Children(c, scratch[:0])
			var j uint32
			for idx := range all {
				if of == namedChildren && !o.rd.Named(all[idx]) {
					continue
				}
				if j > i {
					break
				}
				if of == allChildren && j == 0 {
					o.placeLocked(s, &all[idx], c.Index)
				} else if kids[j].Load() == 0 {
					node, p := o.placeLocked(s, &all[idx], c.Index)
					kids[j].Store(p)
					if j == i {
						res = node
					}
				}
				j++
			}
			o.unlockNodes(s)
			return res
		} else if k, ok := o.coreChild(c, i, of); ok {
			res, place = o.placeLocked(s, &k, c.Index)
		}
	} else if k, ok := o.coreChild(c, i, of); ok {
		res, place = o.placeLocked(s, &k, c.Index)
	}
	if place != 0 {
		kids[i].Store(place)
	}
	o.unlockNodes(s)
	return res
}

// coreChild finds the i-th child of c, or its i-th named child, from c alone.
func (o *treeOwner) coreChild(c ccore.Node, i uint32, of childList) (ccore.Node, bool) {
	if of == allChildren {
		return o.rd.Child(c, i)
	}
	k, found, quirk := o.rd.NamedChildChecked(c, i)
	if !quirk {
		return k, found
	}
	// When an anonymous visible child holds named descendants, C's numbering can
	// step below it; the public API selects named direct visible children in order.
	var scratch [16]ccore.Node
	for _, kid := range o.rd.Children(c, scratch[:0]) {
		if o.rd.Named(kid) {
			if i == 0 {
				return kid, true
			}
			i--
		}
	}
	return ccore.Node{}, false
}

// children returns all children of n.
func (o *treeOwner) children(n *Node) []*Node {
	c := *n.core()
	count := o.rd.ChildCount(c)
	if count == 0 {
		return nil
	}
	out := make([]*Node, count)
	index := c.Index + 1
	for i := range out { // as long as they exist
		kid := o.nodeAt(index)
		if kid == nil {
			break
		}
		out[i] = kid
		index += 1 + o.rd.S.VisibleDescendants(kid.core().H)
	}
	if out[count-1] != nil {
		return out
	}
	var scratch [16]ccore.Node
	s := o.lockNodes()
	for i, kid := range o.rd.Children(c, scratch[:0]) {
		if out[i] == nil {
			out[i], _ = o.placeLocked(s, &kid, c.Index)
		}
	}
	o.unlockNodes(s)
	return out
}

// refresh brings n up to date after Tree.Edit. An edit keeps the shape of the tree, so every
// node keeps its Index; its record and its start can change. The other Nodes in the child list
// that holds n come up to date too: so reading all of them costs the length of the list, in any
// order.
func (o *treeOwner) refresh(n *Node) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if n.edits == o.nodeEdits || !o.isLiveCore() {
		return
	}
	h, start := o.root.val.H, o.root.val.Start
	if n.val.Index != 0 {
		s := o.nodesLocal
		walk := o.walkLocked(s)
		if !walk.Goto(n.val.Index) {
			return
		}
		h = walk.Handle()
		start, _ = walk.Range()
		refreshed := int64(0)
		walk.Siblings(func(index uint32, h ccore.Handle, start ccore.Length) {
			place := s.place(index)
			if place == 0 {
				return
			}
			// Leave a Node alone that is up to date: another goroutine can be reading it.
			if kid := s.nodes.atLocked(place); kid.edits != o.nodeEdits {
				kid.val.H, kid.val.Start = h, start
				atomic.StoreUint32(&kid.edits, o.nodeEdits)
				refreshed++
			}
		})
		ccoreCount(&ccoreViewSparseMoved, refreshed)
	}
	if n.edits != o.nodeEdits { // a copy that the caller made of a Node
		n.val.H, n.val.Start = h, start
		atomic.StoreUint32(&n.edits, o.nodeEdits)
	}
}
