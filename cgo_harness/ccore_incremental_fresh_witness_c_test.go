//go:build cgo && treesitter_c_parity

package cgoharness

// Differential witness for incremental parses that differ from a fresh parse
// of the same final text, with no syntax error on either side. For each
// witness, Go and pinned C each parse the base text fresh, apply the same
// edits step by step (each step edits the old tree, then reparses
// incrementally with that edited old tree), and finally parse the final text
// fresh. The test logs, per witness, whether incremental equals fresh within
// Go, within C, across the two engines incrementally, and across the two
// engines freshly. It fails when the fresh trees disagree (the witness
// then proves nothing), when the incremental trees disagree (Go's
// incremental result must equal C's), or when whether incremental equals
// fresh differs between Go and C. An incremental parse that differs from a
// fresh parse is pinned C's behaviour for these inputs, and the test pins
// that Go does the same when it goes through the whole text as C does.
//
// The parser as shipped tries a local reparse first. That one must do what the
// design asks for text without an error: give the tree of a fresh parse. So the
// second run fails when Go's incremental tree differs from its fresh tree. The
// parse/edit idioms follow ccore_route_edits_c_test.go
// (ccoreChainProbe and TestCcoreRouteOverlayPaddingEditsMatchC).
//
// Witness A (make): base makeBase below, one insertion of ")" at byte 37
// (row 2, column 14), giving makeFinal below (the same text with ")"
// after "$^" on the third line).
//
// Witness B (javascript): root/child/grand and the edits below are copied
// exactly from the witness JSON for this task (keys root, child, grand,
// step1, step2; edits applied in the listed order). Step 1 inserts the
// duplicate "  #p = 1;\n" line at byte 129 and "/*" at byte 71, turning root
// into child; step 2 deletes the space at byte 245, turning child into
// grand. The replacement strings in ccoreIncFreshEditSpec are the bytes
// themselves (for example "/*" for the byte-71 insertion); the walker below
// checks them against the version texts, the edit points (via
// ccorePointAt), and the next version before any parse.

import (
	"fmt"
	"testing"
	"time"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind/bindtest"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// ccoreIncFreshNode is one visible node in preorder: kind name, byte span,
// and whether it is named.
type ccoreIncFreshNode struct {
	kind  string
	start uint32
	end   uint32
	named bool
}

func (n ccoreIncFreshNode) String() string {
	return fmt.Sprintf("%q [%d,%d) named=%t", n.kind, n.start, n.end, n.named)
}

func ccoreIncFreshGoNodes(root *g.Node, lang *g.Language) []ccoreIncFreshNode {
	if root == nil {
		return nil
	}
	out := []ccoreIncFreshNode{{kind: root.Type(lang), start: root.StartByte(), end: root.EndByte(), named: root.IsNamed()}}
	for i := 0; i < root.ChildCount(); i++ {
		child := root.Child(i)
		if child == nil {
			out = append(out, ccoreIncFreshNode{kind: "<nil>"})
			continue
		}
		out = append(out, ccoreIncFreshGoNodes(child, lang)...)
	}
	return out
}

func ccoreIncFreshCNodes(root *sitter.Node) []ccoreIncFreshNode {
	if root == nil {
		return nil
	}
	out := []ccoreIncFreshNode{{kind: root.Kind(), start: uint32(root.StartByte()), end: uint32(root.EndByte()), named: root.IsNamed()}}
	for i := 0; i < int(root.ChildCount()); i++ {
		child := root.Child(uint(i))
		if child == nil {
			out = append(out, ccoreIncFreshNode{kind: "<nil>"})
			continue
		}
		out = append(out, ccoreIncFreshCNodes(child)...)
	}
	return out
}

// ccoreIncFreshCompare reports whether two preorder node lists are equal and,
// when they are not, describes the first differing node on each side.
func ccoreIncFreshCompare(a, b []ccoreIncFreshNode) (bool, string) {
	limit := len(a)
	if len(b) < limit {
		limit = len(b)
	}
	for i := 0; i < limit; i++ {
		if a[i] != b[i] {
			return false, fmt.Sprintf("first differing node at index %d: %s vs %s (lengths %d vs %d)", i, a[i], b[i], len(a), len(b))
		}
	}
	if len(a) != len(b) {
		sa, sb := "<end>", "<end>"
		if limit < len(a) {
			sa = a[limit].String()
		}
		if limit < len(b) {
			sb = b[limit].String()
		}
		return false, fmt.Sprintf("first differing node at index %d: %s vs %s (lengths %d vs %d)", limit, sa, sb, len(a), len(b))
	}
	return true, ""
}

// ccoreIncFreshEditSpec pairs an edit (byte offsets and points) with the
// replacement bytes it inserts between StartByte and NewEndByte, so the test
// can check the edit against the version texts before parsing.
type ccoreIncFreshEditSpec struct {
	edit        *bindtest.Edit
	replacement string
}

type ccoreIncFreshWitnessSpec struct {
	name     string
	cName    string
	goLang   *g.Language
	versions []string // versions[i+1] is versions[i] after steps[i]
	steps    [][]ccoreIncFreshEditSpec
}

type ccoreIncFreshResult struct {
	name          string
	goIncremental []ccoreIncFreshNode
	goFresh       []ccoreIncFreshNode
	cIncremental  []ccoreIncFreshNode
	cFresh        []ccoreIncFreshNode
}

func ccoreIncFreshRunAll(witnesses []ccoreIncFreshWitnessSpec) ([]ccoreIncFreshResult, error) {
	results := make([]ccoreIncFreshResult, 0, len(witnesses))
	for _, w := range witnesses {
		r, err := ccoreIncFreshRunWitness(w)
		if err != nil {
			return results, err
		}
		results = append(results, r)
	}
	return results, nil
}

func ccoreIncFreshRunWitness(spec ccoreIncFreshWitnessSpec) (ccoreIncFreshResult, error) {
	result := ccoreIncFreshResult{name: spec.name}
	if spec.goLang == nil {
		return result, fmt.Errorf("%s: Go language is nil (missing language)", spec.name)
	}
	if len(spec.versions) == 0 || len(spec.steps) != len(spec.versions)-1 {
		return result, fmt.Errorf("%s: %d versions but %d steps", spec.name, len(spec.versions), len(spec.steps))
	}
	versions := make([][]byte, len(spec.versions))
	for i, v := range spec.versions {
		versions[i] = []byte(v)
	}
	// Check every edit against the texts before parsing: applying the
	// step's edits (in listed order) to versions[i] must give
	// versions[i+1], with the points ccorePointAt computes.
	for stepIdx, edits := range spec.steps {
		cur := versions[stepIdx]
		for _, es := range edits {
			e := es.edit
			if e == nil {
				return result, fmt.Errorf("%s step %d: nil edit", spec.name, stepIdx)
			}
			if e.StartByte > e.OldEndByte || e.NewEndByte < e.StartByte || int(e.OldEndByte) > len(cur) {
				return result, fmt.Errorf("%s step %d: bad edit [%d,%d)->%d for %d-byte text", spec.name, stepIdx, e.StartByte, e.OldEndByte, e.NewEndByte, len(cur))
			}
			if e.NewEndByte-e.StartByte != uint32(len(es.replacement)) {
				return result, fmt.Errorf("%s step %d: edit [%d,%d)->%d does not match replacement %q", spec.name, stepIdx, e.StartByte, e.OldEndByte, e.NewEndByte, es.replacement)
			}
			sr, sc := ccorePointAt(cur, int(e.StartByte))
			oldR, oldC := ccorePointAt(cur, int(e.OldEndByte))
			if sr != e.StartRow || sc != e.StartCol || oldR != e.OldEndRow || oldC != e.OldEndCol {
				return result, fmt.Errorf("%s step %d: edit start/old-end points (%d,%d)/(%d,%d) do not match text points (%d,%d)/(%d,%d)", spec.name, stepIdx, e.StartRow, e.StartCol, e.OldEndRow, e.OldEndCol, sr, sc, oldR, oldC)
			}
			next := make([]byte, 0, len(cur)-int(e.OldEndByte-e.StartByte)+len(es.replacement))
			next = append(next, cur[:int(e.StartByte)]...)
			next = append(next, es.replacement...)
			next = append(next, cur[int(e.OldEndByte):]...)
			nr, nc := ccorePointAt(next, int(e.NewEndByte))
			if nr != e.NewEndRow || nc != e.NewEndCol {
				return result, fmt.Errorf("%s step %d: edit new-end point (%d,%d) does not match text point (%d,%d)", spec.name, stepIdx, e.NewEndRow, e.NewEndCol, nr, nc)
			}
			cur = next
		}
		if string(cur) != string(versions[stepIdx+1]) {
			return result, fmt.Errorf("%s step %d: edits give %q, want version %d %q", spec.name, stepIdx, cur, stepIdx+1, versions[stepIdx+1])
		}
	}

	cLang, err := ParityCLanguage(spec.cName)
	if err != nil {
		return result, fmt.Errorf("%s: C language %q unavailable: %v", spec.name, spec.cName, err)
	}
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cLang); err != nil {
		return result, fmt.Errorf("%s: set C language %q: %v", spec.name, spec.cName, err)
	}
	gp := g.NewParser(spec.goLang)
	final := versions[len(versions)-1]

	// Go incremental: fresh base parse, then per step edit the old tree
	// with every edit of the step and ParseIncremental the next version.
	goTree, err := gp.Parse(versions[0])
	if err != nil || goTree == nil {
		return result, fmt.Errorf("%s: Go parse of base text: %v", spec.name, err)
	}
	for stepIdx, edits := range spec.steps {
		for _, es := range edits {
			e := es.edit
			gedit := g.InputEdit{
				StartByte: e.StartByte, OldEndByte: e.OldEndByte, NewEndByte: e.NewEndByte,
				StartPoint:  g.Point{Row: e.StartRow, Column: e.StartCol},
				OldEndPoint: g.Point{Row: e.OldEndRow, Column: e.OldEndCol},
				NewEndPoint: g.Point{Row: e.NewEndRow, Column: e.NewEndCol},
			}
			goTree.Edit(gedit)
		}
		next, err := gp.ParseIncremental(versions[stepIdx+1], goTree)
		if err != nil || next == nil {
			goTree.Release()
			return result, fmt.Errorf("%s: Go incremental parse of step %d: %v", spec.name, stepIdx, err)
		}
		if next != goTree {
			goTree.Release()
		}
		goTree = next
	}
	if goTree.RootNode() == nil {
		goTree.Release()
		return result, fmt.Errorf("%s: Go incremental tree has no root", spec.name)
	}
	result.goIncremental = ccoreIncFreshGoNodes(goTree.RootNode(), spec.goLang)
	goTree.Release()

	// Go fresh parse of the final text.
	goFreshTree, err := gp.Parse(final)
	if err != nil || goFreshTree == nil {
		return result, fmt.Errorf("%s: Go fresh parse of final text: %v", spec.name, err)
	}
	if goFreshTree.RootNode() == nil {
		goFreshTree.Release()
		return result, fmt.Errorf("%s: Go fresh tree has no root", spec.name)
	}
	result.goFresh = ccoreIncFreshGoNodes(goFreshTree.RootNode(), spec.goLang)
	goFreshTree.Release()

	// C incremental: same shape with the pinned C parser.
	cTree := cp.Parse(versions[0], nil)
	if cTree == nil || cTree.RootNode() == nil {
		return result, fmt.Errorf("%s: C parse of base text returned no tree/root", spec.name)
	}
	for stepIdx, edits := range spec.steps {
		for _, es := range edits {
			cTree.Edit(ccoreSitterEdit(es.edit))
		}
		cn := cp.Parse(versions[stepIdx+1], cTree)
		if cn == nil || cn.RootNode() == nil {
			cTree.Close()
			return result, fmt.Errorf("%s: C incremental parse of step %d returned no tree/root", spec.name, stepIdx)
		}
		cTree.Close()
		cTree = cn
	}
	result.cIncremental = ccoreIncFreshCNodes(cTree.RootNode())
	cTree.Close()

	// C fresh parse of the final text.
	cFreshTree := cp.Parse(final, nil)
	if cFreshTree == nil || cFreshTree.RootNode() == nil {
		return result, fmt.Errorf("%s: C fresh parse of final text returned no tree/root", spec.name)
	}
	result.cFresh = ccoreIncFreshCNodes(cFreshTree.RootNode())
	cFreshTree.Close()

	return result, nil
}

func TestCcoreIncrementalFreshWitnessMatchesC(t *testing.T) {
	defer ccoreRouteCertify(t)()

	jsRoot := "const a = `x${b + `y${c}`}z`;\nlet r = /ab+c\\/[/]/gi.test(s)\nlet d = a / b / c\nfunction f(x) {\n  return\n  x\n}\nclass K extends B {\n  #p = 1;\n  static async *g() { yield* this.#p; }\n  get v() { return this?.#p ?? 0 }\n}\nconst o = { a, b: [1, 2], ...c, [d]: () => ({}) };\nlabel: for (const k of o) { if (k) continue label; }\nconst el = <div className=\"x\">{a}<br/></div>;\n// comment\n/* block */\nexport default o\n"
	jsChild := "const a = `x${b + `y${c}`}z`;\nlet r = /ab+c\\/[/]/gi.test(s)\nlet d = a //* b / c\nfunction f(x) {\n  return\n  x\n}\nclass K extends B {\n  #p = 1;\n  #p = 1;\n  static async *g() { yield* this.#p; }\n  get v() { return this?.#p ?? 0 }\n}\nconst o = { a, b: [1, 2], ...c, [d]: () => ({}) };\nlabel: for (const k of o) { if (k) continue label; }\nconst el = <div className=\"x\">{a}<br/></div>;\n// comment\n/* block */\nexport default o\n"
	jsGrand := "const a = `x${b + `y${c}`}z`;\nlet r = /ab+c\\/[/]/gi.test(s)\nlet d = a //* b / c\nfunction f(x) {\n  return\n  x\n}\nclass K extends B {\n  #p = 1;\n  #p = 1;\n  static async *g() { yield* this.#p; }\n  get v() { return this?.#p ?? 0 }\n}\nconst o = { a, b:[1, 2], ...c, [d]: () => ({}) };\nlabel: for (const k of o) { if (k) continue label; }\nconst el = <div className=\"x\">{a}<br/></div>;\n// comment\n/* block */\nexport default o\n"

	makeBase := "CC := gcc\nall: a.o b.o\n\t]CC) -o $@ $^\n%.o: \\\n%.c\n\t$(CC) -c $< \\\n\t  -O2\nifeq ($(X),1)\nY = 2\nendif\n.PHONY: all\n"
	makeFinal := "CC := gcc\nall: a.o b.o\n\t]CC) -o $@ $^)\n%.o: \\\n%.c\n\t$(CC) -c $< \\\n\t  -O2\nifeq ($(X),1)\nY = 2\nendif\n.PHONY: all\n"

	witnesses := []ccoreIncFreshWitnessSpec{
		{
			name:     "make",
			cName:    "make",
			goLang:   grammars.MakeLanguage(),
			versions: []string{makeBase, makeFinal},
			steps: [][]ccoreIncFreshEditSpec{
				{
					{
						edit:        &bindtest.Edit{StartByte: 37, OldEndByte: 37, NewEndByte: 38, StartRow: 2, StartCol: 14, OldEndRow: 2, OldEndCol: 14, NewEndRow: 2, NewEndCol: 15},
						replacement: ")",
					},
				},
			},
		},
		{
			name:     "javascript",
			cName:    "javascript",
			goLang:   grammars.JavascriptLanguage(),
			versions: []string{jsRoot, jsChild, jsGrand},
			steps: [][]ccoreIncFreshEditSpec{
				{
					{
						edit:        &bindtest.Edit{StartByte: 129, OldEndByte: 129, NewEndByte: 139, StartRow: 8, StartCol: 0, OldEndRow: 8, OldEndCol: 0, NewEndRow: 9, NewEndCol: 0},
						replacement: "  #p = 1;\n",
					},
					{
						edit:        &bindtest.Edit{StartByte: 71, OldEndByte: 71, NewEndByte: 73, StartRow: 2, StartCol: 11, OldEndRow: 2, OldEndCol: 11, NewEndRow: 2, NewEndCol: 13},
						replacement: "/*",
					},
				},
				{
					{
						edit:        &bindtest.Edit{StartByte: 245, OldEndByte: 246, NewEndByte: 245, StartRow: 13, StartCol: 17, OldEndRow: 13, OldEndCol: 18, NewEndRow: 13, NewEndCol: 17},
						replacement: "",
					},
				},
			},
		},
	}

	for _, wholeText := range []bool{true, false} {
		name := "as shipped"
		if wholeText {
			name = "whole text"
		}
		t.Run(name, func(t *testing.T) {
			defer bind.ShortcutOff(bind.ShortcutOff(wholeText))
			ccoreIncFreshCheck(t, witnesses, wholeText)
		})
	}
}

// ccoreIncFreshCheck runs the witnesses and compares their trees. likeC tells whether Go's
// incremental tree must be that of C, right or wrong, or that of a fresh parse.
func ccoreIncFreshCheck(t *testing.T, witnesses []ccoreIncFreshWitnessSpec, likeC bool) {
	t.Helper()
	type outcome struct {
		results []ccoreIncFreshResult
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		results, err := ccoreIncFreshRunAll(witnesses)
		done <- outcome{results: results, err: err}
	}()
	var results []ccoreIncFreshResult
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("incremental/fresh witness could not be run: %v", out.err)
		}
		results = out.results
	case <-time.After(60 * time.Second):
		t.Fatalf("%s: exceeded 60s deadline", t.Name())
	}
	if len(results) != len(witnesses) {
		t.Fatalf("%d results for %d witnesses", len(results), len(witnesses))
	}

	for _, r := range results {
		if len(r.goIncremental) == 0 || len(r.goFresh) == 0 || len(r.cIncremental) == 0 || len(r.cFresh) == 0 {
			t.Errorf("%s: empty tree node list: go incremental=%d go fresh=%d c incremental=%d c fresh=%d", r.name, len(r.goIncremental), len(r.goFresh), len(r.cIncremental), len(r.cFresh))
			continue
		}

		goEqFresh, goEqFreshDiff := ccoreIncFreshCompare(r.goIncremental, r.goFresh)
		t.Logf("%s: go incremental == go fresh: %t", r.name, goEqFresh)
		if !goEqFresh {
			t.Logf("%s: go incremental == go fresh first differing node: %s", r.name, goEqFreshDiff)
		}

		cEqFresh, cEqFreshDiff := ccoreIncFreshCompare(r.cIncremental, r.cFresh)
		t.Logf("%s: c incremental == c fresh: %t", r.name, cEqFresh)
		if !cEqFresh {
			t.Logf("%s: c incremental == c fresh first differing node: %s", r.name, cEqFreshDiff)
		}

		goIncEqCInc, goIncEqCIncDiff := ccoreIncFreshCompare(r.goIncremental, r.cIncremental)
		t.Logf("%s: go incremental == c incremental: %t", r.name, goIncEqCInc)
		if !goIncEqCInc {
			t.Logf("%s: go incremental == c incremental first differing node: %s", r.name, goIncEqCIncDiff)
			if likeC {
				t.Errorf("%s: go incremental == c incremental is false: %s", r.name, goIncEqCIncDiff)
			}
		}

		goFreshEqCFresh, goFreshEqCFreshDiff := ccoreIncFreshCompare(r.goFresh, r.cFresh)
		t.Logf("%s: go fresh == c fresh: %t", r.name, goFreshEqCFresh)
		if !goFreshEqCFresh {
			t.Logf("%s: go fresh == c fresh first differing node: %s", r.name, goFreshEqCFreshDiff)
			t.Errorf("%s: go fresh == c fresh is false: %s", r.name, goFreshEqCFreshDiff)
		}

		switch {
		case !likeC && !goEqFresh:
			t.Errorf("%s: go incremental == go fresh is false: %s", r.name, goEqFreshDiff)
		case likeC && goEqFresh != cEqFresh:
			t.Errorf("%s: (go incremental == go fresh) is %t but (c incremental == c fresh) is %t", r.name, goEqFresh, cEqFresh)
		}
	}
}
