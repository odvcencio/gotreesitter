//lint:file-ignore SA1019 the test needs the deprecated gotreesitter.NewTree wrapper to reach the overlay route of Tree.Edit

package engine_test

import (
	"runtime"
	"strings"
	"testing"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// paddingMemoFindNthByType returns the n-th (0-based) node with typ in a
// preorder walk of root, or nil when there is no such node.
func paddingMemoFindNthByType(root *gts.Node, lang *gts.Language, typ string, n int) *gts.Node {
	var found *gts.Node
	seen := 0
	var walk func(node *gts.Node)
	walk = func(node *gts.Node) {
		if node == nil || found != nil {
			return
		}
		if node.Type(lang) == typ {
			if seen == n {
				found = node
				return
			}
			seen++
		}
		for i := 0; i < node.ChildCount(); i++ {
			walk(node.Child(i))
		}
	}
	walk(root)
	return found
}

// paddingMemoCoreTwoChanged applies edit to a fresh core parse of src in
// "[1, 2]" shape and reports HasChanges of the second number node. It is the
// C answer (through the core route) the overlay witnesses compare against.
func paddingMemoCoreTwoChanged(t *testing.T, lang *gts.Language, src []byte, edit gts.InputEdit) bool {
	t.Helper()
	tr, err := gts.NewParser(lang).Parse(src)
	if err != nil || tr == nil {
		t.Fatalf("core parse %q: %v", src, err)
	}
	defer tr.Release()
	_ = tr.RootNode()
	tr.Edit(edit)
	two := paddingMemoFindNthByType(tr.RootNode(), lang, "number", 1)
	if two == nil {
		t.Fatalf("core: second number node not found in %q after edit %+v", src, edit)
	}
	return two.HasChanges()
}

// Witness A (review MAJOR 2): an offset owner must use the visible rule, not
// a raw replay in unshifted coordinates. JSON "[1, 2]" shifted by 10, the
// space before "2" deleted at shifted bytes [13,14); node "2" must match the
// core route's answer for the same edit at [3,4).
func TestTreeEditOverlayPaddingOffsetOwnerWitness(t *testing.T) {
	lang := grammars.JsonLanguage()
	if lang == nil {
		t.Fatal("JsonLanguage() returned nil")
	}
	src := []byte("[1, 2]")

	coreEdit, _ := overlayPaddingEdit(src, 3, 4, "")
	want := paddingMemoCoreTwoChanged(t, lang, src, coreEdit)
	if !want {
		t.Fatalf("setup: core route reports \"2\" unchanged for edit [3,4), want changed")
	}

	tr, err := gts.NewParser(lang).Parse(src)
	if err != nil || tr == nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	defer tr.Release()
	off := tr.RootNodeWithOffset(10, gts.Point{Column: 10})
	if off == nil {
		t.Fatal("RootNodeWithOffset returned nil")
	}
	shiftedSrc := append([]byte(strings.Repeat(" ", 10)), src...)
	w := gts.NewTree(off, shiftedSrc, lang)
	defer w.Release()
	shiftedEdit, _ := overlayPaddingEdit(shiftedSrc, 13, 14, "")
	w.Edit(shiftedEdit)
	two := paddingMemoFindNthByType(w.RootNode(), lang, "number", 1)
	if two == nil {
		t.Fatalf("offset overlay: second number node not found in %q after edit %+v", shiftedSrc, shiftedEdit)
	}
	if got := two.HasChanges(); got != want {
		t.Errorf("offset owner: \"2\" HasChanges=%t, want %t (core route for [3,4))", got, want)
	}
}

// paddingMemoCoreArrayChanged applies edit to a fresh core parse of src and
// reports ("[" changed, "2" changed) for the array node in src.
func paddingMemoCoreArrayChanged(t *testing.T, lang *gts.Language, src []byte, edit gts.InputEdit) (bool, bool) {
	t.Helper()
	tr, err := gts.NewParser(lang).Parse(src)
	if err != nil || tr == nil {
		t.Fatalf("core parse %q: %v", src, err)
	}
	defer tr.Release()
	_ = tr.RootNode()
	tr.Edit(edit)
	arr := paddingMemoFindNthByType(tr.RootNode(), lang, "array", 0)
	if arr == nil || arr.ChildCount() == 0 {
		t.Fatalf("core: array node not found in %q after edit %+v", src, edit)
	}
	bracket := arr.Child(0)
	two := paddingMemoFindNthByType(arr, lang, "number", 1)
	if bracket == nil || bracket.Type(lang) != "[" || two == nil {
		t.Fatalf("core: \"[\" or \"2\" not found under array in %q after edit %+v", src, edit)
	}
	return bracket.HasChanges(), two.HasChanges()
}

// Witness B (review MAJOR 2): a subtree-rooted copy must use the visible
// rule. JSON {"a": [1, 2]}, NewTree(arrayNode).Copy(): deleting [9,10) must
// mark "2" changed; deleting [5,6) must mark "[" changed and "2" not
// changed. Both expectations are read from the core route in this test.
func TestTreeEditOverlayPaddingSubtreeCopyWitness(t *testing.T) {
	lang := grammars.JsonLanguage()
	if lang == nil {
		t.Fatal("JsonLanguage() returned nil")
	}
	src := []byte(`{"a": [1, 2]}`)
	cases := []struct {
		name   string
		start  int
		oldEnd int
	}{
		{name: "delete_space_before_two", start: 9, oldEnd: 10},
		{name: "delete_space_before_bracket", start: 5, oldEnd: 6},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			edit, _ := overlayPaddingEdit(src, tc.start, tc.oldEnd, "")
			wantBracket, wantTwo := paddingMemoCoreArrayChanged(t, lang, src, edit)

			tr, err := gts.NewParser(lang).Parse(src)
			if err != nil || tr == nil {
				t.Fatalf("parse %q: %v", src, err)
			}
			defer tr.Release()
			arr := paddingMemoFindNthByType(tr.RootNode(), lang, "array", 0)
			if arr == nil {
				t.Fatalf("setup: array node not found in %q", src)
			}
			w := gts.NewTree(arr, src, lang)
			c := w.Copy()
			if c == nil {
				t.Fatal("setup: NewTree(array).Copy() returned nil")
			}
			defer c.Release()
			c.Edit(edit)
			root := c.RootNode()
			if root == nil || root.ChildCount() == 0 {
				t.Fatalf("subtree copy: no children under copy root after edit [%d,%d)", tc.start, tc.oldEnd)
			}
			bracket := root.Child(0)
			two := paddingMemoFindNthByType(root, lang, "number", 1)
			if bracket == nil || bracket.Type(lang) != "[" || two == nil {
				t.Fatalf("subtree copy: \"[\" or \"2\" not found under copy root after edit [%d,%d)", tc.start, tc.oldEnd)
			}
			if got := bracket.HasChanges(); got != wantBracket {
				t.Errorf("edit [%d,%d): \"[\" HasChanges=%t, want %t (core route)", tc.start, tc.oldEnd, got, wantBracket)
			}
			if got := two.HasChanges(); got != wantTwo {
				t.Errorf("edit [%d,%d): \"2\" HasChanges=%t, want %t (core route)", tc.start, tc.oldEnd, got, wantTwo)
			}
		})
	}
}

// Deep-nesting memory regression (review BLOCKER 1): "[" x1000 + "1" +
// "]" x1000 (2001 bytes of JSON) must not retain a raw path per node.
// The bound below is three times the post-fix measurement for this exact
// edit+walk (26,985,472 allocated bytes); the same measurement on the
// pre-fix code allocated 303,162,768 bytes.
const (
	paddingMemoDeepMeasuredAlloc = uint64(26985472)
	paddingMemoDeepAllocBound    = uint64(80956416) // 3 * paddingMemoDeepMeasuredAlloc
)

func TestTreeEditOverlayPaddingDeepMemory(t *testing.T) {
	type result struct {
		alloc        uint64
		retained1000 int64
		retained2000 int64
		nodes        int
		err          string
	}
	done := make(chan result, 1)
	go func() {
		lang := grammars.JsonLanguage()
		if lang == nil {
			done <- result{err: "JsonLanguage() returned nil"}
			return
		}
		// measure builds the nested input at the given depth, edits and
		// walks it, and reports the transient allocation of the edit+walk
		// plus the heap retained after the walk. Retained is HeapAlloc
		// after two GCs with the tree still alive, minus the same reading
		// taken (after two GCs) before the tree was built. Linear growth
		// doubles retained heap from depth 1000 to 2000; a per-ancestor
		// path would quadruple it (the depths of the visited nodes sum
		// to about 1.5M levels at depth 1000 and about 6M at depth 2000),
		// so the caller bounds the ratio at 3.
		measure := func(depth int) (alloc uint64, retained int64, nodes int, errMsg string) {
			// Drain the core's global page pool before the baseline
			// reading. The pool's idle-page trim timer can drop pooled
			// pages between the before-build and after-walk HeapAlloc
			// readings, which would lower (even negate) the retained
			// heap; an empty pool has nothing to trim. This also makes
			// the reading independent of pages pooled by earlier tests.
			CcoreTestDrainPool(lang)
			src := []byte(strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth))
			runtime.GC()
			runtime.GC()
			var beforeBuild runtime.MemStats
			runtime.ReadMemStats(&beforeBuild)
			tr, err := gts.NewParser(lang).Parse(src)
			if err != nil || tr == nil {
				return 0, 0, 0, "parse deep JSON: " + errString(err)
			}
			defer tr.Release()
			root := tr.RootNode()
			if root == nil || root.HasError() {
				return 0, 0, 0, "parse deep JSON: nil/error root"
			}
			w := gts.NewTree(root, src, lang)
			defer w.Release()
			runtime.GC()
			var m0 runtime.MemStats
			runtime.ReadMemStats(&m0)
			edit := gts.InputEdit{StartByte: 1, OldEndByte: 1, NewEndByte: 2,
				StartPoint: gts.Point{Column: 1}, OldEndPoint: gts.Point{Column: 1}, NewEndPoint: gts.Point{Column: 2}}
			w.Edit(edit)
			stack := []*gts.Node{w.RootNode()}
			for len(stack) > 0 {
				n := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if n == nil {
					continue
				}
				nodes++
				_ = n.HasChanges()
				for i := n.ChildCount() - 1; i >= 0; i-- {
					stack = append(stack, n.Child(i))
				}
			}
			runtime.GC()
			runtime.GC()
			var m1 runtime.MemStats
			runtime.ReadMemStats(&m1)
			retained = int64(m1.HeapAlloc) - int64(beforeBuild.HeapAlloc)
			runtime.KeepAlive(w)
			runtime.KeepAlive(tr)
			return m1.TotalAlloc - m0.TotalAlloc, retained, nodes, ""
		}
		alloc, retained1000, nodes, errMsg := measure(1000)
		if errMsg != "" {
			done <- result{err: errMsg}
			return
		}
		_, retained2000, _, errMsg := measure(2000)
		if errMsg != "" {
			done <- result{err: errMsg}
			return
		}
		done <- result{alloc: alloc, retained1000: retained1000, retained2000: retained2000, nodes: nodes}
	}()
	select {
	case r := <-done:
		if r.err != "" {
			t.Fatal(r.err)
		}
		t.Logf("deep padding walk: nodes=%d allocated=%d bytes (bound %d = 3x post-fix measured %d)", r.nodes, r.alloc, paddingMemoDeepAllocBound, paddingMemoDeepMeasuredAlloc)
		if r.alloc > paddingMemoDeepAllocBound {
			t.Fatalf("deep padding edit+walk allocated %d bytes, bound %d (nodes=%d); raw paths must not be retained per node", r.alloc, paddingMemoDeepAllocBound, r.nodes)
		}
		t.Logf("deep padding retained heap: depth1000=%d bytes depth2000=%d bytes (bound: depth2000 <= 3*depth1000)", r.retained1000, r.retained2000)
		if r.retained1000 <= 0 || r.retained2000 > 3*r.retained1000 {
			t.Fatalf("deep padding retained heap grew too fast: depth1000=%d bytes depth2000=%d bytes, want depth2000 <= 3*depth1000; raw paths must not be retained per node", r.retained1000, r.retained2000)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("deep padding memory test exceeded its 60s deadline")
	}
}

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}
