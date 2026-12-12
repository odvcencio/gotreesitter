package lexbuild

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func hirString(h *hir) string {
	switch h.kind {
	case hirEmpty:
		return "E"
	case hirLook:
		return "Look"
	case hirLiteral:
		return fmt.Sprintf("L%q", string(h.lit))
	case hirClass:
		var b strings.Builder
		b.WriteString("[")
		for _, r := range h.class {
			if r.lo == r.hi {
				fmt.Fprintf(&b, "%X,", r.lo)
			} else {
				fmt.Fprintf(&b, "%X-%X,", r.lo, r.hi)
			}
		}
		b.WriteString("]")
		return b.String()
	case hirRepetition:
		return fmt.Sprintf("R{%d,%d,%v}(%s)", h.min, h.max, h.hasMax, hirString(h.sub))
	case hirCapture:
		return "C(" + hirString(h.sub) + ")"
	case hirConcat, hirAlternation:
		var parts []string
		for _, s := range h.subs {
			parts = append(parts, hirString(s))
		}
		name := "Cat"
		if h.kind == hirAlternation {
			name = "Alt"
		}
		return name + "(" + strings.Join(parts, " ") + ")"
	}
	return "?"
}

// TestParsePatternShapes checks the Hir that parsePattern builds against the
// shapes that regex_syntax 0.8.11 gives for the same patterns (read from its
// Hir::concat, Hir::alternation, Hir::class and Hir::repetition, and from the
// Expander of pattern.rs).
func TestParsePatternShapes(t *testing.T) {
	cases := []struct{ pat, want string }{
		{`abc`, `L"abc"`},
		{`a|b|c`, `[61-63,]`},
		{`a|bc`, `Alt(L"a" L"bc")`},
		{`ab|ac`, `Alt(L"ab" L"ac")`},
		{`a+b|a+c`, `Cat(R{1,0,false}(L"a") [62-63,])`},
		{`ab|cd`, `Alt(L"ab" L"cd")`},
		{`[a]`, `L"a"`},
		{`[a-c]+`, `R{1,0,false}([61-63,])`},
		{`a{2}`, `R{2,2,true}(L"a")`},
		{`a{1}`, `L"a"`},
		{`a{0}`, `E`},
		{`(?:ab)*`, `R{0,0,false}(L"ab")`},
		{`(ab)`, `C(L"ab")`},
		{`(?<n>a)`, `C(L"a")`},
		{`(?P<n>a)`, `C(L"a")`},
		{`\x41B\U00000043\x{44}`, `L"ABCD"`},
		{`\u{1F600}`, "L\"\U0001F600\""},
		{`(?i)a`, `[41,61,]`},
		{`(?i)k`, `[4B,6B,]`},
		{`(?i:a)b`, `Cat([41,61,] L"b")`},
		{`((?i)a)b`, `Cat(C([41,61,]) L"b")`},
		{`(?i)a(?-i)b`, `Cat([41,61,] L"b")`},
		{`(?s).`, `[0-10FFFF,]`},
		{`.`, `[0-9,B-10FFFF,]`},
		{`(?R).`, `[0-9,B-C,E-10FFFF,]`},
		{`\p{Zs}`, `[20,A0,1680,2000-200A,202F,205F,3000,]`},
		{`\pN`, ``},
		{`[^a]`, `[0-60,62-10FFFF,]`},
		{`(?i)[^k]`, `[0-4A,4C-6A,6C-10FFFF,]`},
	}
	for _, c := range cases {
		h, err := parsePattern(c.pat, false)
		if err != nil {
			t.Errorf("%s: %v", c.pat, err)
			continue
		}
		if c.want == "" {
			continue
		}
		if got := hirString(h); got != c.want {
			t.Errorf("%s: got %s, want %s", c.pat, got, c.want)
		}
	}
	for _, bad := range []string{`(?=a)`, `\x4`, `\u{110000}`, `(?x)a`, `(?-u)a`, `\p{Greek}`} {
		if _, err := parsePattern(bad, false); err == nil {
			t.Errorf("%s: expected an error", bad)
		}
	}
	h, err := parsePattern("k", true)
	if err != nil || hirString(h) != `[4B,6B,]` {
		t.Errorf("flag i: %v %v", h, err)
	}
}

// openCountTokenSet is the token set of the generator comparison: the
// pattern token plus the end token, as a parse state that may end the
// input would carry (the generator lexer's start state steps on eof to
// accept the end token).
func openCountTokenSet() []TokenSet {
	var ts TokenSet
	ts.Insert(terminalSym(0))
	ts.Insert(endSym())
	return []TokenSet{ts}
}

// openCountAccepts reports whether a token may end in state: it accepts
// directly (the end token does not count: the token under test is the
// pattern token), or an end-of-input step chain (bounded by the number of
// states, so it cannot cycle forever) reaches an accepting state.
func openCountAccepts(table *Table, state int) bool {
	for steps := 0; steps <= table.NumStates(); steps++ {
		if sym, ok := table.Accept(state); ok {
			return !sym.IsEOF()
		}
		tg, _, ok := table.Step(state, true, 0)
		if !ok {
			return false
		}
		state = tg
	}
	return false
}

// openCountLengths walks the built lexer over input and returns every prefix
// length at which a token may end. The walk consumes at most one step per
// input rune, so it is bounded by the input length.
func openCountLengths(table *Table, start int, input string) []int {
	lengths := []int{}
	state := start
	runes := []rune(input)
	for i, r := range runes {
		if openCountAccepts(table, state) {
			lengths = append(lengths, i)
		}
		tg, skip, ok := table.Step(state, false, r)
		if !ok || skip {
			return lengths
		}
		state = tg
	}
	if openCountAccepts(table, state) {
		lengths = append(lengths, len(runes))
	}
	return lengths
}

// openCountRefAccepts is openCountAccepts for a reference lexer.
// Symbol 0 is the end token, which does not count here.
func openCountRefAccepts(ref *refGrammar, state int) bool {
	lx := ref.src.Main
	for steps := 0; steps <= lx.NumStates(); steps++ {
		if sym, ok := lx.Accept(state); ok {
			return sym != 0
		}
		st, ok := lx.Step(state, true, 0)
		if !ok {
			return false
		}
		state = st.Target
	}
	return false
}

func openCountRefLengths(ref *refGrammar, start int, input string) []int {
	lengths := []int{}
	state := start
	runes := []rune(input)
	for i, r := range runes {
		if openCountRefAccepts(ref, state) {
			lengths = append(lengths, i)
		}
		st, ok := ref.src.Main.Step(state, false, r)
		if !ok || st.Skip {
			return lengths
		}
		state = st.Target
	}
	if openCountRefAccepts(ref, state) {
		lengths = append(lengths, len(runes))
	}
	return lengths
}

func openCountRefStart(ref *refGrammar) int {
	if len(ref.lexModes) > 0 && ref.lexModes[0] >= 0 && ref.src.Main.Defined(ref.lexModes[0]) {
		return ref.lexModes[0]
	}
	return 0
}

// TestOpenCountTokenLengths pins the token lengths of counted repetitions
// as tree-sitter 0.27.1 generates them (TestOpenCountGeneratorParity):
// a{2,} accepts after exactly two a's with no step on a third -- the
// generator's unbounded tail is unreachable, exactly as in this port's NFA
// -- so a{2,} behaves as a{2} and a{2,}b as a{2}b. Lengths are every prefix
// length at which the walk reaches an accepting state, which distinguishes
// a shorter accepted prefix (a{2,} on "aaaab" ends a token at 2) from
// accepting the whole input.
func TestOpenCountTokenLengths(t *testing.T) {
	type inCase struct {
		s    string
		want []int
	}
	cases := []struct {
		pat string
		in  []inCase
	}{
		{"a{2,}", []inCase{{"", []int{}}, {"a", []int{}}, {"aa", []int{2}}, {"aaa", []int{2}}, {"aaaa", []int{2}}, {"aaaaa", []int{2}}, {"aab", []int{2}}, {"aaaab", []int{2}}}},
		{"a{2}", []inCase{{"a", []int{}}, {"aa", []int{2}}, {"aaa", []int{2}}, {"aaaa", []int{2}}}},
		{"a+", []inCase{{"", []int{}}, {"a", []int{1}}, {"aa", []int{1, 2}}, {"aaa", []int{1, 2, 3}}}},
		{"a{2,4}", []inCase{{"a", []int{}}, {"aa", []int{2}}, {"aaa", []int{2, 3}}, {"aaaa", []int{2, 3, 4}}, {"aaaaa", []int{2, 3, 4}}}},
		{"a{2,}b", []inCase{{"aa", []int{}}, {"aab", []int{3}}, {"aaaab", []int{}}, {"b", []int{}}, {"aabb", []int{3}}}},
	}
	for _, c := range cases {
		text := fmt.Sprintf(`{"name":"t","extras":[],"rules":{"source":{"type":"PATTERN","value":%q}}}`, c.pat)
		p, err := Prepare([]byte(text))
		if err != nil {
			t.Fatalf("%s: Prepare: %v", c.pat, err)
		}
		table, starts, err := p.BuildUnmerged(tokenZero())
		if err != nil {
			t.Fatalf("%s: BuildUnmerged: %v", c.pat, err)
		}
		for _, in := range c.in {
			if got := openCountLengths(table, int(starts[0]), in.s); !reflect.DeepEqual(got, in.want) {
				t.Errorf("%s on %q: token lengths %v, want %v", c.pat, in.s, got, in.want)
			}
		}
	}
}

// TestOpenCountGeneratorParity compares the built lexer for open-ended and
// bounded counted repetitions with the lexer tree-sitter 0.27.1 generates
// for the same grammars: reachable-state transitions (paired walk) and the
// token lengths each side accepts on the same inputs.
func TestOpenCountGeneratorParity(t *testing.T) {
	bin := os.Getenv(genEnv)
	if bin == "" {
		t.Skipf("%s is not set: no generator to compare with", genEnv)
	}
	ctx := context.Background()
	root := t.TempDir()
	patterns := []string{"a{2,}", "a{2}", "a+", "a{2,4}", "a{2,}b"}
	inputs := []string{"", "a", "aa", "aaa", "aaaa", "aaaaa", "aab", "aaaab"}
	for i, pat := range patterns {
		name := fmt.Sprintf("g%d", i)
		text := fmt.Sprintf(`{"name":"t","extras":[],"rules":{"source":{"type":"PATTERN","value":%q}}}`, pat)
		dir := filepath.Join(root, name)
		genOK, msg := runGenerator(ctx, bin, dir, text)
		if !genOK {
			t.Errorf("%s: generator refused: %s", pat, oneLine(msg, 200))
			continue
		}
		ref := loadRef(t, root, name)
		p, err := Prepare([]byte(text))
		if err != nil {
			t.Fatalf("%s: Prepare: %v", pat, err)
		}
		_, toID, err := ref.symbolMap(p)
		if err != nil {
			t.Fatalf("%s: symbolMap: %v", pat, err)
		}
		table, starts, err := p.BuildUnmerged(openCountTokenSet())
		if err != nil {
			t.Fatalf("%s: BuildUnmerged: %v", pat, err)
		}
		cStart := openCountRefStart(ref)
		for _, in := range inputs {
			got := openCountLengths(table, int(starts[0]), in)
			want := openCountRefLengths(ref, cStart, in)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s on %q: Go token lengths %v, generator %v", pat, in, got, want)
			}
		}
		type pair struct{ m, r int }
		seen := map[pair]bool{}
		mine2ref := map[int]int{}
		queue := []pair{{int(starts[0]), cStart}}
		seen[queue[0]] = true
		probes := []struct {
			name string
			eof  bool
			look int32
		}{{"a", false, 'a'}, {"b", false, 'b'}, {"c", false, 'c'}, {"eof", true, 0}, {"invalid", false, -1}}
		for len(queue) > 0 {
			pr := queue[0]
			queue = queue[1:]
			if prev, ok := mine2ref[pr.m]; ok && prev != pr.r {
				t.Errorf("%s: built state %d pairs with generator states %d and %d", pat, pr.m, prev, pr.r)
				continue
			}
			mine2ref[pr.m] = pr.r
			macc, mok := table.Accept(pr.m)
			racc, rok := ref.src.Main.Accept(pr.r)
			mid := -1
			if mok {
				if macc.IsEOF() {
					mid = 0
				} else if id, found := toID[macc]; found {
					mid = id
				} else {
					mid = -2
				}
			}
			if mok != rok || (mok && mid != racc) {
				t.Errorf("%s: pair (%d, %d): accept built %v (id %d, ok %v), generator %d (ok %v)", pat, pr.m, pr.r, macc, mid, mok, racc, rok)
			}
			for _, probe := range probes {
				tg, sk, mok := table.Step(pr.m, probe.eof, probe.look)
				st, rok := ref.src.Main.Step(pr.r, probe.eof, probe.look)
				if mok != rok || (mok && sk != st.Skip) {
					t.Errorf("%s: pair (%d, %d) on %s: built ok=%v skip=%v, generator ok=%v skip=%v", pat, pr.m, pr.r, probe.name, mok, sk, rok, st.Skip)
					continue
				}
				if !mok {
					continue
				}
				next := pair{tg, st.Target}
				if !seen[next] {
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
		t.Logf("%s: %d reachable built states paired with the generator lexer", pat, len(mine2ref))
	}
}
