package engine_test

import (
	"crypto/sha256"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammargen"
	_ "github.com/odvcencio/gotreesitter/grammargen/grammarjs"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// Small ambiguous grammars for the local reparse (internal/ccore/local.go). A real grammar
// keeps few versions of the parser alive, so it does not show most of what can go wrong.

// localGrammar generates the language of some rules of a grammar.js. Blanks and comments
// (note, which is #a if the rules do not tell) are extras, id is the word token, and every set
// of the rules is a declared conflict. _e0, _e1 and _e2 are the tokens of localScanner.
func localGrammar(rules string) (*gts.Language, error) {
	src := "module.exports = grammar({\n name: 'local',\n rules: {\n" + rules + "\n"
	if !strings.Contains(rules, "note:") {
		src += " note: $ => /#[a-z]*/,\n"
	}
	if strings.Contains(rules, "$.id") {
		src += " id: $ => /[a-z]+/,\n"
	}
	g, err := grammargen.ImportGrammarJS([]byte(src + "},\n});\n"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, name := range g.RuleOrder {
		if name != "note" && name != "id" {
			names = append(names, name)
		}
	}
	var conflicts [][]string
	for set := 1; set < 1<<len(names); set++ {
		var conflict []string
		for i, name := range names {
			if set>>i&1 != 0 {
				conflict = append(conflict, name)
			}
		}
		conflicts = append(conflicts, conflict)
	}
	g.SetConflicts(conflicts...)
	g.SetExtras(grammargen.Pat(`[ \n]`), grammargen.Sym("note"))
	if g.Rules["id"] != nil {
		g.SetWord("id")
	}
	scans := strings.Contains(rules, "$._e")
	if scans {
		g.SetExternals(grammargen.Sym("_e0"), grammargen.Sym("_e1"), grammargen.Sym("_e2"))
	}
	lang, err := grammargen.GenerateLanguage(g)
	if err != nil {
		return nil, err
	}
	if scans {
		lang.ExternalScanner = localScanner{[3]gts.Symbol(lang.ExternalSymbols)}
	}
	CcoreTestSetBlob(lang, sha256.Sum256([]byte(src)))
	return lang, nil
}

// localScanner finds a token at a bar: _e0 and _e1 are the bar, and _e2 is empty. It finds _e0
// if all of them are valid, and otherwise the last one that is. So it can find another token
// where fewer are valid, as the scanners of languages with a layout do.
type localScanner struct{ symbols [3]gts.Symbol }

func init() {
	scanmode.RegisterScanner(localScanner{}, nil, func(v any) (any, []byte, bool) { return v, nil, true },
		func(a, b any) bool { return a == b })
}

func (localScanner) Create() any               { return nil }
func (localScanner) Destroy(any)               {}
func (localScanner) Serialize(any, []byte) int { return 0 }
func (localScanner) Deserialize(any, []byte)   {}
func (s localScanner) Scan(_ any, l *gts.ExternalLexer, valid []bool) bool {
	for l.Lookahead() == ' ' || l.Lookahead() == '\n' {
		l.Advance(true)
	}
	found := 2
	for found >= 0 && !valid[found] {
		found--
	}
	if found < 0 || l.Lookahead() != '|' {
		return false
	}
	if valid[0] && valid[1] && valid[2] {
		found = 0
	}
	l.MarkEnd()
	if found != 2 {
		l.Advance(false)
		l.MarkEnd()
	}
	l.SetResultSymbol(s.symbols[found])
	return true
}

// localCertify lets the parser reuse the trees of a small grammar, those with an error too.
func localCertify() func() {
	return CcoreTestCertify(ccoreModesIncr|certified.ErrReuse|certified.Ranges, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")
}

// localFile loads one of the languages in testdata/local. grammargen wrote them from the rules
// of their examples when it had table passes of its own, whose tables show what those of
// tree-sitter's generator do not.
func localFile(name string) (*gts.Language, error) {
	blob, err := os.ReadFile("testdata/local/" + name + ".bin")
	if err != nil {
		return nil, err
	}
	return gts.LoadLanguage(blob)
}

// localRules has an example for each rule that keeps a local reparse from a wrong tree, or
// from more work than it needs. Every example fails if its rule is taken out.
var localRules = []struct {
	rule string
	lang string // the name of a language, or the rules of a small grammar
	file string // the language of these rules in testdata/local
	text string // ⟦a→b⟧ is an edit before the first reparse, ⟪a→b⟫ one before the second
	end  int    // if it is not 0, the parser does not read the text from this byte on
	far  bool   // the last reparse is not a local one
}{
	{rule: "no start or stop where several versions of the parser were alive", text: "--⟪→,⟫", lang: `
		root: $ => repeat(choice($.n2, $.n1)),
		n1: $ => seq(repeat($.n2), $.n2, ','),
		n2: $ => seq(optional(','), '-'),`},
	{rule: "nor where the lexer had read on for a version that is gone", text: "(,ab⟦x→c⟧(,abx", lang: `
		root: $ => repeat($.n1),
		n1: $ => choice(seq($.n3, ',', 'a', 'b', $.n4), prec.dynamic(1, seq($.n2, ',', 'abc'))),
		n2: $ => '(',
		n3: $ => '(',
		n4: $ => choice('x', 'c'),`},
	{rule: "nor where a choice was made by the shape of nodes further down", text: "b#⟦→#⟧+++", file: "choice_below", lang: `
		root: $ => $._n1,
		_n1: $ => choice(seq('b', $._n1), seq(repeat(seq('b', $._n1)), '+', field('f', $._n1)), '+'),`},
	{rule: "nor before a token that was read as a keyword first", text: "a a⟦→a⟧", far: true, lang: `
		root: $ => repeat($.n2),
		n1: $ => $.n2,
		n2: $ => choice('+', prec.right(1, seq($.id, $.n1, 'a')), $.id),`},
	{rule: "nor where an extra decided which version comes first", text: "-a⟦→#⟧ c b c-ab ab-", lang: `
		root: $ => repeat($._n1),
		_n1: $ => choice(seq($.id, $._n1, optional('ab')), '-'),`},
	{rule: "nor where an extra counted as a child in a choice", text: "+⟦→#⟧))+", file: "extra_in_choice", lang: `
		root: $ => repeat($.n4),
		n4: $ => choice(seq(')', optional(')')), '+'),`},
	{rule: "also if an extra of several tokens is gone", text: ",⟦#a→⟧\naabaab", lang: `
		root: $ => repeat(choice($._n1, ',')),
		_n1: $ => choice(seq('a', repeat($.n4)), prec.right(2, 'a')),
		n4: $ => choice($._n1, 'ab'),
		note: $ => seq('#', /[ab]+/),`},
	{rule: "the stack does not grow past a place where versions met", text: "+-c+++c++++--⟦→-⟧", lang: `
		root: $ => repeat($.n1),
		n1: $ => choice(seq(optional($.n2), $.n1, '-'), '+'),
		n2: $ => choice(seq('c', $.n1, $.n1, '+'), '-'),`},
	{rule: "the token after the extras ends a node", text: "-#,-,,)----,),-⟪→ ⟫-),,,⟦-→-,-⟧))-", lang: `
		root: $ => repeat($._n2),
		n1: $ => choice(seq('-', $.n1, ')', ')'), prec.dynamic(-1, $._n2), seq('-', $.n1, repeat(seq(')', ',')), $.n1, repeat($.n1)), ','),
		_n2: $ => choice(seq(repeat(')'), '-'), seq($.n1, '-'), seq(optional($._n2), ',', $.n1)),`},
	{rule: "so there is no start in a node with an extra after it", text: "(#⟪→(⟫", lang: `
		root: $ => repeat($.n1),
		n1: $ => seq('(', optional('(')),`},
	{rule: "and the search for a start leaves such an extra in one step", text: "---- MODULE m ----\na == []<>(b = c)\n(" + strings.Repeat("*", 600) + ")\nd == []<>(e = f)\n(" + strings.Repeat("*", 70) + "⟦→*⟧)\n====\n", lang: "tlaplus"},
	{rule: "the first token is read in the state after the token before it", text: "⟦→)⟧a⟪→ ⟫a", lang: `
		root: $ => repeat(choice($.n5, $.n3)),
		n3: $ => seq(')', repeat('a')),
		n5: $ => $.id,`},
	{rule: "and starts the parser only if it is the same symbol", text: "⟦→,⟧", far: true, lang: `
		root: $ => repeat($.n2),
		n2: $ => 'c',`},
	{rule: "a new token replaces the old one only if no other has changed", text: "(⟦ →,⟧", far: true, lang: `
		root: $ => $.n2,
		n2: $ => '(',`},
	{rule: "and no version is gone that could have taken it", text: "(,a⟦c→b⟧(,z", lang: `
		root: $ => repeat(choice($.n1, $.n3)),
		n1: $ => seq($.n2, ',', $.id),
		n2: $ => '(',
		n3: $ => prec.dynamic(1, seq($.n4, ',', 'ab')),
		n4: $ => '(',`},
	{rule: "and leaves the scanner in the same state", text: "⟦→ ⟧:\n:", far: true, lang: "yaml"},
	{rule: "an old token counts only in the lexer mode that it was read in", text: "[]\n[[⟦graph→⟧]]\n1 =\n", lang: "cylc"},
	{rule: "and at the column that it was read at, if the scanner has asked for the column", text: "let r = f⟦\n→⟧         (a\n          b)\n", lang: "fsharp"},
	{rule: "nor where a byte order mark comes to the start of the text", text: "⟦a = 1\n→⟧\ufeff; b = 2\n[*]\n", far: true, lang: "editorconfig"},
	{rule: "no old node is taken whole while there are several versions", text: "b))))))b)))b⟦b→⟧))bb))))", lang: `
		root: $ => $.n5,
		n1: $ => seq(')', optional($.n4), repeat(')')),
		n2: $ => choice(seq($.n1, $.id), seq($.n1, repeat(seq($.n4, 'b'))), prec.dynamic(2, $.id)),
		n4: $ => choice(prec.right(1, seq($.n4, 'b', repeat(seq($.n1, repeat('b'))))), seq(')', $.n2, ')', ')'), prec.dynamic(2, ')')),
		n5: $ => seq('b', ')', ')', $.n1),`},
	{rule: "nor if the token after it has changed", text: "//⟦→d⟧\ne\n//\r⟦→;⟧", lang: "typescript"},
	{rule: "nor if another version has read that token again", text: "⟦→a⟧)|#|a", lang: `
		root: $ => repeat(choice($.n1, $._e0)),
		n1: $ => choice('a', $._e1, seq(')', repeat(seq($.n1, optional($.n2))), $.n1)),
		n2: $ => choice($._e2, seq($._e0, $.n2)),`},
	{rule: "nor before an extra of several tokens", text: "fn f() { let a = 1⟦→2⟧; let b = x + y // ⟦→\n⟧* z\n; }", lang: "rust"},
	{rule: "even if nothing in that extra has changed", text: "⟦→a⟧#a(#a#a((", lang: `
		root: $ => repeat(choice(seq($.note, '('), 'a', '(')),
		note: $ => seq('#', /[ab]+/),`},
	{rule: "nodes under the stack bring their precedence", text: "+c,⟪→+⟫c", lang: `
		root: $ => repeat(choice($.n1, $.n2)),
		n1: $ => choice(seq(optional($.n2), ','), prec.dynamic(1, '+')),
		n2: $ => 'c',`},
	{rule: "and their number: the more nodes, the sooner a version with an error goes", text: "aabbaaab#a\naa⟦→⟧", lang: `
		root: $ => repeat($.n1),
		n5: $ => prec.dynamic(1, seq('a', $.n4)),
		n4: $ => seq($.n3, repeat($.note), 'a'),
		n3: $ => choice(prec.dynamic(2, seq(optional($.n4), 'b')), seq(repeat($.note), 'b', repeat($.n3), $.n2), 'a'),
		n2: $ => choice(seq($.n2, $.note), seq($.n5, 'b'), seq('a', repeat($.n5))),
		n1: $ => choice('a', prec.right(1, seq('b', $.n3))),
		note: $ => seq('#', /[ab]+/),`},
	{rule: "the versions that are alive at the end leave the same notes", text: "bbbbb⟦→bbb⟧", lang: `
		root: $ => $._n1,
		_n1: $ => choice(prec.dynamic(1, seq($._n1, 'b', $.n4)), 'b'),
		_n2: $ => choice(seq($.n4, 'b'), prec.dynamic(1, 'b')),
		n4: $ => seq('b', repeat($._n2)),`},
	{rule: "one action too many does not make the place before a token unsure", text: "((c(-⟦→(⟧(", lang: `
		root: $ => repeat($.n3),
		_n2: $ => choice($.id, field('f', $.id)),
		n3: $ => choice(seq('-', $.n3, optional($.n3)), $._n2, '('),`},
	{rule: "the parser starts in the state of the old one if the token before has not changed", text: "[]\ns =T⟦rue→⟧\n", lang: "cylc"},
	{rule: "and reads on in the state of the old one after a whole node", text: "⟦→l⟧<%r %>", lang: "eex"},
	{rule: "also if an extra follows the node", text: "c()=case s of\n  ((\"\"))\"\"->(())\n  >r⟦→⟧", lang: "haskell"},
	{rule: "no stop at a place that is not sure", text: "-b⟦→b⟧-b-b", lang: `
		root: $ => repeat($._n2),
		_n2: $ => choice(seq('-', $._n2, optional(alias('-', $.y))), 'b'),`},
	{rule: "nor before an extra that comes after an open node", text: "c⟦b→⟧# b(a(a(", far: true, lang: `
		root: $ => repeat($._n2),
		n1: $ => $._n2,
		_n2: $ => choice($.id, 'c', seq($.id, optional($.n1), $.n3), '('),
		n3: $ => choice(seq(repeat($.n1), repeat('('), $._n2, 'b'), seq($.id, $.id)),`},
	{rule: "nor while there are several ways to the place", text: "..⟦→c⟧((⟪→(⟫cc.++.((", file: "several_ways", lang: `
		root: $ => repeat($.n1),
		n1: $ => choice(seq('c', $.n1, $.n1), $._n2, seq('+', optional($.n1)), '('),
		_n2: $ => choice(seq($._n2, $._n2, $.n1), seq($.n1, '+', $.n1), '.'),`},
	{rule: "the parts of a list before the start are one node", text: "bb,),⟦→b⟧", file: "list_parts", lang: `
		root: $ => repeat($.n3),
		n2: $ => ',',
		n3: $ => choice('b', prec.right(2, seq(optional($.n2), ')')), ','),`},
	{rule: "and so are the two of a pair", text: "))---⟦-→⟧a z", lang: `
		root: $ => repeat(choice($.n2, $.n1)),
		n1: $ => $.id,
		n2: $ => choice(seq(')', repeat(seq($.n2, repeat('-'))), $.id), '-'),`},
	{rule: "also when the stack grows", text: ",,,a⟪→a⟫,a", lang: `
		root: $ => repeat($.n1),
		n1: $ => choice(seq(repeat('a'), ','), 'a'),`},
	{rule: "the state after a part of a list is the one after the list", text: ".aaa ⟦a→a ⟧.", lang: `
		root: $ => repeat($.n2),
		n2: $ => choice(prec.right(0, seq('.', repeat($.n2))), 'a'),`},
	{rule: "but tables can leave two parts open before the start", text: "b⟦→bb+⟧+++⟪→ ⟫", file: "open_before_start", lang: `
		root: $ => repeat(choice($.n2, $.n1)),
		n1: $ => '+',
		n2: $ => choice(prec.right(2, seq($.n2, $.n1, '+', $.n1)), 'b'),`},
	{rule: "and before the stop", text: "⟪a→⟫-z-⟦→a⟧", file: "open_before_stop", lang: `
		root: $ => repeat(choice($.n2, $.n3)),
		n2: $ => choice(seq($.id, optional($.n3)), 'a'),
		n3: $ => choice(prec.right(2, $.n2), '-'),`},
	{rule: "no choice looks into a balanced list", text: "+,a#+,,a⟦b→⟧", far: true, lang: `
		root: $ => repeat($._n4),
		n2: $ => seq(optional($._n3), 'a'),
		_n3: $ => $._n4,
		_n4: $ => choice('+', $.n2, 'ab', ','),`},
	{rule: "but a list is balanced only if two of its parts are in one node, not if a part has two children", text: "(,a,a,a⟦→,a⟧,a,a)", lang: `
		root: $ => repeat($.n1),
		n1: $ => seq('(', repeat(seq(',', $.n2)), repeat(seq(',', $.n3)), ')'),
		n2: $ => 'a',
		n3: $ => 'a',`},
	{rule: "an edit of text that the parser does not read moves no place", text: "⟦.→.⟧.b.,,⟪→.⟫,c%⟦→b⟧", end: 8, lang: `
		root: $ => $.n2,
		n1: $ => prec.left(2, seq($._n4, ',', $._n4)),
		n2: $ => choice(seq('.', $.n1), seq($._n4, $.id)),
		n3: $ => seq(repeat($._n4), ',', optional($._n4)),
		_n4: $ => choice(seq('.', repeat(seq($._n4, '.')), $.n3), $.id),`},
	{rule: "a keyword that begins an old node can be a word", text: ",a⟦→ a⟧,a b", lang: `
		root: $ => repeat($.n1),
		n1: $ => choice(seq(',', $.id), $._n2, 'b'),
		_n2: $ => seq(repeat($._n2), $.n1, $.id),`},
	{rule: "after an error too, what a version has read counts if the parser went on in two ways", text: "⟦,→⟧{kn-x;a;a;a;a;⟪a→!⟫;a;}", lang: `
		root: $ => repeat($.n1),
		n1: $ => choice(seq('{', repeat($.n1), '}'), seq(choice('a', '!'), ';'), seq('k', $.n3, '-', 'x', ';'), prec.dynamic(1, seq('k', $.n2, '-', /x[a;]*!/, ';'))),
		n2: $ => 'n',
		n3: $ => 'n',`},
	{rule: "also if versions that the error made were still alive", text: strings.Repeat("z", 210) + "⟦→;⟧{kn-x;" + strings.Repeat("a;", 20) + "⟪a→!⟫;a;}", lang: `
		root: $ => repeat($.n1),
		n1: $ => choice(seq('{', repeat($.n1), '}'), seq(choice('a', '!', /z+/), ';'), seq('k', $.n3, '-', 'x', ';'), prec.dynamic(1, seq('k', $.n2, '-', /x[a;]*!/, ';'))),
		n2: $ => 'n',
		n3: $ => 'n',`},
}

// localSteps reads the edits of an example: the text before them, and the edits before each
// reparse.
func localSteps(marked string) (src string, steps [][]func(string) (string, gts.InputEdit)) {
	steps = make([][]func(string) (string, gts.InputEdit), 1, 2)
	if strings.Contains(marked, "⟪") {
		steps = steps[:2]
	}
	var shift [2]int // where an edit is depends on the ones before it, of its step and of the first
	for rest := marked; ; {
		i := strings.IndexAny(rest, "⟦⟪")
		if i < 0 {
			return src + rest, steps
		}
		src += rest[:i]
		step, end := 0, "⟧"
		if strings.HasPrefix(rest[i:], "⟪") {
			step, end = 1, "⟫"
		}
		edit, after, _ := strings.Cut(rest[i+len("⟦"):], end)
		was, now, _ := strings.Cut(edit, "→")
		at := len(src) + shift[step]
		for i := step; i < len(shift); i++ {
			shift[i] += len(now) - len(was)
		}
		steps[step] = append(steps[step], func(text string) (string, gts.InputEdit) {
			return localEdit(text, at, at+len(was), now)
		})
		src, rest = src+was, after
	}
}

// TestLocalReparseRules parses the examples again after their edits.
func TestLocalReparseRules(t *testing.T) {
	for _, c := range localRules {
		lt := &localTester{t: t, name: c.rule}
		if strings.Contains(c.lang, "=>") {
			defer localCertify()()
			lang, err := localGrammar(c.lang)
			if c.file != "" {
				lang, err = localFile(c.file)
			}
			if err != nil {
				t.Fatalf("%s: %v", c.rule, err)
			}
			lt.lang, lt.parser = lang, gts.NewParser(lang)
		} else {
			real := newLocalTester(t, c.lang)
			lt.lang, lt.parser = real.lang, real.parser
		}
		src, steps := localSteps(c.text)
		if c.end != 0 {
			lt.ranges = sameRanges
			lt.parser.SetIncludedRanges([]gts.Range{{EndByte: uint32(c.end), EndPoint: pointIn(src, c.end)}})
		}
		tree, local := lt.parse(src), false
		for _, edits := range steps {
			next := src
			for _, edit := range edits {
				var e gts.InputEdit
				next, e = edit(next)
				tree.Edit(e)
			}
			tree, local = lt.step(src, next, tree)
			src = next
		}
		tree.Release()
		if local == c.far {
			t.Errorf("%s: %q: local reparse %v, want %v", c.rule, c.text, local, !c.far)
		}
	}
}

// randomGrammar is a small random grammar in the notation of a grammar.js.
type randomGrammar struct {
	*rand.Rand
	names  []string // of the rules; the first is the root
	tokens []string
	word   bool // it has the word token id
	scans  bool // it has the tokens of localScanner
	parts  bool // its comments have two tokens
	notes  bool // its rules have comments too
	rules  map[string]randomRule
}

// randomRule is a rule and a way to write a text of it.
type randomRule struct {
	js    string
	empty bool // it can match no token
	sure  bool // it always has a token of its own
	write func(b *strings.Builder, depth int)
}

func newRandomGrammar(seed int64) *randomGrammar {
	g := &randomGrammar{Rand: rand.New(rand.NewSource(seed)), names: []string{"root"}, rules: map[string]randomRule{}}
	for i := 2 + g.Intn(4); i > 0; i-- {
		g.names = append(g.names, g.pick("", "", "_")+"n"+fmt.Sprint(i))
	}
	g.tokens = []string{"a", "b", "c", "ab", "a b", "(", ")", ",", "+", "-", "."}
	g.Shuffle(len(g.tokens), func(i, k int) { g.tokens[i], g.tokens[k] = g.tokens[k], g.tokens[i] })
	g.tokens = g.tokens[:2+g.Intn(5)]
	g.word, g.scans, g.parts, g.notes = g.Intn(4) == 0, g.Intn(3) == 0, g.Intn(3) == 0, g.Intn(6) == 0
	root := g.symbol(1)
	if g.Intn(4) != 0 {
		root = g.repeat(root)
	}
	g.rules["root"] = root
	for i := range g.names[1:] {
		g.rules[g.names[i+1]] = g.body(i + 1)
	}
	return g
}

func (g *randomGrammar) pick(of ...string) string { return of[g.Intn(len(of))] }

func (g *randomGrammar) js() string {
	var b strings.Builder
	for _, name := range g.names {
		fmt.Fprintf(&b, "%s: $ => %s,\n", name, g.rules[name].js)
	}
	if g.parts {
		b.WriteString("note: $ => seq('#', /[ab]+/),\n")
	}
	return b.String()
}

// text writes a text of the grammar.
func (g *randomGrammar) text() string {
	var b strings.Builder
	g.rules["root"].write(&b, 0)
	return b.String()
}

// gaps puts other texts between the parts of a text, and returns the ranges without them. Some
// ranges touch, and some are empty.
func (g *randomGrammar) gaps(text string) (src string, ranges []gts.Range) {
	for parts := 1 + g.Intn(3); text != ""; parts-- {
		n := len(text)
		if parts > 1 {
			n = 1 + g.Intn(n)
		}
		if g.Intn(4) != 0 {
			src += "%" + g.text()
		}
		start := len(src)
		if g.Intn(4) == 0 {
			ranges = append(ranges, gts.Range{StartByte: uint32(start), EndByte: uint32(start)})
		}
		src, text = src+text[:n], text[n:]
		ranges = append(ranges, gts.Range{StartByte: uint32(start), EndByte: uint32(len(src))})
	}
	src += g.pick("", "%")
	for i := range ranges {
		r := &ranges[i]
		r.StartPoint, r.EndPoint = ccorePoint([]byte(src), int(r.StartByte)), ccorePoint([]byte(src), int(r.EndByte))
	}
	return src, ranges
}

// fewer leaves out one of several ranges now and then.
func (g *randomGrammar) fewer(ranges []gts.Range) []gts.Range {
	if len(ranges) > 1 && g.Intn(8) == 0 {
		i := g.Intn(len(ranges))
		return slices.Delete(ranges, i, i+1)
	}
	return ranges
}

// blank writes what may stand between two tokens.
func (g *randomGrammar) blank(b *strings.Builder) {
	b.WriteString(g.pick("", "", "", "", "", "", " ", " ", " ", "\n", " #a\n", "#ab\n"))
}

func (g *randomGrammar) token() randomRule {
	if g.word && g.Intn(3) == 0 {
		return randomRule{js: "$.id", sure: true, write: func(b *strings.Builder, _ int) {
			b.WriteString(g.pick("a", "b", "ab", "ac", "z") + g.pick("", " "))
			g.blank(b)
		}}
	}
	tok := g.pick(g.tokens...)
	js := "'" + tok + "'"
	switch {
	case g.scans && g.Intn(2) == 0:
		tok, js = "|", g.pick("$._e0", "$._e1", "seq($._e2, '|')", "'|'")
	case g.notes && g.Intn(6) == 0:
		tok, js = "#a\n", "$.note"
	}
	return randomRule{js: js, sure: true, write: func(b *strings.Builder, _ int) {
		b.WriteString(tok)
		g.blank(b)
	}}
}

func (g *randomGrammar) symbol(from int) randomRule {
	name := g.names[from+g.Intn(len(g.names)-from)]
	return randomRule{js: "$." + name, write: func(b *strings.Builder, depth int) { g.rules[name].write(b, depth+1) }}
}

func (g *randomGrammar) repeat(r randomRule) randomRule {
	return randomRule{js: "repeat(" + r.js + ")", empty: true, write: func(b *strings.Builder, depth int) {
		most := 4
		if depth == 0 {
			most = 9
		} else if depth > 6 || b.Len() > 80 {
			most = 1
		}
		for n := g.Intn(most); n > 0; n-- {
			r.write(b, depth+1)
		}
	}}
}

func (g *randomGrammar) optional(r randomRule) randomRule {
	return randomRule{js: "optional(" + r.js + ")", empty: true, write: func(b *strings.Builder, depth int) {
		if depth < 7 && g.Intn(2) == 0 {
			r.write(b, depth+1)
		}
	}}
}

func (g *randomGrammar) seq(kids ...randomRule) randomRule {
	if len(kids) == 1 {
		return kids[0]
	}
	all := randomRule{empty: true, write: func(b *strings.Builder, depth int) {
		for _, k := range kids {
			k.write(b, depth)
		}
	}}
	var js []string
	for _, k := range kids {
		js = append(js, k.js)
		all.empty = all.empty && k.empty
		all.sure = all.sure || k.sure
	}
	all.js = "seq(" + strings.Join(js, ", ") + ")"
	return all
}

// part makes a part of a sequence.
func (g *randomGrammar) part(depth int) randomRule {
	full := func() (r randomRule) { // one that cannot be empty
		for r = g.part(depth + 1); r.empty; r = g.part(depth + 1) {
		}
		return r
	}
	switch k := g.Intn(12); {
	case k < 4 || depth > 1 && k%2 == 0:
		return g.token()
	case k < 8 || depth > 1:
		return g.symbol(1)
	case k < 10:
		r := full()
		if g.Intn(3) == 0 {
			r = g.seq(r, g.part(depth+1))
		}
		return g.repeat(r)
	case k == 10:
		return g.optional(full())
	}
	r := g.token()
	if g.Intn(2) == 0 {
		r = g.symbol(1)
	}
	r.js = "alias(" + r.js + ", " + g.pick("$.x", "$.y", "'x'") + ")"
	return r
}

// body makes the rule of the i-th name.
func (g *randomGrammar) body(i int) randomRule {
	var ways []randomRule
	for last := false; !last; {
		var kids []randomRule
		if last = len(ways) == 3 || len(ways) > 0 && g.Intn(3) == 0; last { // the text ends somewhere
			kids = append(kids, g.token())
		}
		for n := g.Intn(4); n >= 0 && !last; n-- {
			kids = append(kids, g.part(0))
		}
		if !g.seq(kids...).sure { // no way from a rule to itself without a token
			if i+1 < len(g.names) && g.Intn(3) == 0 {
				kids = []randomRule{g.symbol(i + 1)}
			} else {
				at := g.Intn(len(kids) + 1)
				kids = append(kids[:at:at], append([]randomRule{g.token()}, kids[at:]...)...)
			}
		}
		if k := g.Intn(len(kids)); g.Intn(4) == 0 && !kids[k].empty {
			kids[k].js = "field('f', " + kids[k].js + ")"
		}
		way := g.seq(kids...)
		switch g.Intn(8) {
		case 0, 1:
			way.js = fmt.Sprintf("prec.dynamic(%d, %s)", g.Intn(5)-2, way.js)
		case 2:
			way.js = fmt.Sprintf("prec.left(%d, %s)", g.Intn(3), way.js)
		case 3:
			way.js = fmt.Sprintf("prec.right(%d, %s)", g.Intn(3), way.js)
		}
		ways = append(ways, way)
	}
	var js []string
	for _, w := range ways {
		js = append(js, w.js)
	}
	return randomRule{js: "choice(" + strings.Join(js, ", ") + ")", write: func(b *strings.Builder, depth int) {
		k := g.Intn(len(ways))
		if depth > 6 || b.Len() > 80 {
			k = len(ways) - 1
		}
		ways[k].write(b, depth)
	}}
}

// randomReparses edits texts of the random grammar that the seed makes. After an edit that makes
// an error it goes on for a while, and then back to the last text without one. It returns the
// number of local reparses, how many of them started from a text with an error, and how many
// reparses found an error that is none (localTester.step).
func randomReparses(t *testing.T, seed int64) (local, repairs, missed int) {
	g := newRandomGrammar(seed)
	lang, err := localGrammar(g.js())
	if err != nil {
		if strings.Contains(err.Error(), "Unresolved conflict") {
			return 0, 0, 0 // between two repeats, which a grammar cannot declare
		}
		t.Fatalf("seed %d: %v in\n%s", seed, err, g.js())
	}
	name := fmt.Sprintf("seed %d, with\n%s", seed, g.js())
	lt := &localTester{t: t, name: name, lang: lang, parser: gts.NewParser(lang), random: true}
	for texts := 3; texts > 0; texts-- {
		src := g.text()
		var ranges []gts.Range
		if lt.ranges = nil; g.Intn(3) == 0 {
			lt.ranges = g.fewer
			src, ranges = g.gaps(src)
		}
		lt.parser.SetIncludedRanges(ranges)
		tree := lt.parse(src)
		if tree.RootNode().HasError() {
			tree.Release()
			continue
		}
		valid := src // the last text without an error
		for step := 0; step < 16; step++ {
			next := src
			for edits := 1 + g.Intn(5)/4; edits > 0; edits-- {
				start, end := g.Intn(len(next)+1), 0
				if end = start + g.Intn(3); g.Intn(2) == 0 || end > len(next) {
					end = start
				}
				var b strings.Builder
				switch g.Intn(4) {
				case 0, 1:
					g.token().write(&b, 0)
				case 2:
					g.rules[g.names[1+g.Intn(len(g.names)-1)]].write(&b, 5)
				}
				var e gts.InputEdit
				next, e = localEdit(next, start, end, b.String())
				tree.Edit(e)
			}
			broken := tree.RootNode().HasError()
			count := func(quick bool) {
				if quick && broken {
					repairs++
				}
				if quick {
					local++
				}
				broken = tree.RootNode().HasError()
			}
			var quick bool
			tree, quick = lt.step(src, next, tree)
			if count(quick); broken && g.Intn(2) == 0 || len(next) > 200 {
				tree, quick = lt.back(next, valid, tree)
				count(quick)
				next = valid
			}
			if src = next; !broken {
				valid = src
			}
		}
		tree.Release()
	}
	return local, repairs, lt.missed
}

// TestLocalReparseInRandomGrammars looks for a local reparse that goes wrong.
func TestLocalReparseInRandomGrammars(t *testing.T) {
	defer localCertify()()
	grammars, local, repairs, missed := 150, 0, 0, 0
	if raceEnabled {
		grammars = 30
	}
	for seed := 0; seed < grammars; seed++ {
		n, r, m := randomReparses(t, int64(seed))
		local, repairs, missed = local+n, repairs+r, missed+m
	}
	if missed > repairs/1000 {
		t.Errorf("%d reparses found an error where a fresh parse finds none", missed)
	}
	if t.Logf("%d grammars, %d local reparses, %d after an error", grammars, local, repairs); local < 10*grammars || repairs < 5*grammars {
		t.Errorf("%d local reparses in %d grammars, %d after an error: the test compares too little", local, grammars, repairs)
	}
}

// FuzzLocalReparse does the same for other seeds.
func FuzzLocalReparse(f *testing.F) {
	f.Add(int64(-1))
	f.Fuzz(func(t *testing.T, seed int64) {
		defer localCertify()()
		randomReparses(t, seed)
	})
}
