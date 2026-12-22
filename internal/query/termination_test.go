package query

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

const terminationTestTimeout = 5 * time.Second

type compileTerminationResult struct {
	q        *Query
	err      *CompileError
	panicVal any
}

func compileWithTerminationTimeout(lang *Language, source string) compileTerminationResult {
	ch := make(chan compileTerminationResult, 1)
	go func() {
		var res compileTerminationResult
		defer func() {
			if r := recover(); r != nil {
				res.panicVal = r
				res.q = nil
				res.err = nil
			}
			ch <- res
		}()
		res.q, res.err = Compile(lang, source)
	}()
	select {
	case res := <-ch:
		return res
	case <-time.After(terminationTestTimeout):
		return compileTerminationResult{panicVal: "timeout"}
	}
}

func buildFromASTWithTerminationTimeout(lang *Language, captures []string, patterns []LowerPattern) (*Query, any) {
	type result struct {
		q   *Query
		exp any
	}
	ch := make(chan result, 1)
	go func() {
		var res result
		defer func() {
			if r := recover(); r != nil {
				res.exp = r
				res.q = nil
			}
			ch <- res
		}()
		res.q = BuildFromAST(lang, captures, patterns)
	}()
	select {
	case res := <-ch:
		return res.q, res.exp
	case <-time.After(terminationTestTimeout):
		return nil, "timeout"
	}
}

// TestNullableSiblingRepeatTerminates covers A3-01 for the direct lowering
// path: a synthetic sibling sequence whose every child is optional must not
// produce an executable zero-consumption cycle when repeated with '+'.
func TestNullableSiblingRepeatTerminates(t *testing.T) {
	if !terminationWitnessChild(t) {
		return
	}
	lang := minimalTestLanguage()

	nullableRepeat := []LowerPattern{
		{Steps: []LowerStep{
			{Symbol: 1, IsNamed: true, Depth: 0},
		}},
		{Steps: []LowerStep{
			{Synthetic: true, Depth: 0, Quantifier: LowerQuantifierOneOrMore},
			{Symbol: 1, IsNamed: true, Depth: 1, Quantifier: LowerQuantifierZeroOrOne},
			{Symbol: 2, IsNamed: true, Depth: 1, Quantifier: LowerQuantifierZeroOrOne},
		}},
	}
	q, exp := buildFromASTWithTerminationTimeout(lang, nil, nullableRepeat)
	if exp != nil {
		t.Fatalf("BuildFromAST(nullable sibling +) did not terminate cleanly: %v", exp)
	}
	if q == nil {
		t.Fatal("BuildFromAST(nullable sibling +) returned nil query")
	}
	// The disabled pattern must carry no pass-through back edge anywhere:
	// a back edge from a repeat step to the start of a nullable body is
	// the zero-consumption cycle that hung propagateFallibility.
	for i, step := range q.steps {
		if step.isPassThrough && step.alternativeIndex != NoStep && int(step.alternativeIndex) <= i {
			t.Fatalf("step %d is a pass-through repeat step with back edge to %d", i, step.alternativeIndex)
		}
	}

	for _, entry := range q.patternMap {
		if entry.patternIndex == 1 {
			t.Error("cyclic pattern still enabled")
		}
	}
	drainSynthCursor(lang, q, terminationTree(6, 1))
	controls := []struct {
		name       string
		patterns   []LowerPattern
		wantRepeat bool
	}{
		{
			name: "consuming sibling plus optional",
			patterns: []LowerPattern{{Steps: []LowerStep{
				{Synthetic: true, Depth: 0, Quantifier: LowerQuantifierOneOrMore},
				{Symbol: 1, IsNamed: true, Depth: 1},
				{Symbol: 2, IsNamed: true, Depth: 1, Quantifier: LowerQuantifierZeroOrOne},
			}}},
			wantRepeat: true,
		},
		{
			name: "ordinary optional siblings",
			patterns: []LowerPattern{{Steps: []LowerStep{
				{Synthetic: true, Depth: 0},
				{Symbol: 1, IsNamed: true, Depth: 1, Quantifier: LowerQuantifierZeroOrOne},
				{Symbol: 2, IsNamed: true, Depth: 1, Quantifier: LowerQuantifierZeroOrOne},
			}}},
			wantRepeat: false,
		},
		{
			name: "consuming alternation repeat",
			patterns: []LowerPattern{{Steps: []LowerStep{
				{Depth: 0, Quantifier: LowerQuantifierOneOrMore, Alternatives: []LowerAlternative{
					{Symbol: 1, IsNamed: true},
					{Symbol: 2, IsNamed: true},
				}},
			}}},
			wantRepeat: true,
		},
		{
			name: "alternation with optional non-last arm keeps repeat",
			patterns: []LowerPattern{{Steps: []LowerStep{
				{Depth: 0, Quantifier: LowerQuantifierZeroOrMore, Alternatives: []LowerAlternative{
					{Steps: []LowerStep{{Symbol: 1, IsNamed: true, Depth: 0, Quantifier: LowerQuantifierZeroOrOne}}},
					{Symbol: 2, IsNamed: true},
				}},
			}}},
			wantRepeat: true,
		},
	}
	for _, tc := range controls {
		t.Run(tc.name, func(t *testing.T) {
			cq, exp := buildFromASTWithTerminationTimeout(lang, nil, tc.patterns)
			if exp != nil {
				t.Fatalf("BuildFromAST(%s) did not terminate cleanly: %v", tc.name, exp)
			}
			hasRepeat := false
			for _, step := range cq.steps {
				if step.isPassThrough {
					hasRepeat = true
				}
			}
			if hasRepeat != tc.wantRepeat {
				t.Fatalf("BuildFromAST(%s) hasRepeat=%v, want %v (steps=%+v)", tc.name, hasRepeat, tc.wantRepeat, cq.steps)
			}
		})
	}
}

// TestCompileRejectsZeroStepAndNullableCycles covers A3-04 (and the direct
// Compile side of A3-01): zero-step matching expressions used where a step
// would be indexed (capture/quantifier suffix or field prefix) and cyclic
// repetition must be rejected with a bounded, source-located error instead
// of indexing a missing step, hanging, or growing the pattern map forever.
// A bare predicate-only pattern is accepted (FU-017), as in C;
// TestZeroStepPatternCursorMatchesPerNode pins its execution result.
func TestCompileRejectsZeroStepAndNullableCycles(t *testing.T) {
	lang := minimalTestLanguage()

	invalid := []struct {
		name       string
		source     string
		wantOffset uint32
	}{
		{name: "predicate_only_capture", source: `((#x?)) @c`, wantOffset: 0},
		{name: "predicate_only_plus", source: `((#x?))+`, wantOffset: 0},
		{name: "predicate_only_question", source: `((#x?))?`, wantOffset: 0},
		{name: "predicate_only_field", source: `key: ((#x?))`, wantOffset: uint32(strings.Index(`key: ((#x?))`, "(("))},
		{name: "predicate_only_field_direct", source: `key: (#x?)`, wantOffset: 0},
		{name: "nullable_single_plus", source: `((number)?)+`, wantOffset: uint32(strings.Index(`((number)?)+`, "+"))},
		{name: "nullable_siblings_plus", source: `((number)? (string)?)+`, wantOffset: uint32(strings.Index(`((number)? (string)?)+`, "+"))},
		{name: "predicate_only_alternation_arm_first", source: `[(#x?) (number)]`, wantOffset: 1},
		{name: "predicate_only_alternation_arm_last", source: `[(number) (#x?)]`, wantOffset: uint32(strings.Index(`[(number) (#x?)]`, "(#"))},
		{name: "anchor_after_nullable_cycle", source: `(document ((number)? (string)?)+ .)`, wantOffset: uint32(strings.Index(`(document ((number)? (string)?)+ .)`, "+"))},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			res := compileWithTerminationTimeout(lang, tc.source)
			if res.panicVal != nil {
				t.Fatalf("Compile(%q) panicked or timed out: %v", tc.source, res.panicVal)
			}
			if res.err == nil {
				t.Fatalf("Compile(%q) unexpectedly succeeded with %d steps", tc.source, len(res.q.steps))
			}
			if res.err.Kind != ErrorSyntax && res.err.Kind != ErrorStructure {
				t.Fatalf("Compile(%q) error kind = %s, want syntax or structure (offset %d)", tc.source, res.err.Kind, res.err.Offset)
			}
			if res.err.Offset != tc.wantOffset {
				t.Fatalf("Compile(%q) error offset = %d, want %d (kind %s)", tc.source, res.err.Offset, tc.wantOffset, res.err.Kind)
			}
		})
	}

	valid := []string{
		"(number) @x\n(#eq? @x \"1\")",
		`((#x?))`,
		`(#x?)`,
		`((number)? (string)?)*`,
		`((number) @n (#eq? @n "1"))`,
		`((number) (string)?)+`,
		`[(number) (string)] @v`,
		`((number)? (string))`,
		`(document (number)?)`,
	}
	for _, source := range valid {
		t.Run("valid/"+source, func(t *testing.T) {
			res := compileWithTerminationTimeout(lang, source)
			if res.panicVal != nil {
				t.Fatalf("Compile(%q) panicked or timed out: %v", source, res.panicVal)
			}
			if res.err != nil {
				t.Fatalf("Compile(%q) error = %v, want success", source, res.err)
			}
			if res.q == nil {
				t.Fatalf("Compile(%q) returned nil query", source)
			}
		})
	}
}

// TestLastChildAnchorAfterPredicateOnlyChild covers RF-2056a-1: pinned C
// sets last_child_step_index unconditionally after step_index-- for a
// child that emitted no step (C/query.c:2757-2808), so a trailing anchor
// marks the last emitted step, not the previous child's first step.
func TestLastChildAnchorAfterPredicateOnlyChild(t *testing.T) {
	lang := minimalTestLanguage()
	q, err := Compile(lang, `(document (array (pair)) (#x?) .)`)
	if err != nil {
		t.Fatalf("Compile trailing anchor after predicate-only child error = %v, want success", err)
	}
	var pairStep, arrayStep *queryStep
	for i := range q.steps {
		switch q.steps[i].symbol {
		case 8: // pair, the innermost (c) analogue
			pairStep = &q.steps[i]
		case 7: // array, the (b) analogue
			arrayStep = &q.steps[i]
		}
	}
	if pairStep == nil || arrayStep == nil {
		t.Fatalf("steps = %+v, want pair and array steps", q.steps)
	}
	if !pairStep.isLastChild {
		t.Fatalf("pair step isLastChild = false, want true (C marks the last emitted step)")
	}
	if arrayStep.isLastChild {
		t.Fatalf("array step isLastChild = true, want false (only the last child is marked)")
	}

	if _, err := Compile(lang, "(number)\n(document (#x?) .)"); err != nil {
		t.Fatalf("Compile((number) then (document (#x?) .)) error = %v, want success", err)
	}
}

// TestFindEpsilonCycleReportsCycleDirectly covers RF-2056a-5: the
// nullable-cycle compile tests can also be rejected by the loop-back
// guard with the same kind and offset, so findEpsilonCycle itself is
// asserted here. Stubbing it to report no cycle must fail this test.
func TestFindEpsilonCycleReportsCycleDirectly(t *testing.T) {
	q := &Query{steps: []queryStep{
		{alternativeIndex: 1},
		{isPassThrough: true, alternativeIndex: 0},
		{alternativeIndex: NoStep},
	}}
	closing, cyclic := q.findEpsilonCycle(0, len(q.steps))
	if !cyclic {
		t.Fatalf("findEpsilonCycle cyclic = false, want true for step0 -> step1 -> step0")
	}
	if closing != 1 {
		t.Fatalf("findEpsilonCycle closing = %d, want 1 (the pass-through step whose edge loops back)", closing)
	}

	acyclic := &Query{steps: []queryStep{
		{alternativeIndex: 1},
		{alternativeIndex: NoStep},
	}}
	if _, cyclic := acyclic.findEpsilonCycle(0, len(acyclic.steps)); cyclic {
		t.Fatalf("findEpsilonCycle cyclic = true for a forward-only graph, want false")
	}
}

// TestZeroStepPatternCursorMatchesPerNode covers RF-2056a-4 (FU-017):
// a bare predicate-only pattern has only the DONE step (symbol 0 =
// wildcard, depth PATTERN_DONE_MARKER). Pinned C inserts it in the
// pattern map and counts it as a wildcard root (C/query.c:3126-3133);
// its cursor adds a state per node (C/query.c:4207-4222, default
// max_start_depth UINT32_MAX at C/query.c:3447), stored start_depth
// truncates to depth+1 (uint16_t at C/query.c:210, assigned at
// C/query.c:3835), the depth check then skips consuming the node
// (C/query.c:4263), and leaving the node finishes the pattern
// (C/query.c:4085-4090). C therefore yields one capture-less match
// per visible node; Go's cursor mirrors the same arithmetic.
func TestZeroStepPatternCursorMatchesPerNode(t *testing.T) {
	lang := minimalTestLanguage()
	for _, source := range []string{`(#x?)`, `((#x?))`} {
		q, err := Compile(lang, source)
		if err != nil {
			t.Fatalf("Compile(%q) error = %v, want success", source, err)
		}
		root := terminationTree(6, 1, 2)
		cur := NewGenericCursor[*synthNode, *synthCursor]()
		cur.Exec(q, newSynthCursor(lang, root), false)
		matches := 0
		for {
			m, ok := cur.NextMatch()
			if !ok {
				break
			}
			matches++
			if m.PatternIndex != 0 {
				t.Fatalf("Compile(%q) match pattern index = %d, want 0", source, m.PatternIndex)
			}
			if len(m.Captures) != 0 {
				t.Fatalf("Compile(%q) match captures = %d, want 0", source, len(m.Captures))
			}
		}
		if matches != 3 {
			t.Fatalf("Compile(%q) cursor matches = %d, want 3 (one per node: root + 2 children)", source, matches)
		}
	}
}

const terminationChildEnv = "GOTREESITTER_QUERY_TERMINATION_CHILD_RF2022P"

// terminationWitnessChild runs the calling top-level test again in a child
// process under a hard timeout and reports whether the caller is that
// child. A cursor that never returns then kills the child instead of
// leaving a goroutine spinning in the test process. The parent fails when
// the child times out, fails, or does not report the test as passed.
func terminationWitnessChild(t *testing.T) bool {
	t.Helper()
	if os.Getenv(terminationChildEnv) == "1" {
		return true
	}
	// WASI (wasip1) and js cannot create a process, so the child-process
	// re-exec below would always fail there. The child exists only to
	// contain a hang, so on those platforms run the body in-process
	// instead and let the assertions still run; native platforms keep
	// the child-process protection.
	if runtime.GOOS == "wasip1" || runtime.GOOS == "js" {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v", "-test.timeout=40s")
	cmd.Env = append(os.Environ(), terminationChildEnv+"=1")
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("%s: child process timed out after 30s\n%s", t.Name(), out)
	}
	if err != nil {
		t.Fatalf("%s: child process failed: %v\n%s", t.Name(), err, out)
	}
	if !strings.Contains(string(out), "--- PASS: "+t.Name()+" ") {
		t.Fatalf("%s: child process did not pass the test\n%s", t.Name(), out)
	}
	return false
}

func drainSynthCursor(lang *Language, q *Query, root *synthNode) int {
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, root), false)
	n := 0
	for {
		if _, ok := cur.NextMatch(); !ok {
			return n
		}
		n++
	}
}

func terminationTree(parent uint16, children ...uint16) *synthNode {
	root := &synthNode{sym: parent, named: true, endByte: uint32(len(children))}
	for i, sym := range children {
		root.children = append(root.children, &synthNode{id: i + 1, sym: sym, named: true, startByte: uint32(i), endByte: uint32(i + 1)})
	}
	return root
}

func checkRepeatCases(t *testing.T, valid, invalid []string) {
	t.Helper()
	lang := minimalTestLanguage()
	for _, source := range valid {
		res := compileWithTerminationTimeout(lang, source)
		if res.panicVal != nil || res.err != nil || res.q == nil {
			t.Errorf("Compile(%q): panic/timeout %v, error %v", source, res.panicVal, res.err)
			continue
		}
		if n := drainSynthCursor(lang, res.q, terminationTree(6, 1, 2, 8)); n == 0 && (source == "[(number)? (string)]+" || source == "[((number) (string)) (pair)]+") {
			t.Errorf("%q produced no matches", source)
		}
	}
	checkLoopOffsets(t, lang, invalid)
}

func checkLoopOffsets(t *testing.T, lang *Language, invalid []string) {
	t.Helper()
	for _, source := range invalid {
		res := compileWithTerminationTimeout(lang, source)
		want := uint32(strings.LastIndex(source, "+"))
		if res.panicVal != nil || res.err == nil || res.err.Kind != ErrorStructure || res.err.Offset != want {
			t.Errorf("Compile(%q): panic/timeout %v, error %v, want structure error at %d", source, res.panicVal, res.err, want)
		}
	}
}

func TestRepeatTerminationFollowsFinalStepGraph(t *testing.T) {
	if !terminationWitnessChild(t) {
		return
	}
	checkRepeatCases(t, []string{
		`((number)? (string)?)*`,
		`[(number) (string)?]*`,
		`[((number)? (string)?)+ (pair)]`,
		`[((number)?)+ (pair)]`,
	}, []string{
		`((number)? (string)?)+`,
		`[(pair) ((number) (string))?]+`,
		`(document ((number)? (string)?)+)`,
		`(((number)? (string)?)+ (pair))?`,
		`[(pair) ((number)? (string)?)+]`,
		`((number)?)+`,
		`(((number)? (string)?)+)?`,
		`[(document ((number)? (string)?)+ .) (pair)]`,
		`[(document (((number)? (string)?)+ (pair)) .) (string)]`,
		`(((number)?)+)?`,
		`(_ (number)?)+`,
	})
}

func TestAlternationArmRepeatFollowsCursorEdges(t *testing.T) {
	if !terminationWitnessChild(t) {
		return
	}
	checkRepeatCases(t, []string{
		`[(number)? (string)]+`,
		`[(number)? (string)]*`,
		`[((number) (string))? (pair)]+`,
		`[((number) (string))? (pair)]*`,
		`([((number) (string))? (pair)] (document)?)+`,
	}, []string{
		`[(pair) ((number) (string))?]+`,
		`([(pair) ((number) (string))?] (document)?)+`,
	})
	t.Run("control_consuming_alternation_repeat_matches", func(t *testing.T) { checkRepeatCases(t, []string{"[((number) (string)) (pair)]+"}, nil) })
}

// TestPropagateFallibilityFollowsForwardAlternative covers RF-2022-1: the
// fallibility walk in C/query.c:2066-2074 follows alternativeIndex links to
// later steps, so a fallible first arm whose forward alternative is
// guaranteed must not clear its predecessor. A self-referencing alternative
// must still terminate (treated as not guaranteed) via the length guard.
func TestPropagateFallibilityFollowsForwardAlternative(t *testing.T) {
	run := func(t *testing.T, q *Query) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			q.propagateFallibility(0, len(q.steps))
		}()
		select {
		case <-done:
		case <-time.After(terminationTestTimeout):
			t.Fatal("propagateFallibility did not terminate")
		}
	}

	t.Run("forward alternative guaranteed", func(t *testing.T) {
		predecessor := newQueryStep(1, 0, false)
		predecessor.rootPatternGuaranteed = true
		fallible := newQueryStep(1, 0, false)
		fallible.alternativeIndex = 3
		other := newQueryStep(2, 0, false)
		other.rootPatternGuaranteed = true
		guaranteedAlt := newQueryStep(2, 0, false)
		guaranteedAlt.rootPatternGuaranteed = true
		q := &Query{steps: []queryStep{predecessor, fallible, other, guaranteedAlt}}
		run(t, q)
		if !q.steps[0].rootPatternGuaranteed {
			t.Fatalf("step 0 rootPatternGuaranteed = false, want true: forward alternative step 3 is guaranteed")
		}
	})

	t.Run("self alternative terminates as not guaranteed", func(t *testing.T) {
		predecessor := newQueryStep(1, 0, false)
		predecessor.rootPatternGuaranteed = true
		cyclic := newQueryStep(1, 0, false)
		cyclic.alternativeIndex = 1
		other := newQueryStep(2, 0, false)
		other.rootPatternGuaranteed = true
		q := &Query{steps: []queryStep{predecessor, cyclic, other}}
		run(t, q)
		if q.steps[0].rootPatternGuaranteed {
			t.Fatalf("step 0 rootPatternGuaranteed = true, want false: cyclic alternative is not guaranteed")
		}
	})
}

// C/query.c:2469-2477 replaces the optional first arm's skip link.
func TestLowerAlternationPlusKeepsBaseLowering(t *testing.T) {
	if !terminationWitnessChild(t) {
		return
	}
	lang := minimalTestLanguage()
	patterns := []LowerPattern{{
		Steps: []LowerStep{
			{Symbol: 7, IsNamed: true, Depth: 0}, // array
			{
				Depth:      1,
				Quantifier: LowerQuantifierOneOrMore,
				Alternatives: []LowerAlternative{
					{Steps: []LowerStep{{Symbol: 1, IsNamed: true, Depth: 1, Quantifier: LowerQuantifierZeroOrOne}}},
					{Symbol: 2, IsNamed: true},
				},
			},
			{Symbol: 8, IsNamed: true, Depth: 1, CaptureIDs: []uint16{0}}, // pair @sibling
		},
	}}
	q, exp := buildFromASTWithTerminationTimeout(lang, []string{"sibling"}, patterns)
	if exp != nil {
		t.Fatalf("BuildFromAST(nullable alternation +) did not terminate cleanly: %v", exp)
	}
	if q == nil {
		t.Fatal("BuildFromAST(nullable alternation +) returned nil query")
	}

	for _, children := range [][]uint16{{8}, {1, 8}} {
		root := terminationTree(7, children...)
		cur := NewGenericCursor[*synthNode, *synthCursor]()
		cur.Exec(q, newSynthCursor(lang, root), false)
		found := false
		for {
			m, ok := cur.NextMatch()
			if !ok {
				break
			}
			for _, capItem := range m.Captures {
				if q.CaptureNameForID(uint32(capItem.Index)) == "sibling" {
					found = true
					if capItem.Node != root.children[len(children)-1] {
						t.Error("sibling capture is not the pair")
					}
				}
			}
		}
		if found != (len(children) == 2) {
			t.Errorf("array%v: sibling capture = %v", children, found)
		}
	}
}

// TestCompileManyRepeatsAllocationGrowth covers RF-2022-3:
// findEpsilonCycle must allocate relative to the repeated range, not
// from step 0, so compiling 4x as many independent consuming '+' patterns
// must not allocate quadratically.
func TestCompileManyRepeatsAllocationGrowth(t *testing.T) {
	lang := minimalTestLanguage()
	measure := func(n int) uint64 {
		t.Helper()
		source := strings.Repeat("(number)+\n", n)
		if _, err := Compile(lang, source); err != nil {
			t.Fatalf("warmup Compile(%d patterns) error = %v", n, err)
		}
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, err := Compile(lang, source); err != nil {
			t.Fatalf("Compile(%d patterns) error = %v", n, err)
		}
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	allocN := measure(500)
	alloc4N := measure(2000)
	if allocN == 0 {
		t.Fatalf("allocations for 500 patterns = 0, want positive")
	}
	if alloc4N >= 8*allocN {
		t.Fatalf("allocations grew quadratically: 500 patterns = %d bytes, 2000 patterns = %d bytes (ratio %.2f, want < 8)", allocN, alloc4N, float64(alloc4N)/float64(allocN))
	}
}

// FU-126: capture quantifier tracking must grow amortized, not by an
// exact-size slice per capture, so compiling 4x as many captures in one
// pattern must not allocate quadratically.
func TestCompileManyCapturesAllocationGrowth(t *testing.T) {
	lang := minimalTestLanguage()
	measure := func(n int) uint64 {
		t.Helper()
		var b strings.Builder
		b.WriteString("((")
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteString(" ")
			}
			fmt.Fprintf(&b, "(number) @c%d", i)
		}
		b.WriteString("))")
		source := b.String()
		if _, err := Compile(lang, source); err != nil {
			t.Fatalf("warmup Compile(%d captures) error = %v", n, err)
		}
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, err := Compile(lang, source); err != nil {
			t.Fatalf("Compile(%d captures) error = %v", n, err)
		}
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	allocN := measure(500)
	alloc4N := measure(2000)
	if allocN == 0 {
		t.Fatalf("allocations for 500 captures = 0, want positive")
	}
	if alloc4N >= 8*allocN {
		t.Fatalf("allocations grew quadratically: 500 captures = %d bytes, 2000 captures = %d bytes (ratio %.2f, want < 8)", allocN, alloc4N, float64(alloc4N)/float64(allocN))
	}
}

// TestCompileNestedAlternationAllocationGrowth covers FINDING-001: a
// sequence containing an optional step wrapped in many single-arm
// alternations must not re-traverse (and re-allocate over) the whole
// enclosed range at every nesting level. Scaling both the nesting depth
// and the enclosed sequence length by 4x (4x input) must not allocate
// quadratically. Both a consuming arm (optional step plus required
// siblings) and a nullable arm (every step optional) are measured, and
// the enclosing '+' gate must still reject only the nullable form.
func TestCompileNestedAlternationAllocationGrowth(t *testing.T) {
	lang := minimalTestLanguage()
	build := func(depth, seq int, nullable bool) string {
		var b strings.Builder
		b.WriteString(strings.Repeat("[", depth))
		b.WriteString("((number)?")
		for i := 1; i < seq; i++ {
			name := " (number)"
			if i%2 == 1 {
				name = " (string)"
			}
			if nullable {
				name += "?"
			}
			b.WriteString(name)
		}
		b.WriteString(")")
		b.WriteString(strings.Repeat("]", depth))
		return b.String()
	}
	measure := func(depth, seq int, nullable bool) uint64 {
		t.Helper()
		source := build(depth, seq, nullable)
		if _, err := Compile(lang, source); err != nil {
			t.Fatalf("warmup Compile(depth=%d, seq=%d, nullable=%v) error = %v", depth, seq, nullable, err)
		}
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, err := Compile(lang, source); err != nil {
			t.Fatalf("Compile(depth=%d, seq=%d, nullable=%v) error = %v", depth, seq, nullable, err)
		}
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	for _, tc := range []struct {
		name     string
		nullable bool
	}{
		{name: "consuming arm with optional step", nullable: false},
		{name: "nullable arm", nullable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			allocSmall := measure(200, 200, tc.nullable)
			allocLarge := measure(800, 800, tc.nullable)
			if allocSmall == 0 {
				t.Fatalf("allocations for depth=200 seq=200 = 0, want positive")
			}
			if allocLarge >= 8*allocSmall {
				t.Fatalf("allocations grew quadratically: depth=200 seq=200 = %d bytes, depth=800 seq=800 = %d bytes (ratio %.2f, want < 8)", allocSmall, allocLarge, float64(allocLarge)/float64(allocSmall))
			}
		})
	}
	t.Run("nullable nested repeat rejected", func(t *testing.T) {
		source := build(3, 4, true) + "+"
		res := compileWithTerminationTimeout(lang, source)
		if res.panicVal != nil {
			t.Fatalf("Compile(nullable nested +) panicked or timed out: %v", res.panicVal)
		}
		if res.err == nil || res.err.Kind != ErrorStructure {
			t.Fatalf("Compile(nullable nested +) error = %v, want structure error", res.err)
		}
		if want := uint32(strings.LastIndex(source, "+")); res.err.Offset != want {
			t.Fatalf("Compile(nullable nested +) error offset = %d, want %d (kind %s)", res.err.Offset, want, res.err.Kind)
		}
	})
	t.Run("consuming nested repeat accepted", func(t *testing.T) {
		source := build(3, 4, false) + "+"
		if _, err := Compile(lang, source); err != nil {
			t.Fatalf("Compile(consuming nested +) error = %v, want success", err)
		}
	})
}

// Comparing with the old compiler requires instrumenting its arm scan and stack walk.
func TestCompileTerminationCheckWorkIsLinear(t *testing.T) {
	lang := minimalTestLanguage()
	build := func(depth, seq int) string {
		var b strings.Builder
		b.WriteString(strings.Repeat("[", depth))
		b.WriteString("(")
		for i := 0; i < seq; i++ {
			if i%2 == 0 {
				b.WriteString("(number) ")
			} else {
				b.WriteString("(string) ")
			}
		}
		b.WriteString(")")
		b.WriteString(strings.Repeat("]", depth))
		b.WriteString("+")
		return b.String()
	}
	for _, size := range []int{200, 800} {
		q, err := Compile(lang, build(size, size))
		if err != nil {
			t.Fatalf("Compile(depth=%d, seq=%d) error = %v", size, size, err)
		}
		t.Logf("size=%d work=%d steps=%d", size, q.cycleCheckWork, len(q.steps))
		if q.cycleCheckWork == 0 {
			t.Fatalf("depth=%d seq=%d: termination work = 0, want positive", size, size)
		}
		if limit := 4 * uint64(len(q.steps)); q.cycleCheckWork > limit {
			t.Errorf("depth=%d seq=%d: termination work = %d for %d steps, want <= %d (work must not scale with nesting depth)", size, size, q.cycleCheckWork, len(q.steps), limit)
		}
	}
}

func entrySteps(q *Query) map[uint16]bool {
	entries := map[uint16]bool{}
	for _, entry := range q.patternMap {
		entries[entry.stepIndex] = true
	}
	return entries
}

func TestWildcardRootAlternationPatternMap(t *testing.T) {
	lang := minimalTestLanguage()
	for _, tc := range []struct {
		source string
		steps  []uint16
	}{
		{"[(_ (number)?) (string)]", []uint16{3}},
		{"[(_ (number)?) (_ (string)?) (pair)]", []uint16{1, 4, 6}},
		{"(_ (number)?)?", nil},
	} {
		q, err := Compile(lang, tc.source)
		if err != nil {
			t.Errorf("Compile(%q): %v", tc.source, err)
			continue
		}
		entries := entrySteps(q)
		for _, i := range tc.steps {
			if !entries[i] || i == 3 && q.steps[i].symbol != lang.symbolForName("string", true) {
				t.Errorf("%q: missing or incorrect step %d in %v", tc.source, i, entries)
			}
		}
	}
	checkLoopOffsets(t, lang, []string{"((number)? (string)?)+", "(_ (number)?)+"})
}

func TestLowerWildcardRootAlternationPatternMap(t *testing.T) {
	q := BuildFromAST(minimalTestLanguage(), nil, []LowerPattern{{Steps: []LowerStep{{Alternatives: []LowerAlternative{
		{Steps: []LowerStep{{IsNamed: true}, {Symbol: 1, IsNamed: true, Depth: 1, Quantifier: LowerQuantifierZeroOrOne}}},
		{Symbol: 2, IsNamed: true},
	}}}}})
	if !entrySteps(q)[3] || q.steps[3].symbol != 2 {
		t.Errorf("missing string at step 3: %v", q.patternMap)
	}
}

func TestWrappedForwardLinkIsNotARepeatLoop(t *testing.T) {
	if _, err := Compile(minimalTestLanguage(), strings.Repeat("(number)\n", 32767)+"(array ((document (number))? (string)?)?)"); err != nil {
		t.Fatal(err)
	}
}

func TestFindSourceRepeatLoop(t *testing.T) {
	check := func(source string, super func(string) bool, want bool) {
		t.Helper()
		off, loop := FindSourceRepeatLoop(source, super)
		if loop != want || loop && int(off) != strings.Index(source, "+") {
			t.Errorf("%q: offset=%d loop=%t, want loop=%t at +", source, off, loop, want)
		}
	}
	for _, source := range []string{
		`((number)? (string)?)+`,
		`[(pair) ((number) (string))?]+`,
		`(document ((number)? (string)?)+)`,
		`(((number)? (string)?)+ (pair))?`,
		`[(pair) ((number)? (string)?)+]`,
		`((number)?)+`,
		`(((number)? (string)?)+)?`,
		`[(document ((number)? (string)?)+ .) (pair)]`,
		`[(document (((number)? (string)?)+ (pair)) .) (string)]`,
		`(((number)?)+)?`,
		`(_ (number)?)+`,
		`((number)? @n (string)? (#eq? @elsewhere "1"))+`,
	} {
		check(source, nil, true)
	}
	for _, source := range []string{
		`((number)? (string)?)*`,
		`[(number) (string)?]*`,
		`[((number)? (string)?)+ (pair)]`,
		`[((number)?)+ (pair)]`,
		`((number)?)*`,
		`[(number)? (string)]+`,
		`(document [(pair) ((number)?)+])`,
		`[(document ((number)? (string)?)+ (pair) .) (string)]`,
		`((number)? (string)?`,
	} {
		check(source, nil, false)
	}
	source := "[(expr ((number)? (string)?)+) (pair)]"
	check(source, nil, false)
	check(source, func(n string) bool { return n == "expr" }, true)
	for _, source := range []string{
		`(MISSING number)+`,
		`(MISSING "x")*`,
		`(a/b (c)?)+`,
		`key: (number)+`,
		`(document !key (number)*)`,
		`"x"+`,
		`_+`,
		`((number) @n (#match? @n "x"))+`,
	} {
		check(source, nil, false)
		check(source, func(string) bool { return true }, false)
	}
}

func optionalSiblingGroup(depth int, quant LowerQuantifier) []LowerStep {
	return []LowerStep{
		{Synthetic: true, Depth: depth, Quantifier: quant},
		{Symbol: 1, IsNamed: true, Depth: depth + 1, Quantifier: LowerQuantifierZeroOrOne},
		{Symbol: 2, IsNamed: true, Depth: depth + 1, Quantifier: LowerQuantifierZeroOrOne},
	}
}

func TestFindLowerRepeatCycle(t *testing.T) {
	first := LowerPattern{Steps: []LowerStep{{Symbol: 1, IsNamed: true}}}
	second := LowerPattern{Steps: append([]LowerStep{{Symbol: 6, IsNamed: true}, {Symbol: 1, IsNamed: true, Depth: 1, Quantifier: LowerQuantifierOneOrMore}}, optionalSiblingGroup(1, LowerQuantifierOneOrMore)...)}
	alt := LowerStep{Quantifier: LowerQuantifierOneOrMore, Alternatives: []LowerAlternative{
		{Steps: []LowerStep{{Symbol: 1, IsNamed: true, Quantifier: LowerQuantifierZeroOrOne}}},
		{Symbol: 2, IsNamed: true},
	}}
	for _, tc := range []struct {
		patterns []LowerPattern
		want     LowerRepeatCycle
		cyclic   bool
	}{
		{[]LowerPattern{{Steps: optionalSiblingGroup(0, LowerQuantifierOneOrMore)}}, LowerRepeatCycle{RepeatCount: 1}, true},
		{[]LowerPattern{{Steps: optionalSiblingGroup(0, LowerQuantifierZeroOrMore)}}, LowerRepeatCycle{}, false},
		{[]LowerPattern{{Steps: []LowerStep{alt}}}, LowerRepeatCycle{}, false},
		{[]LowerPattern{first, second}, LowerRepeatCycle{PatternIndex: 1, RepeatOrdinal: 1, RepeatCount: 2}, true},
	} {
		if got, ok := FindLowerRepeatCycle(tc.patterns); ok != tc.cyclic || got != tc.want {
			t.Errorf("got %+v,%t want %+v,%t", got, ok, tc.want, tc.cyclic)
		}
	}
}

func TestLowerTerminationCheckWorkIsLinear(t *testing.T) {
	for _, k := range []int{200, 800} {
		steps := []LowerStep{{Symbol: 6, IsNamed: true}}
		for i := 0; i < k; i++ {
			steps = append(steps, optionalSiblingGroup(1, LowerQuantifierOneOrMore)...)
		}
		patterns := []LowerPattern{{Steps: steps}}
		checked, cycles := buildFromAST(nil, nil, patterns, true)
		if len(cycles) != 1 || cycles[0] != (LowerRepeatCycle{RepeatCount: k}) {
			t.Fatalf("k=%d cycles=%v", k, cycles)
		}
		direct := BuildFromAST(minimalTestLanguage(), nil, patterns)
		for _, q := range []*Query{checked, direct} {
			if q.cycleCheckWork == 0 || q.cycleCheckWork > 4*uint64(len(q.steps)) {
				t.Errorf("k=%d work=%d steps=%d", k, q.cycleCheckWork, len(q.steps))
			}
		}
		if len(direct.patternMap) != 0 {
			t.Error("cyclic pattern still enabled")
		}
		for i, step := range direct.steps {
			if step.isPassThrough && step.alternativeIndex != NoStep && int(step.alternativeIndex) <= i {
				t.Errorf("repeat back edge at %d", i)
			}
		}
	}
}
