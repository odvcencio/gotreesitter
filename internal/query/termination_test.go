package query

import (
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
