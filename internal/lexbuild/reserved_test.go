package lexbuild

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Fixtures for reserved words, written by hand from the generator's output. The two grammars were
// run through tree-sitter 0.27.1; the reference rows are given in each comment (in parser.c the
// table ts_reserved_words has one row per distinct set of a parse state, row 0 empty). The port
// carries the grammar's own sets in declaration order ("global" first, id 0) and the id of the
// innermost reserved(...) on each step.

func setNames(p *Prepared, s *TokenSet) []string {
	var out []string
	for _, sy := range s.symbols() {
		out = append(out, p.Lex.Variables[sy.Index].Ident)
	}
	return out
}

func stepsOf(p *Prepared, prod Production) (names []string, reserved []uint16) {
	for _, st := range prod.Steps {
		if st.Symbol.IsTerminal() {
			names = append(names, p.Lex.Variables[st.Symbol.Index].Ident)
		} else {
			names = append(names, "$"+p.Syntax.Variables[st.Symbol.Index].Ident)
		}
		reserved = append(reserved, st.Reserved)
	}
	return
}

// Reference: ts_reserved_words rows [1] = {if} and [2] = {if, else}; the parse state after "if"
// has reserved_word_set_id 1 (the set "kw", declared second) and the state after "else" has
// id 2 (the set "global").
func TestReservedFixtureOne(t *testing.T) {
	p, err := Prepare([]byte(`{"name":"t","word":"identifier",
 "reserved":{"global":[{"type":"STRING","value":"if"},{"type":"STRING","value":"else"}],"kw":[{"type":"STRING","value":"if"}]},
 "rules":{
  "source":{"type":"REPEAT1","content":{"type":"SYMBOL","name":"stmt"}},
  "stmt":{"type":"CHOICE","members":[
     {"type":"SEQ","members":[{"type":"STRING","value":"if"},{"type":"RESERVED","context_name":"kw","content":{"type":"SYMBOL","name":"identifier"}}]},
     {"type":"SEQ","members":[{"type":"STRING","value":"else"},{"type":"SYMBOL","name":"identifier"}]}]},
  "identifier":{"type":"PATTERN","value":"[a-z]+"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Syntax.ReservedWordSets) != 2 {
		t.Fatalf("%d sets", len(p.Syntax.ReservedWordSets))
	}
	if got := setNames(p, &p.Syntax.ReservedWordSets[0]); !reflect.DeepEqual(got, []string{"if", "else"}) && !reflect.DeepEqual(got, []string{"else", "if"}) {
		t.Errorf("set 0 (global): %v", got)
	}
	if got := setNames(p, &p.Syntax.ReservedWordSets[1]); !reflect.DeepEqual(got, []string{"if"}) {
		t.Errorf("set 1 (kw): %v", got)
	}
	var found [][2]interface{}
	for i, v := range p.Syntax.Variables {
		if v.Ident != "stmt" {
			continue
		}
		vp := p.Syntax.VarProds[i]
		for _, prod := range p.Syntax.Productions[vp[0]:vp[1]] {
			n, r := stepsOf(p, prod)
			found = append(found, [2]interface{}{n, r})
		}
	}
	want := [][2]interface{}{
		{[]string{"if", "identifier"}, []uint16{0, 1}},
		{[]string{"else", "identifier"}, []uint16{0, 0}},
	}
	if !reflect.DeepEqual(found, want) {
		t.Errorf("stmt productions: %v, want %v", found, want)
	}
}

// Reference: rows [1] = {if} (state 3, after "let": the identifier is read under "kw") and
// [2] = {if, else} (state 5, after the first identifier: the second one is read under "global"). The
// inner reserved(...) wins inside the outer one, and a step outside both has id 0.
func TestReservedFixtureTwoNested(t *testing.T) {
	p, err := Prepare([]byte(`{"name":"t","word":"identifier",
 "reserved":{"global":[{"type":"STRING","value":"if"},{"type":"STRING","value":"else"}],"kw":[{"type":"STRING","value":"if"}]},
 "rules":{
  "source":{"type":"SEQ","members":[{"type":"STRING","value":"let"},
    {"type":"RESERVED","context_name":"kw","content":{"type":"SEQ","members":[{"type":"SYMBOL","name":"identifier"},
       {"type":"RESERVED","context_name":"global","content":{"type":"SYMBOL","name":"identifier"}}]}},
    {"type":"CHOICE","members":[{"type":"STRING","value":"if"},{"type":"STRING","value":"else"}]}]},
  "identifier":{"type":"PATTERN","value":"[a-z]+"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	var found [][2]interface{}
	vp := p.Syntax.VarProds[0]
	for _, prod := range p.Syntax.Productions[vp[0]:vp[1]] {
		n, r := stepsOf(p, prod)
		found = append(found, [2]interface{}{n, r})
	}
	want := [][2]interface{}{
		{[]string{"let", "identifier", "identifier", "if"}, []uint16{0, 1, 0, 0}},
		{[]string{"let", "identifier", "identifier", "else"}, []uint16{0, 1, 0, 0}},
	}
	if !reflect.DeepEqual(found, want) {
		t.Errorf("source productions: %v, want %v", found, want)
	}
}

func reservedRepeatProds(p *Prepared, varName string) (prods [][]string, reserved [][]uint16, found bool) {
	for i, v := range p.Syntax.Variables {
		if v.Ident != varName {
			continue
		}
		found = true
		vp := p.Syntax.VarProds[i]
		for _, prod := range p.Syntax.Productions[vp[0]:vp[1]] {
			n, r := stepsOf(p, prod)
			prods = append(prods, n)
			reserved = append(reserved, r)
		}
	}
	return prods, reserved, found
}

func reservedRepeatVarNames(p *Prepared) []string {
	var out []string
	for _, v := range p.Syntax.Variables {
		out = append(out, v.Ident)
	}
	return out
}

func reservedRepeatLexNames(p *Prepared) []string {
	var out []string
	for _, v := range p.Lex.Variables {
		out = append(out, v.Ident)
	}
	return out
}

func reservedRepeatHas(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

const reservedRepeatMainGrammar = `{"name":"t","extras":[],"reserved":{"global":[]},"rules":{"source":{"type":"SEQ","members":[{"type":"STRING","value":"x"},{"type":"RESERVED","context_name":"global","content":{"type":"REPEAT1","content":{"type":"STRING","value":"y"}}}]}}}`

func TestReservedRepeatPreparation(t *testing.T) {
	// Reserved REPEAT1, as tree-sitter CLI 0.27.1 generates it (generate
	// --abi 15; TestReservedRepeatGeneratorParity): the generator accepts
	// the grammar, creates no source_repeat1 auxiliary symbol, and emits
	// REDUCE(sym_source, 1) -- the production is the shortened [x], the
	// repeat inside RESERVED dropped, exactly as this port prepares it.
	// Per the parity rule this pins agreement; do not expand the repeat
	// in expandRoot and do not turn the surviving repeat into a flatten
	// failure. The y token is still extracted (token extraction descends
	// into RESERVED and REPEAT1), as the generator's lexer also carries it.
	p, err := Prepare([]byte(reservedRepeatMainGrammar))
	if err != nil {
		t.Fatalf("reserved REPEAT1: Prepare: %v", err)
	}
	prods, reserved, _ := reservedRepeatProds(p, "source")
	if want := [][]string{{"x"}}; !reflect.DeepEqual(prods, want) {
		t.Errorf("reserved REPEAT1: source productions %v, want %v", prods, want)
	}
	if want := [][]uint16{{0}}; !reflect.DeepEqual(reserved, want) {
		t.Errorf("reserved REPEAT1: reserved ids %v, want %v", reserved, want)
	}
	if reservedRepeatHas(reservedRepeatVarNames(p), "source_repeat1") {
		t.Errorf("reserved REPEAT1: syntax variables %v, want no source_repeat1 (generator agreement)", reservedRepeatVarNames(p))
	}
	for _, tok := range []string{"x", "y"} {
		if !reservedRepeatHas(reservedRepeatLexNames(p), tok) {
			t.Errorf("reserved REPEAT1: lex variables %v, want token %q present", reservedRepeatLexNames(p), tok)
		}
	}
	if len(p.Syntax.ReservedWordSets) != 1 || len(setNames(p, &p.Syntax.ReservedWordSets[0])) != 0 {
		t.Errorf("reserved REPEAT1: reserved sets %d, want one empty set", len(p.Syntax.ReservedWordSets))
	}

	// Control without RESERVED: same expansion.
	control := []byte(`{"name":"t","extras":[],"rules":{"source":{"type":"SEQ","members":[{"type":"STRING","value":"x"},{"type":"REPEAT1","content":{"type":"STRING","value":"y"}}]}}}`)
	p, err = Prepare(control)
	if err != nil {
		t.Fatalf("control: Prepare: %v", err)
	}
	prods, _, _ = reservedRepeatProds(p, "source")
	if want := [][]string{{"x", "$source_repeat1"}}; !reflect.DeepEqual(prods, want) {
		t.Errorf("control: source productions %v, want %v", prods, want)
	}
	if !reservedRepeatHas(reservedRepeatVarNames(p), "source_repeat1") {
		t.Errorf("control: syntax variables %v, want source_repeat1 present", reservedRepeatVarNames(p))
	}

	// Reserved REPEAT (zero or more): the generator likewise drops it,
	// leaving the shortened production [x] and no auxiliary symbol.
	repeat := []byte(`{"name":"t","extras":[],"reserved":{"global":[]},"rules":{"source":{"type":"SEQ","members":[{"type":"STRING","value":"x"},{"type":"RESERVED","context_name":"global","content":{"type":"REPEAT","content":{"type":"STRING","value":"y"}}}]}}}`)
	p, err = Prepare(repeat)
	if err != nil {
		t.Fatalf("reserved REPEAT: Prepare: %v", err)
	}
	prods, _, _ = reservedRepeatProds(p, "source")
	if want := [][]string{{"x"}}; !reflect.DeepEqual(prods, want) {
		t.Errorf("reserved REPEAT: source productions %v, want %v", prods, want)
	}
	if reservedRepeatHas(reservedRepeatVarNames(p), "source_repeat1") {
		t.Errorf("reserved REPEAT: syntax variables %v, want no source_repeat1 (generator agreement)", reservedRepeatVarNames(p))
	}

	// Reserved literal without repetition: y is required, under the global set.
	literal := []byte(`{"name":"t","extras":[],"reserved":{"global":[]},"rules":{"source":{"type":"SEQ","members":[{"type":"STRING","value":"x"},{"type":"RESERVED","context_name":"global","content":{"type":"STRING","value":"y"}}]}}}`)
	p, err = Prepare(literal)
	if err != nil {
		t.Fatalf("reserved literal: Prepare: %v", err)
	}
	prods, reserved, _ = reservedRepeatProds(p, "source")
	if want := [][]string{{"x", "y"}}; !reflect.DeepEqual(prods, want) {
		t.Errorf("reserved literal: source productions %v, want %v", prods, want)
	}
	if want := [][]uint16{{0, 0}}; !reflect.DeepEqual(reserved, want) {
		t.Errorf("reserved literal: reserved ids %v, want %v", reserved, want)
	}

	// Unknown reserved context: rejected.
	unknown := []byte(`{"name":"t","extras":[],"reserved":{"global":[]},"rules":{"source":{"type":"SEQ","members":[{"type":"STRING","value":"x"},{"type":"RESERVED","context_name":"nope","content":{"type":"REPEAT1","content":{"type":"STRING","value":"y"}}}]}}}`)
	if _, err := Prepare(unknown); err == nil {
		t.Fatal("unknown context: Prepare accepted, want error")
	} else if got, want := err.Error(), "No such reserved word set: nope"; got != want {
		t.Fatalf("unknown context: error = %q, want %q", got, want)
	}
}

var reservedRepeatReduceRe = regexp.MustCompile(`REDUCE\((\w+), (\d+),`)

// TestReservedRepeatGeneratorParity compares Prepare with tree-sitter 0.27.1
// on repetitions inside RESERVED: acceptance or rejection, the auxiliary
// repeat symbols, the source production lengths (from the generator's
// REDUCE actions), the extracted tokens and the reserved word sets.
func TestReservedRepeatGeneratorParity(t *testing.T) {
	bin := os.Getenv(genEnv)
	if bin == "" {
		t.Skipf("%s is not set: no generator to compare with", genEnv)
	}
	ctx := context.Background()
	root := t.TempDir()
	cases := []struct {
		name string
		text string
	}{
		{"reserved-repeat1", reservedRepeatMainGrammar},
		{"control", `{"name":"t","extras":[],"rules":{"source":{"type":"SEQ","members":[{"type":"STRING","value":"x"},{"type":"REPEAT1","content":{"type":"STRING","value":"y"}}]}}}`},
		{"reserved-repeat", `{"name":"t","extras":[],"reserved":{"global":[]},"rules":{"source":{"type":"SEQ","members":[{"type":"STRING","value":"x"},{"type":"RESERVED","context_name":"global","content":{"type":"REPEAT","content":{"type":"STRING","value":"y"}}}]}}}`},
		{"reserved-literal", `{"name":"t","extras":[],"reserved":{"global":[]},"rules":{"source":{"type":"SEQ","members":[{"type":"STRING","value":"x"},{"type":"RESERVED","context_name":"global","content":{"type":"STRING","value":"y"}}]}}}`},
		{"unknown-context", `{"name":"t","extras":[],"reserved":{"global":[]},"rules":{"source":{"type":"SEQ","members":[{"type":"STRING","value":"x"},{"type":"RESERVED","context_name":"nope","content":{"type":"REPEAT1","content":{"type":"STRING","value":"y"}}}]}}}`},
	}
	for i, c := range cases {
		name := fmt.Sprintf("g%d", i)
		dir := filepath.Join(root, name)
		genOK, msg := runGenerator(ctx, bin, dir, c.text)
		p, perr := Prepare([]byte(c.text))
		if !genOK && perr != nil {
			if c.name == "unknown-context" {
				if !strings.Contains(perr.Error(), "No such reserved word set: nope") {
					t.Errorf("%s: Go error %q, want the unknown reserved set", c.name, perr.Error())
				}
				if !strings.Contains(msg, "No such reserved word set: nope") {
					t.Errorf("%s: generator output %q, want the unknown reserved set", c.name, oneLine(msg, 200))
				}
			}
			t.Logf("%s: both reject (generator: %s)", c.name, oneLine(msg, 120))
			continue
		}
		if genOK != (perr == nil) {
			t.Errorf("%s: generator ok=%v (%s), Prepare err=%v", c.name, genOK, oneLine(msg, 160), perr)
			continue
		}
		ref := loadRef(t, root, name)
		// Nonterminal symbols: sym_/aux_sym_ enum names vs syntax variables.
		cNonterms := map[string]bool{}
		cTokens := map[string]bool{}
		for _, en := range ref.enumNames {
			switch {
			case strings.HasPrefix(en, "aux_sym_"):
				cNonterms[strings.TrimPrefix(en, "aux_sym_")] = true
			case strings.HasPrefix(en, "sym_"):
				cNonterms[strings.TrimPrefix(en, "sym_")] = true
			case strings.HasPrefix(en, "anon_sym_"):
				cTokens[strings.TrimPrefix(en, "anon_sym_")] = true
			}
		}
		goNonterms := map[string]bool{}
		for _, v := range reservedRepeatVarNames(p) {
			goNonterms[v] = true
		}
		if !reflect.DeepEqual(cNonterms, goNonterms) {
			t.Errorf("%s: generator nonterminals %v, Go syntax variables %v", c.name, cNonterms, goNonterms)
		}
		for _, tok := range []string{"x", "y"} {
			if cTokens[tok] != reservedRepeatHas(reservedRepeatLexNames(p), tok) {
				t.Errorf("%s: token %q: generator present=%v, Go lex variables %v", c.name, tok, cTokens[tok], reservedRepeatLexNames(p))
			}
		}
		// Source production lengths: generator REDUCE(sym_source, n) actions
		// vs the lengths of the Go source productions.
		cLens := map[int]bool{}
		for _, m := range reservedRepeatReduceRe.FindAllStringSubmatch(ref.parserC, -1) {
			if m[1] == "sym_source" {
				var n int
				fmt.Sscanf(m[2], "%d", &n)
				cLens[n] = true
			}
		}
		goLens := map[int]bool{}
		prods, _, _ := reservedRepeatProds(p, "source")
		for _, prod := range prods {
			goLens[len(prod)] = true
		}
		if !reflect.DeepEqual(cLens, goLens) {
			t.Errorf("%s: generator source REDUCE lengths %v, Go production lengths %v (productions %v)", c.name, cLens, goLens, prods)
		}
		// Reserved word sets: total symbols across all sets (all empty here).
		cRes := 0
		for _, syms := range ref.reserved {
			cRes += len(syms)
		}
		goRes := 0
		for i := range p.Syntax.ReservedWordSets {
			goRes += len(setNames(p, &p.Syntax.ReservedWordSets[i]))
		}
		if cRes != goRes {
			t.Errorf("%s: generator reserved symbols %d, Go %d", c.name, cRes, goRes)
		}
		t.Logf("%s: both accept; nonterminals %v, source lengths %v", c.name, goNonterms, goLens)
	}
}
