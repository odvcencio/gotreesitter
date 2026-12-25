package overlay

// Every tree is that of a fresh parse of the document's bytes, whatever
// the versions before it, and a parser that panicked or failed is not
// used again.
//
// C's incremental parse of the three JavaScript texts below ends in
// another tree than its fresh parse of the last text; see
// TestCcoreIncrementalFreshWitnessMatchesC in
// cgo_harness/ccore_incremental_fresh_witness_c_test.go, which uses the
// same texts.

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

const fpJSRoot = "const a = `x${b + `y${c}`}z`;\nlet r = /ab+c\\/[/]/gi.test(s)\nlet d = a / b / c\nfunction f(x) {\n  return\n  x\n}\nclass K extends B {\n  #p = 1;\n  static async *g() { yield* this.#p; }\n  get v() { return this?.#p ?? 0 }\n}\nconst o = { a, b: [1, 2], ...c, [d]: () => ({}) };\nlabel: for (const k of o) { if (k) continue label; }\nconst el = <div className=\"x\">{a}<br/></div>;\n// comment\n/* block */\nexport default o\n"

const fpJSChild = "const a = `x${b + `y${c}`}z`;\nlet r = /ab+c\\/[/]/gi.test(s)\nlet d = a //* b / c\nfunction f(x) {\n  return\n  x\n}\nclass K extends B {\n  #p = 1;\n  #p = 1;\n  static async *g() { yield* this.#p; }\n  get v() { return this?.#p ?? 0 }\n}\nconst o = { a, b: [1, 2], ...c, [d]: () => ({}) };\nlabel: for (const k of o) { if (k) continue label; }\nconst el = <div className=\"x\">{a}<br/></div>;\n// comment\n/* block */\nexport default o\n"

const fpJSGrand = "const a = `x${b + `y${c}`}z`;\nlet r = /ab+c\\/[/]/gi.test(s)\nlet d = a //* b / c\nfunction f(x) {\n  return\n  x\n}\nclass K extends B {\n  #p = 1;\n  #p = 1;\n  static async *g() { yield* this.#p; }\n  get v() { return this?.#p ?? 0 }\n}\nconst o = { a, b:[1, 2], ...c, [d]: () => ({}) };\nlabel: for (const k of o) { if (k) continue label; }\nconst el = <div className=\"x\">{a}<br/></div>;\n// comment\n/* block */\nexport default o\n"

// fpFreshSExpr parses source with a new parser (a fresh parse via the
// public API) and returns the root S-expression and its error flag.
func fpFreshSExpr(lang *gotreesitter.Language, source []byte) (string, bool, error) {
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(source)
	if err != nil {
		return "", false, err
	}
	if tree == nil {
		return "", false, fmt.Errorf("fresh parse returned a nil tree")
	}
	defer tree.Release()
	root := tree.RootNode()
	if root == nil {
		return "", false, fmt.Errorf("fresh parse returned a nil root")
	}
	return root.SExpr(lang), root.HasError(), nil
}

// fpNodeSig returns a preorder signature of every node in tree as
// "depth:symbol:startByte:endByte;". S-expressions hide byte
// extents, so equality tests use this signature alongside the
// S-expression to catch extent-only divergences.
func fpNodeSig(tree *gotreesitter.Tree) (string, error) {
	if tree == nil {
		return "", fmt.Errorf("nil tree")
	}
	root := tree.RootNode()
	if root == nil {
		return "", fmt.Errorf("nil root")
	}
	var b strings.Builder
	type fpItem struct {
		node  *gotreesitter.Node
		depth int
	}
	stack := []fpItem{{node: root}}
	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n := it.node
		fmt.Fprintf(&b, "%d:%d:%d:%d;", it.depth, n.Symbol(), n.StartByte(), n.EndByte())
		for i := n.ChildCount() - 1; i >= 0; i-- {
			child := n.Child(i)
			if child == nil {
				fmt.Fprintf(&b, "%d:nil;", it.depth+1)
				continue
			}
			stack = append(stack, fpItem{node: child, depth: it.depth + 1})
		}
	}
	return b.String(), nil
}

// fpFreshNodeSig parses source fresh and returns its node signature.
func fpFreshNodeSig(lang *gotreesitter.Language, source []byte) (string, error) {
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(source)
	if err != nil {
		return "", err
	}
	if tree == nil {
		return "", fmt.Errorf("fresh parse returned a nil tree")
	}
	defer tree.Release()
	return fpNodeSig(tree)
}

func fpSExpr(lang *gotreesitter.Language, tree *gotreesitter.Tree) (string, bool, error) {
	if tree == nil {
		return "", false, fmt.Errorf("nil tree")
	}
	root := tree.RootNode()
	if root == nil {
		return "", false, fmt.Errorf("nil root")
	}
	return root.SExpr(lang), root.HasError(), nil
}

// fpRun runs fn in a goroutine under a deadline, so a hung parse
// fails the test instead of hanging it. fn must report failures as
// errors rather than calling t.Fatal, which is main-goroutine only.
func fpRun[T any](t *testing.T, timeout time.Duration, fn func() (T, error)) T {
	t.Helper()
	type outcome struct {
		result T
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := fn()
		done <- outcome{result: result, err: err}
	}()
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("%s: %v", t.Name(), out.err)
		}
		return out.result
	case <-time.After(timeout):
		t.Fatalf("%s: exceeded %s deadline", t.Name(), timeout)
	}
	var zero T
	return zero
}

// fpFirstDiff describes the first differing byte of a and b, for
// failure messages only.
func fpFirstDiff(a, b string) string {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	snip := func(s string) string {
		lo := i - 20
		if lo < 0 {
			lo = 0
		}
		hi := i + 40
		if hi > len(s) {
			hi = len(s)
		}
		if lo > len(s) {
			lo = len(s)
		}
		return s[lo:hi]
	}
	return fmt.Sprintf("first diff at byte %d (lengths %d vs %d): %q vs %q", i, len(a), len(b), snip(a), snip(b))
}

// fpStep is one version of the chain: the S-expression and the node
// signature of its tree, and those of a fresh parse.
type fpStep struct {
	sexpr, freshSExpr string
	sig, freshSig     string
	hasError          bool
}

// fpChain puts each text into a fork of the layer before and reads its
// tree. It returns the steps, and the changed ranges and the counts of
// the last layer.
func fpChain(texts ...string) (steps []fpStep, ranges []gotreesitter.Range, stats Stats, err error) {
	lang := grammars.JavascriptLanguage()
	var layers []*Layer
	defer func() {
		for _, l := range layers {
			l.Close()
		}
	}()
	current := New()
	layers = append(layers, current)
	for i, text := range texts {
		if i > 0 {
			if current, err = current.Fork(); err != nil {
				return nil, nil, stats, fmt.Errorf("fork %d: %w", i, err)
			}
			layers = append(layers, current)
		}
		if err = current.Put("w.js", Document{Language: lang, Source: []byte(text)}); err != nil {
			return nil, nil, stats, fmt.Errorf("put %d: %w", i, err)
		}
		tree, err := current.Tree("w.js")
		if err != nil {
			return nil, nil, stats, fmt.Errorf("tree %d: %w", i, err)
		}
		var step fpStep
		if step.sexpr, step.hasError, err = fpSExpr(lang, tree); err != nil {
			return nil, nil, stats, fmt.Errorf("sexpr %d: %w", i, err)
		}
		if step.sig, err = fpNodeSig(tree); err != nil {
			return nil, nil, stats, fmt.Errorf("node sig %d: %w", i, err)
		}
		if step.freshSExpr, _, err = fpFreshSExpr(lang, []byte(text)); err != nil {
			return nil, nil, stats, fmt.Errorf("fresh parse %d: %w", i, err)
		}
		if step.freshSig, err = fpFreshNodeSig(lang, []byte(text)); err != nil {
			return nil, nil, stats, fmt.Errorf("fresh node sig %d: %w", i, err)
		}
		steps = append(steps, step)
	}
	ranges, err = current.ChangedRanges("w.js")
	return steps, ranges, current.Stats(), err
}

// TestEveryStepIsAFreshParse: root, child and grand each equal a fresh
// parse, by S-expression and by the symbol and extent of every node
// (S-expressions alone hide a difference in extent), although child and
// grand are derived.
func TestEveryStepIsAFreshParse(t *testing.T) {
	type result struct {
		steps  []fpStep
		ranges []gotreesitter.Range
		stats  Stats
	}
	got := fpRun(t, 30*time.Second, func() (result, error) {
		steps, ranges, stats, err := fpChain(fpJSRoot, fpJSChild, fpJSGrand)
		return result{steps, ranges, stats}, err
	})
	names := [3]string{"root", "child", "grand"}
	for i, step := range got.steps {
		if step.hasError {
			t.Errorf("%s: tree has a syntax error, want clean", names[i])
		}
		if step.sexpr != step.freshSExpr {
			t.Errorf("%s: tree differs from fresh parse: %s", names[i], fpFirstDiff(step.sexpr, step.freshSExpr))
		}
		if step.sig != step.freshSig {
			t.Errorf("%s: node extents differ from fresh parse: %s", names[i], fpFirstDiff(step.sig, step.freshSig))
		}
	}
	if want := (Stats{Fresh: 1, Incremental: 2}); got.stats != want {
		t.Errorf("stats = %+v, want %+v", got.stats, want)
	}
	// The child -> grand step deletes the space at byte 245, so there
	// is a sorted, in-bounds range touching that deletion point.
	touches := false
	for i, r := range got.ranges {
		if r.EndByte < r.StartByte || int(r.EndByte) > len(fpJSGrand) {
			t.Errorf("range %d %+v out of bounds for %d-byte grand text", i, r, len(fpJSGrand))
		}
		if i > 0 && r.StartByte < got.ranges[i-1].EndByte {
			t.Errorf("ranges not sorted/disjoint: %v", got.ranges)
		}
		if r.StartByte <= 245 && 245 <= r.EndByte {
			touches = true
		}
	}
	if !touches {
		t.Errorf("ChangedRanges(grand) = %v, want a range touching byte 245", got.ranges)
	}
}

// TestBaseWithErrorIsParsedFresh (review3 MINOR 5): a clean edit on
// a base whose tree has a syntax error is parsed fresh, not derived.
// The tree equality alone would also hold for a reparse fallback, so
// the stats pin the direct fresh path: Fresh counts both parses and
// neither Incremental nor Reparsed may move. Without the MINOR 5
// rule the derivation is kept and Stats.Incremental rises.
func TestBaseWithErrorIsParsedFresh(t *testing.T) {
	type result struct {
		baseHasError  bool
		childHasError bool
		child         string
		fresh         string
		stats         Stats
	}
	got := fpRun(t, 30*time.Second, func() (result, error) {
		lang := grammars.JavascriptLanguage()
		baseSrc := []byte("let x = ;\n")
		childSrc := []byte("let x = 1;\n")
		freshChild, _, ferr := fpFreshSExpr(lang, childSrc)
		if ferr != nil {
			return result{}, fmt.Errorf("fresh child parse: %w", ferr)
		}
		base := New()
		defer base.Close()
		if err := base.Put("x.js", Document{Language: lang, Source: baseSrc}); err != nil {
			return result{}, fmt.Errorf("put base: %w", err)
		}
		baseTree, err := base.Tree("x.js")
		if err != nil {
			return result{}, fmt.Errorf("base tree: %w", err)
		}
		_, baseHasError, serr := fpSExpr(lang, baseTree)
		if serr != nil {
			return result{}, serr
		}
		child, err := base.Fork()
		if err != nil {
			return result{}, fmt.Errorf("fork: %w", err)
		}
		defer child.Close()
		if err := child.Put("x.js", Document{Language: lang, Source: childSrc}); err != nil {
			return result{}, fmt.Errorf("put child: %w", err)
		}
		childTree, err := child.Tree("x.js")
		if err != nil {
			return result{}, fmt.Errorf("child tree: %w", err)
		}
		sexpr, childHasError, serr := fpSExpr(lang, childTree)
		if serr != nil {
			return result{}, serr
		}
		return result{baseHasError: baseHasError, childHasError: childHasError, child: sexpr, fresh: freshChild, stats: child.Stats()}, nil
	})
	if !got.baseHasError {
		t.Fatalf("base tree has no syntax error; the MINOR 5 fixture stopped exercising the rule")
	}
	if got.childHasError {
		t.Errorf("child tree has a syntax error, want the clean fresh parse")
	}
	if got.child != got.fresh {
		t.Errorf("child tree differs from fresh parse: %s", fpFirstDiff(got.child, got.fresh))
	}
	if got.stats.Fresh != 2 || got.stats.Incremental != 0 || got.stats.Reparsed != 0 {
		t.Errorf("stats = %+v, want Fresh=2 Incremental=0 Reparsed=0 (derived from the error base or reparsed instead of parsed fresh)", got.stats)
	}
}

// TestPooledParserDroppedOnPanicOrError (review3 MINOR 8): a pooled
// parser returns to the pool only on a normal, error-free parse. A
// parse drawn from the pool panics (injected TokenSource factory)
// or returns an error (factory error), and its parser must be
// dropped; a normal parse must return its parser. The test asserts
// on the unexported parserReturned/parserDropped counters on
// sharedState, not on which parser sync.Pool hands back: sync.Pool
// drops puts at random in race builds, so observing identity
// through the pool flakes about half the time under -race.
func TestPooledParserDroppedOnPanicOrError(t *testing.T) {
	type result struct {
		normalReturned uint64
		normalDropped  uint64
		panicReturned  uint64
		panicDropped   uint64
		panicAbnormal  bool
		errorReturned  uint64
		errorDropped   uint64
		errorAbnormal  bool
		detail         string
	}
	got := fpRun(t, 30*time.Second, func() (result, error) {
		lang := grammars.JavascriptLanguage()
		src := []byte("let x = 1;\n")
		doc := Document{Language: lang, Source: src}

		// Normal return: the parser is returned to the pool.
		sNormal := newSharedState()
		tree, err := sNormal.parseFresh(doc)
		if tree != nil {
			tree.Release()
		}
		normalReturned := sNormal.parserReturned.Load()
		normalDropped := sNormal.parserDropped.Load()
		if err != nil {
			return result{}, fmt.Errorf("normal parse: %w", err)
		}

		// Panic inside the parse (via the TokenSource factory):
		// the parser must be dropped, never Put back.
		sPanic := newSharedState()
		panicDoc := doc
		panicDoc.TokenSource = func([]byte) (gotreesitter.TokenSource, error) {
			panic("fp injected token source panic")
		}
		var recovered any
		var panicErr error
		func() {
			defer func() { recovered = recover() }()
			_, panicErr = sPanic.parseFresh(panicDoc)
		}()
		panicReturned := sPanic.parserReturned.Load()
		panicDropped := sPanic.parserDropped.Load()

		// Error return: the parser must likewise be dropped.
		sError := newSharedState()
		errorDoc := doc
		errorDoc.TokenSource = func([]byte) (gotreesitter.TokenSource, error) {
			return nil, errors.New("fp injected token source error")
		}
		_, errError := sError.parseFresh(errorDoc)
		errorReturned := sError.parserReturned.Load()
		errorDropped := sError.parserDropped.Load()

		return result{
			normalReturned: normalReturned,
			normalDropped:  normalDropped,
			panicReturned:  panicReturned,
			panicDropped:   panicDropped,
			panicAbnormal:  recovered != nil || panicErr != nil,
			errorReturned:  errorReturned,
			errorDropped:   errorDropped,
			errorAbnormal:  errError != nil,
			detail:         fmt.Sprintf("panic recovered=%v panicErr=%v factoryErr=%v", recovered != nil, panicErr, errError),
		}, nil
	})
	t.Logf("pool scenario: %s", got.detail)
	if got.normalReturned != 1 || got.normalDropped != 0 {
		t.Errorf("normal parse counters returned=%d dropped=%d, want returned=1 dropped=0: normal parse did not return its parser to the pool", got.normalReturned, got.normalDropped)
	}
	if !got.panicAbnormal {
		t.Errorf("panicking token source factory produced neither a panic nor an error; fixture stopped exercising the rule")
	}
	if got.panicReturned != 0 || got.panicDropped != 1 {
		t.Errorf("panicking parse counters returned=%d dropped=%d, want returned=0 dropped=1: parser that panicked mid-parse was returned to the pool", got.panicReturned, got.panicDropped)
	}
	if !got.errorAbnormal {
		t.Errorf("error token source factory produced no error; fixture stopped exercising the rule")
	}
	if got.errorReturned != 0 || got.errorDropped != 1 {
		t.Errorf("error parse counters returned=%d dropped=%d, want returned=0 dropped=1: parser whose parse returned an error was returned to the pool", got.errorReturned, got.errorDropped)
	}
}
