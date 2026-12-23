package query

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

// twinShapes has the patterns that the tests below use more than once in a query, with
// other names for X, Y and Z each time.
var twinShapes = []string{
	`(array (number) @X)`,
	`(array (number) @X (string) @Y)`,
	`(document (array (number) @X) (string) @Y)`, // like the elements in the query for HTML
	`(array (number) @X . (string)? @Y)`,
	`(array (_)* @X)`,
	`(array (_)+ @X (number) @Y)`,
	`(array [(number) (string)] @X)`,
	`(array [(number) @X (string) @Y])`,
	`(array [(number) @X (array (string) @Y)] @Z)`,
	`(pair key: (_) @X val: (_) @Y) @Z`,
	`(array !key (number) @X)`,
	`(array !val (number) @X)`,
	`(array (value/number) @X)`,
	`(array (number) @X .)`,
	`(array . (number) @X)`,
	`(array (number) . (string) @X)`,
	`((number) @X . (number) @Y)`,
	`((number)+ @X)`,
	`(_ (number) @X) @Y`,
	`(_ (number) @X)`,
	`(array (number))`,
	`(array (number) @X @Y)`,
	`(array (number) @X (string) @X)`,
	`[(array (number) @X) (document (number) @X)]`,
}

// twinQuery returns a query of random patterns, among them groups that differ in nothing
// but the names of their captures.
func twinQuery(rng *rand.Rand) string {
	var patterns []string
	for _, shape := range rng.Perm(len(twinShapes))[:1+rng.IntN(3)] {
		for range 1 + rng.IntN(4) {
			name := func() string { return string(rune('a' + rng.IntN(5))) }
			patterns = append(patterns, strings.NewReplacer("X", name(), "Y", name(), "Z", name()).Replace(twinShapes[shape]))
		}
	}
	for range rng.IntN(4) {
		patterns = append(patterns, oneNodePatterns[rng.IntN(len(oneNodePatterns))])
	}
	if rng.IntN(2) == 0 {
		rng.Shuffle(len(patterns), func(i, j int) { patterns[i], patterns[j] = patterns[j], patterns[i] })
	}
	return strings.Join(patterns, "\n")
}

// TestTwinsMatchLikeSeparatePatterns checks that patterns that share a state give the
// same matches, in the same order and with the same ids, as patterns with a state each.
func TestTwinsMatchLikeSeparatePatterns(t *testing.T) {
	lang := minimalTestLanguage()
	odd := func(step int) bool { return step%2 == 1 }
	always := func(int) bool { return true }
	late := func(step int) bool { return step >= 3 }
	runs := map[string]queryRun{
		"NextMatch":                       {},
		"NextMatch, removing":             {remove: odd},
		"NextCapture":                     {next: always},
		"NextMatch, then NextCapture":     {next: late},
		"both, removing":                  {next: odd, remove: odd},
		"NextMatch, then under a limit":   {limit: late},
		"NextMatch, dropping the started": {next: func(step int) bool { return step%4 == 3 }, drop: func(step int) bool { return step%4 == 0 }},
	}
	setups := map[string]func(*GenericCursor[*synthNode, *synthCursor]){
		"":                        nil,
		" of a byte range":        func(c *GenericCursor[*synthNode, *synthCursor]) { c.SetByteRange(2, 5) },
		" that start at the root": func(c *GenericCursor[*synthNode, *synthCursor]) { c.SetMaxStartDepth(0) },
	}
	twins, shared := 0, make(map[string]int)
	rng := rand.New(rand.NewPCG(3, 4))
	for i := range 4000 {
		source := twinQuery(rng)
		q, err := Compile(lang, source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		switch i % 10 {
		case 8:
			q.DisablePattern(uint32(rng.IntN(len(q.patterns))))
		case 9:
			q.DisableCapture("a")
		}
		follows := make(map[uint16]bool)
		for _, group := range q.twins {
			for _, twin := range group {
				follows[twin.patternIndex] = true
			}
		}
		twins += len(follows)
		id, at := 0, uint32(0)
		root := randomTree(rng, 4, &id, &at)
		for setup, set := range setups {
			for name, run := range runs {
				run.setup = set
				want, _ := run.matches(t, q, root, stateForEachMatch)
				got, _ := run.matches(t, q, root, math.MaxUint32)
				if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
					t.Fatalf("tree %d, %s%s:\n%s\n\nwith shared states:\n%s\n\nwith a state each:\n%s", i, name, setup, source, g, w)
				}
				for _, match := range got {
					var id, pattern int
					if n, _ := fmt.Sscanf(match, "match %d pattern %d:", &id, &pattern); n == 2 && follows[uint16(pattern)] {
						shared[name]++
					}
				}
			}
		}
	}
	if twins < 1000 {
		t.Errorf("only %d patterns were twins", twins)
	}
	for name := range runs {
		if name != "NextCapture" && shared[name] < 1000 {
			t.Errorf("%s: only %d matches were of twins", name, shared[name])
		}
	}
	t.Log("twins:", twins, "their matches:", shared)
}

// TestFindTwins checks which patterns share the states of an earlier one.
func TestFindTwins(t *testing.T) {
	lang := minimalTestLanguage()
	for _, tc := range []struct{ name, source, want string }{
		{"other names", `(array (number) @a) (array (number) @b) (array (number) @c)`, "0:[1 2]"},
		{"the same names", `(array (number) @a) (array (number) @a)`, "0:[1]"},
		{"other predicates", `((array (number) @a) (#eq? @a "1")) ((array (number) @b) (#eq? @b "2"))`, "0:[1]"},
		{"another pattern between", `(array (number) @a) (array (string) @b) (array (number) @c)`, "0:[2]"},
		{"two groups", `(array (number) @a) (array (string) @b) (array (number) @c) (array (string) @d)`, "0:[2] 1:[3]"},
		{"two names for one", `(array (number) @a (string) @a) (array (number) @b (string) @c)`, ""},
		{"one name for two", `(array (number) @a (string) @b) (array (number) @c (string) @c)`, ""},
		{"swapped names", `(array (number) @a (string) @b) (array (number) @b (string) @a)`, "0:[1]"},
		{"one capture fewer", `(array (number) @a) (array (number))`, ""},
		{"another symbol", `(array (number) @a) (array (string) @a)`, ""},
		{"another field", `(array key: (number) @a) (array val: (number) @a)`, ""},
		{"another negated field", `(array !key (number) @a) (array !val (number) @a)`, ""},
		{"the same negated field", `(array !key (number) @a) (array !key (number) @b)`, "0:[1]"},
		{"an anchor", `(array (number) @a) (array (number) @a .)`, ""},
		{"a repetition", `(array (number)* @a) (array (number)* @b)`, "0:[1]"},
		{"another repetition", `(array (number)* @a) (array (number)+ @a)`, ""},
		{"one node", `(number) @a (number) @b`, ""},                                                            // needs no state
		{"two roots", `[(array (number) @a) (pair (number) @a)] [(array (number) @b) (pair (number) @b)]`, ""}, // more than one entry
	} {
		q, err := Compile(lang, tc.source)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := twinsText(q); got != tc.want {
			t.Errorf("%s: %s has twins %q, want %q", tc.name, tc.source, got, tc.want)
		}
	}

	q, err := Compile(lang, `(array (number) @a) (array (number) @b) (array (number) @c)`)
	if err != nil {
		t.Fatal(err)
	}
	q.DisableCapture("b")
	if got := twinsText(q); got != "0:[2]" {
		t.Errorf("without @b the twins are %q", got)
	}
	q.DisablePattern(0)
	if got := twinsText(q); got != "" {
		t.Errorf("without @b and the first pattern the twins are %q", got)
	}
}

// TestTwinsHaveTheSameGuarantees checks that a pattern is not a twin if the analysis found
// that its match can fail at another step: such patterns do not split their states alike.
func TestTwinsHaveTheSameGuarantees(t *testing.T) {
	q, err := Compile(minimalTestLanguage(), `(array (number) . (string) @a) (array (number) . (string) @b)`)
	if err != nil {
		t.Fatal(err)
	}
	if got := twinsText(q); got != "0:[1]" {
		t.Fatalf("the twins are %q", got)
	}
	from, _ := q.patternSteps(1)
	step := &q.steps[from+2]
	// This one depends on the predicates too, but only single captures ask for it.
	step.rootPatternGuaranteed = !step.rootPatternGuaranteed
	q.indexPatterns()
	if got := twinsText(q); got != "0:[1]" {
		t.Errorf("with another guarantee for the root the twins are %q", got)
	}
	step.parentPatternGuaranteed = !step.parentPatternGuaranteed
	q.indexPatterns()
	if got := twinsText(q); got != "" {
		t.Errorf("with another guarantee the twins are %q", got)
	}
}

func twinsText(q *Query) string {
	var out []string
	for first, group := range q.twins {
		var patterns []uint16
		for _, twin := range group {
			patterns = append(patterns, twin.patternIndex)
		}
		if len(patterns) != 0 {
			out = append(out, fmt.Sprintf("%d:%v", first, patterns))
		}
	}
	return strings.Join(out, " ")
}

// nineNumbers returns an array of nine numbers.
func nineNumbers() *synthNode {
	root := &synthNode{sym: 7, named: true, endByte: 9}
	for i := range 9 {
		root.children = append(root.children, &synthNode{id: i + 1, sym: 1, named: true, startByte: uint32(i), endByte: uint32(i + 1)})
	}
	return root
}

// twinsAtWork returns a cursor for a number of patterns of one shape that match at many
// children of an array.
func twinsAtWork(t *testing.T, patterns int) *GenericCursor[*synthNode, *synthCursor] {
	t.Helper()
	var source strings.Builder
	for i := range patterns {
		fmt.Fprintf(&source, "(array (number) @x%d (number) @y%d)\n", i, i)
	}
	lang := minimalTestLanguage()
	q, err := Compile(lang, source.String())
	if err != nil {
		t.Fatal(err)
	}
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, nineNumbers()), false)
	return cur
}

// TestTwinsShareStates checks that a group of patterns of one shape needs as many states
// as one of them alone, until a caller needs to see each of them.
func TestTwinsShareStates(t *testing.T) {
	const patterns = 13
	count := func(cur *GenericCursor[*synthNode, *synthCursor]) (matches, states int) {
		for {
			if _, ok := cur.NextMatch(); !ok {
				return matches, states
			}
			matches, states = matches+1, max(states, len(cur.states))
		}
	}
	matches, states := count(twinsAtWork(t, 1))
	if matches == 0 || states == 0 {
		t.Fatalf("one pattern has %d matches and up to %d states", matches, states)
	}
	if m, s := count(twinsAtWork(t, patterns)); m != patterns*matches || s != states {
		t.Errorf("%d patterns have %d matches and up to %d states, want %d and %d", patterns, m, s, patterns*matches, states)
	}

	for name, split := range map[string]func(*GenericCursor[*synthNode, *synthCursor]){
		"SetMatchLimit": func(c *GenericCursor[*synthNode, *synthCursor]) { c.SetMatchLimit(stateForEachMatch) },
		"NextCapture":   func(c *GenericCursor[*synthNode, *synthCursor]) { c.splitStates() }, // as NextCapture does first
	} {
		cur := twinsAtWork(t, patterns)
		cur.SetAttemptWorkBudget(1000)
		if _, ok := cur.NextMatch(); !ok || len(cur.states) == 0 {
			t.Fatal("no match, or no state goes on")
		}
		shared := len(cur.states)
		split(cur)
		if len(cur.states) != patterns*shared {
			t.Errorf("%s: %d patterns with %d shared states have %d states of their own", name, patterns, shared, len(cur.states))
		}
		for pattern, live := range cur.patternLiveStates { // the budget counts them
			if int(live) != shared {
				t.Errorf("%s: pattern %d has %d live states, want %d", name, pattern, live, shared)
			}
		}
	}
}

// TestTwinsAmongMatchesOfOneNode checks that the matches of patterns of one node come at
// their place among those of twins, and get a state only if a match of a later pattern
// comes after them.
func TestTwinsAmongMatchesOfOneNode(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		stateless   int // matches of one node without a state
	}{
		{"a pattern after the twins", `(array (number) @a) (array (number) @b) (number) @x`, 9},
		{"twins that start above the number, so before it", `(array (number) @a) (number) @x (array (number) @b)`, 9},
		// The first number ends no match of two numbers, so its matches of one need no state.
		{"twins that start beside the number", `((number) @a (number) @b) (number) @x ((number) @c (number) @d) (number) @y`, 1 + 9},
		{"two groups", `((number) @a (number) @b) ((number) @c . (number) @d) ((number) @e (number) @f) (number) @x ((number) @g . (number) @h)`, 1},
	} {
		q, err := Compile(minimalTestLanguage(), tc.query)
		if err != nil {
			t.Fatal(err)
		}
		if q.twins == nil {
			t.Errorf("%s: no twins", tc.name)
		}
		want, _ := queryRun{}.matches(t, q, nineNumbers(), stateForEachMatch)
		got, stateless := queryRun{}.matches(t, q, nineNumbers(), math.MaxUint32)
		if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
			t.Errorf("%s: with shared states:\n%s\n\nwith a state each:\n%s", tc.name, g, w)
		}
		if stateless != tc.stateless {
			t.Errorf("%s: %d matches have no state, want %d", tc.name, stateless, tc.stateless)
		}
	}
}

// TestTwinsCountAsWork checks that the matches of twins use up the work budget.
func TestTwinsCountAsWork(t *testing.T) {
	const patterns, budget = 50, 100
	matches := func(budget uint64) (n int) {
		cur := twinsAtWork(t, patterns)
		cur.SetWorkBudget(budget)
		for {
			if _, ok := cur.NextMatch(); !ok {
				if cur.DidExceedMatchLimit() != (budget != 0) {
					t.Errorf("with a budget of %d the cursor stopped early: %v", budget, cur.DidExceedMatchLimit())
				}
				return n
			}
			n++
		}
	}
	if n := matches(0); n <= 2*budget { // no limit
		t.Fatalf("only %d matches", n)
	}
	if n := matches(budget); n == 0 || n > budget {
		t.Errorf("%d matches in a budget of %d", n, budget)
	}
}
