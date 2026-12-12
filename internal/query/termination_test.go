package query

import (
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
	// The normalized plan must carry no pass-through back edge anywhere:
	// a back edge from a repeat step to the start of a nullable body is
	// the zero-consumption cycle that hung propagateFallibility.
	for i, step := range q.steps {
		if step.isPassThrough && step.alternativeIndex != NoStep && int(step.alternativeIndex) <= i {
			t.Fatalf("step %d is a pass-through repeat step with back edge to %d", i, step.alternativeIndex)
		}
	}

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
			name: "nullable alternation repeat normalized",
			patterns: []LowerPattern{{Steps: []LowerStep{
				{Depth: 0, Quantifier: LowerQuantifierZeroOrMore, Alternatives: []LowerAlternative{
					{Steps: []LowerStep{{Symbol: 1, IsNamed: true, Depth: 0, Quantifier: LowerQuantifierZeroOrOne}}},
					{Symbol: 2, IsNamed: true},
				}},
			}}},
			wantRepeat: false,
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
// Compile side of A3-01): predicate-only matching expressions and nullable
// repetition must be rejected with a bounded, source-located error instead
// of indexing a missing step, hanging, or growing the pattern map forever.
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
		{name: "predicate_only_top_level", source: `(#x?)`, wantOffset: 0},
		{name: "nullable_single_plus", source: `((number)?)+`, wantOffset: uint32(strings.Index(`((number)?)+`, "+"))},
		{name: "nullable_siblings_plus", source: `((number)? (string)?)+`, wantOffset: uint32(strings.Index(`((number)? (string)?)+`, "+"))},
		{name: "nullable_siblings_star", source: `((number)? (string)?)*`, wantOffset: uint32(strings.Index(`((number)? (string)?)*`, "*"))},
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

// TestNullableAlternationArmRepeatRejected covers RF-2022b-1: a multi-step
// optional alternation arm repeated with '+' or '*' is nullable even though
// alternation linking overwrites the arm's original skip destination, so
// the zero-consumption check must see through the replaced links. The same
// alternation without '?' consumes a node and must still compile and match.
func TestNullableAlternationArmRepeatRejected(t *testing.T) {
	lang := minimalTestLanguage()

	for _, tc := range []struct {
		name   string
		suffix string
	}{
		{name: "plus", suffix: "+"},
		{name: "star", suffix: "*"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := `[((number) (string))? (pair)]` + tc.suffix
			wantOffset := uint32(strings.Index(source, tc.suffix))
			res := compileWithTerminationTimeout(lang, source)
			if res.panicVal != nil {
				t.Fatalf("Compile(%q) panicked or timed out: %v", source, res.panicVal)
			}
			if res.err == nil {
				t.Fatalf("Compile(%q) unexpectedly succeeded with %d steps, want nullable repetition rejection", source, len(res.q.steps))
			}
			if res.err.Kind != ErrorStructure {
				t.Fatalf("Compile(%q) error kind = %s, want %s (offset %d)", source, res.err.Kind, ErrorStructure, res.err.Offset)
			}
			if res.err.Offset != wantOffset {
				t.Fatalf("Compile(%q) error offset = %d, want %d (kind %s)", source, res.err.Offset, wantOffset, res.err.Kind)
			}
		})
	}

	t.Run("enclosing_sequence_plus", func(t *testing.T) {
		source := `([((number) (string))? (pair)] (document)?)+`
		wantOffset := uint32(strings.LastIndex(source, "+"))
		res := compileWithTerminationTimeout(lang, source)
		if res.panicVal != nil {
			t.Fatalf("Compile(%q) panicked or timed out: %v", source, res.panicVal)
		}
		if res.err == nil {
			t.Fatalf("Compile(%q) unexpectedly succeeded with %d steps, want nullable repetition rejection", source, len(res.q.steps))
		}
		if res.err.Offset != wantOffset {
			t.Fatalf("Compile(%q) error offset = %d, want %d (kind %s)", source, res.err.Offset, wantOffset, res.err.Kind)
		}
	})

	t.Run("control_consuming_alternation_repeat_matches", func(t *testing.T) {
		source := `[((number) (string)) (pair)]+`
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
		number := &synthNode{id: 1, sym: 1, named: true, startByte: 0, endByte: 1}
		str := &synthNode{id: 2, sym: 2, named: true, startByte: 1, endByte: 2}
		pair := &synthNode{id: 3, sym: 8, named: true, startByte: 2, endByte: 3}
		root := &synthNode{id: 0, sym: 6, named: true, startByte: 0, endByte: 3, children: []*synthNode{number, str, pair}}
		cur := NewGenericCursor[*synthNode, *synthCursor]()
		cur.Exec(res.q, newSynthCursor(lang, root), false)
		matches := 0
		for {
			if _, ok := cur.NextMatch(); !ok {
				break
			}
			matches++
		}
		if matches == 0 {
			t.Fatalf("Compile(%q) produced no match on a number/string/pair tree, steps=%+v", source, res.q.steps)
		}
	})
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
			q.propagateFallibility()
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

// TestNullableAlternationPlusKeepsEmptyMatch covers RF-2022-2: a nullable
// alternation under '+' normalized to one iteration must keep the hoisted
// skip so the alternation can match empty and a following required sibling
// still matches through BuildFromAST.
func TestNullableAlternationPlusKeepsEmptyMatch(t *testing.T) {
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

	pair := &synthNode{id: 1, sym: 8, named: true, startByte: 0, endByte: 1}
	root := &synthNode{id: 0, sym: 7, named: true, startByte: 0, endByte: 1, children: []*synthNode{pair}}

	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, root), false)
	var matchedIDs []int
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		for _, capItem := range m.Captures {
			if q.CaptureNameForID(uint32(capItem.Index)) == "sibling" {
				matchedIDs = append(matchedIDs, capItem.Node.id)
			}
		}
	}
	if len(matchedIDs) == 0 || matchedIDs[0] != 1 {
		t.Fatalf("sibling matches = %v, want [1] (nullable alternation must match empty before the required sibling)", matchedIDs)
	}
}

// TestCompileManyRepeatsAllocationGrowth covers RF-2022-3:
// stepRangeHasZeroConsumptionPath must allocate relative to the repeated
// range, not from step 0, so compiling 4x as many independent consuming
// '+' patterns must not allocate quadratically.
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
		if _, err := Compile(lang, source); err == nil || err.Kind != ErrorStructure {
			t.Fatalf("Compile(nullable nested +) error = %v, want structure error", err)
		}
	})
	t.Run("consuming nested repeat accepted", func(t *testing.T) {
		source := build(3, 4, false) + "+"
		if _, err := Compile(lang, source); err != nil {
			t.Fatalf("Compile(consuming nested +) error = %v, want success", err)
		}
	})
}
