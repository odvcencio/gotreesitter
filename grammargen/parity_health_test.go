package grammargen

import (
	"errors"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestParityHealthUsesTreeStatus covers A8-09: parse health must come from
// tree status, not substrings of the named-node serialization.
func TestParityHealthUsesTreeStatus(t *testing.T) {
	// Clean ordinary parse.
	jsonLang, err := GenerateLanguage(JSONGrammar())
	if err != nil {
		t.Fatalf("GenerateLanguage(JSON): %v", err)
	}
	cleanTree, err := gotreesitter.NewParser(jsonLang).Parse([]byte(`{"a": 1}`))
	if err != nil {
		t.Fatalf("clean parse: %v", err)
	}
	defer cleanTree.Release()
	if !cleanParityParse(cleanTree, nil) {
		t.Fatalf("clean JSON parse classified unhealthy: %s", cleanTree.RootNode().SExpr(jsonLang))
	}

	// Missing anonymous semicolon: the named-node serialization does not
	// contain MISSING, but the tree carries a missing ";" child.
	cLang := grammars.CLanguage()
	if cLang == nil {
		t.Fatal("C language unavailable")
	}
	cTree, err := gotreesitter.NewParser(cLang).Parse([]byte("int a\n"))
	if err != nil {
		t.Fatalf("C parse: %v", err)
	}
	defer cTree.Release()
	cRoot := cTree.RootNode()
	if cRoot == nil || !cRoot.HasErrorOrMissing() {
		t.Fatalf("C witness root = %#v, want HasErrorOrMissing", cRoot)
	}
	if cleanParityParse(cTree, nil) {
		t.Fatalf("missing-semicolon C parse classified clean: %s", cRoot.SExpr(cLang))
	}

	// Missing named child: a required value inside braces parses "{}" only
	// via recovery, so it must not be clean.
	reqGrammar := NewGrammar("parity_health_missing_named")
	reqGrammar.Define("document", Seq(Str("{"), Sym("value"), Str("}")))
	reqGrammar.Define("value", Token(Pat(`[0-9]+`)))
	reqGrammar.SetExtras(Pat(`\s`))
	reqLang, err := GenerateLanguage(reqGrammar)
	if err != nil {
		t.Fatalf("GenerateLanguage(missing-named): %v", err)
	}
	missTree, err := gotreesitter.NewParser(reqLang).Parse([]byte("{}"))
	if err != nil {
		t.Fatalf("missing-named parse: %v", err)
	}
	defer missTree.Release()
	if missTree.RootNode() != nil && !missTree.RootNode().HasErrorOrMissing() {
		t.Fatalf("missing-named witness unexpectedly clean via flags: %s", missTree.RootNode().SExpr(reqLang))
	}
	if cleanParityParse(missTree, nil) {
		t.Fatalf("missing named child classified clean: %s", missTree.RootNode().SExpr(reqLang))
	}

	// Real ERROR node.
	badTree, err := gotreesitter.NewParser(jsonLang).Parse([]byte(`{1: "value"}`))
	if err != nil {
		t.Fatalf("error parse: %v", err)
	}
	defer badTree.Release()
	if badTree.RootNode() == nil || !badTree.RootNode().HasError() {
		t.Fatalf("error witness root = %#v, want HasError", badTree.RootNode())
	}
	if cleanParityParse(badTree, nil) {
		t.Fatalf("ERROR parse classified clean: %s", badTree.RootNode().SExpr(jsonLang))
	}

	// A legal node named ERROR_STATEMENT is clean despite containing ERROR.
	g := NewGrammar("parity_health_error_statement")
	g.Define("source_file", Sym("ERROR_STATEMENT"))
	g.Define("ERROR_STATEMENT", Str("ok"))
	esLang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage(ERROR_STATEMENT): %v", err)
	}
	esTree, err := gotreesitter.NewParser(esLang).Parse([]byte("ok"))
	if err != nil {
		t.Fatalf("ERROR_STATEMENT parse: %v", err)
	}
	defer esTree.Release()
	if esTree.RootNode() != nil {
		if sexp := esTree.RootNode().SExpr(esLang); sexp == "" {
			t.Fatal("ERROR_STATEMENT witness serialized empty")
		}
	}
	if !cleanParityParse(esTree, nil) {
		t.Fatalf("legal ERROR_STATEMENT classified unhealthy: %s", esTree.RootNode().SExpr(esLang))
	}

	// Nil tree, nil error, parse error, and stopped-early error.
	if cleanParityParse(nil, nil) {
		t.Error("nil tree classified clean")
	}
	if cleanParityParse(nil, errors.New("boom")) {
		t.Error("nil tree with error classified clean")
	}
	if cleanParityParse(cleanTree, errors.New("boom")) {
		t.Error("tree with parse error classified clean")
	}
	if cleanParityParse(cleanTree, gotreesitter.ErrParseStoppedEarly) {
		t.Error("stopped-early error classified clean")
	}

	// Stopped-early flag: a 1us timeout may or may not fire depending on
	// scheduling, so only assert when it actually stopped.
	stopParser := gotreesitter.NewParser(jsonLang)
	stopParser.SetTimeoutMicros(1)
	stopTree, stopErr := stopParser.ParseStrict([]byte(`{"a": 1}`))
	if stopTree != nil {
		defer stopTree.Release()
		if stopTree.ParseStoppedEarly() || stopErr != nil {
			if cleanParityParse(stopTree, stopErr) {
				t.Error("stopped parse classified clean")
			}
		} else {
			t.Log("timeout did not stop this parse; stopped-flag subcase not exercised")
		}
	}
}

// TestParityRejectsFailedParsePairs covers A8-14: failed parses (including
// two nil trees whose empty S-expressions would compare equal) earn no credit.
func TestParityRejectsFailedParsePairs(t *testing.T) {
	genLang, err := GenerateLanguage(JSONGrammar())
	if err != nil {
		t.Fatalf("GenerateLanguage(JSON): %v", err)
	}
	src := []byte(`{"a": 1}`)

	// Valid equal control: same language on both sides.
	genTree, genErr := gotreesitter.NewParser(genLang).Parse(src)
	if genErr != nil {
		t.Fatalf("gen control parse: %v", genErr)
	}
	defer genTree.Release()
	refTree, refErr := gotreesitter.NewParser(genLang).Parse(src)
	if refErr != nil {
		t.Fatalf("ref control parse: %v", refErr)
	}
	defer refTree.Release()
	score := scoreParityPair(genTree, genErr, genLang, refTree, refErr, genLang)
	if !score.RefEligible || !score.GenClean || !score.SExprParity || !score.DeepParity {
		t.Fatalf("valid equal pair not credited: %+v divs=%v", score, score.Divs)
	}

	// Incompatible language versions fail before producing a tree. The
	// version is mutated in place (Language must not be copied: it embeds
	// lock values) and restored immediately after each failed parse.
	origVersion := genLang.LanguageVersion
	parseBad := func() (*gotreesitter.Tree, error) {
		genLang.LanguageVersion = 999999
		tree, err := gotreesitter.NewParser(genLang).Parse(src)
		genLang.LanguageVersion = origVersion
		return tree, err
	}
	bgTree, bgErr := parseBad()
	brTree, brErr := parseBad()
	if bgErr == nil || bgTree != nil {
		t.Fatalf("bad gen parse = (%v, %v), want (nil, err)", bgTree, bgErr)
	}
	if brErr == nil || brTree != nil {
		t.Fatalf("bad ref parse = (%v, %v), want (nil, err)", brTree, brErr)
	}
	both := scoreParityPair(bgTree, bgErr, genLang, brTree, brErr, genLang)
	if both.RefEligible || both.GenClean || both.SExprParity || both.DeepParity {
		t.Fatalf("both-failed pair credited: %+v", both)
	}
	if both.FailSide != "both" {
		t.Errorf("both-failed FailSide = %q, want both", both.FailSide)
	}

	// One failed side: reference eligible, generated earns nothing.
	oneGenTree, oneGenErr := parseBad()
	oneRefTree, oneRefErr := gotreesitter.NewParser(genLang).Parse(src)
	if oneRefErr != nil {
		t.Fatalf("one-sided ref parse: %v", oneRefErr)
	}
	defer oneRefTree.Release()
	one := scoreParityPair(oneGenTree, oneGenErr, genLang, oneRefTree, oneRefErr, genLang)
	if !one.RefEligible || one.GenClean || one.SExprParity || one.DeepParity {
		t.Fatalf("gen-failed pair = %+v, want ref eligible only", one)
	}
	if one.FailSide != "generated" {
		t.Errorf("gen-failed FailSide = %q, want generated", one.FailSide)
	}

	// Failed reference cannot establish equality even if generated is clean.
	fRefTree, fRefErr := parseBad()
	fGenTree, fGenErr := gotreesitter.NewParser(genLang).Parse(src)
	if fGenErr != nil {
		t.Fatalf("ref-failed gen parse: %v", fGenErr)
	}
	defer fGenTree.Release()
	failedRef := scoreParityPair(fGenTree, fGenErr, genLang, fRefTree, fRefErr, genLang)
	if failedRef.RefEligible || failedRef.SExprParity || failedRef.DeepParity {
		t.Fatalf("ref-failed pair credited: %+v", failedRef)
	}
	if failedRef.FailSide != "reference" && failedRef.FailSide != "both" {
		t.Errorf("ref-failed FailSide = %q, want reference", failedRef.FailSide)
	}

	// Nil trees / roots.
	nilScore := scoreParityPair(nil, nil, genLang, nil, nil, genLang)
	if nilScore.RefEligible || nilScore.GenClean || nilScore.SExprParity || nilScore.DeepParity {
		t.Fatalf("nil pair credited: %+v", nilScore)
	}

	// Error trees on both sides (ERROR nodes, not nil) earn no clean credit.
	eGenTree, _ := gotreesitter.NewParser(genLang).Parse([]byte(`{1: 2}`))
	eRefTree, _ := gotreesitter.NewParser(genLang).Parse([]byte(`{1: 2}`))
	if eGenTree != nil {
		defer eGenTree.Release()
	}
	if eRefTree != nil {
		defer eRefTree.Release()
	}
	errScore := scoreParityPair(eGenTree, nil, genLang, eRefTree, nil, genLang)
	if errScore.GenClean || errScore.SExprParity || errScore.DeepParity {
		t.Fatalf("error pair credited: %+v", errScore)
	}
}

// cleanParityParse reports whether a parse produced a complete, error-free
// tree. Health is structural (C/node.c:512-526 predicates): a legal node
// whose name contains ERROR or MISSING stays clean, while a missing
// anonymous terminator (absent from named-node serialization) does not.
func cleanParityParse(tree *gotreesitter.Tree, err error) bool {
	if err != nil || tree == nil || tree.ParseStoppedEarly() {
		return false
	}
	root := tree.RootNode()
	return root != nil && !root.IsError() && !root.HasErrorOrMissing()
}

// parityPairScore is the verdict for one (generated, reference) parse pair.
// Clean credit, exact S-expression credit, and strict deep credit are kept
// separate: no failed parse can earn any of them.
type parityPairScore struct {
	RefEligible     bool
	GenClean        bool
	SExprParity     bool
	SExprNormalized bool // diagnostic only: unicode-unescaped equality
	DeepParity      bool
	Incomplete      bool
	Divs            []parityDivergence
	FailSide        string // "", "reference", "generated", or "both"
}

func scoreParityPair(genTree *gotreesitter.Tree, genErr error, genLang *gotreesitter.Language, refTree *gotreesitter.Tree, refErr error, refLang *gotreesitter.Language) parityPairScore {
	return scoreParityPairBudget(genTree, genErr, genLang, refTree, refErr, refLang, 0)
}

func scoreParityPairBudget(genTree *gotreesitter.Tree, genErr error, genLang *gotreesitter.Language, refTree *gotreesitter.Tree, refErr error, refLang *gotreesitter.Language, budget int) parityPairScore {
	refClean := cleanParityParse(refTree, refErr)
	genClean := cleanParityParse(genTree, genErr)
	failSide := ""
	switch {
	case !refClean && !genClean:
		failSide = "both"
	case !refClean:
		failSide = "reference"
	case !genClean:
		failSide = "generated"
	}
	if !refClean {
		return parityPairScore{FailSide: failSide}
	}
	refRoot := refTree.RootNode()
	refSexp := safeSExpr(refRoot, refLang, 2000)
	if refSexp == "" {
		return parityPairScore{Incomplete: true, FailSide: failSide}
	}
	score := parityPairScore{RefEligible: true, FailSide: failSide}
	if !genClean {
		return score
	}
	genRoot := genTree.RootNode()
	genSexp := safeSExpr(genRoot, genLang, 2000)
	if genSexp == "" {
		score.Incomplete = true
		return score
	}
	score.GenClean = true
	score.SExprParity = genSexp == refSexp
	score.SExprNormalized = score.SExprParity || unescapeUnicodeInType(genSexp) == unescapeUnicodeInType(refSexp)
	strict := compareTreesStrict(genRoot, genLang, refRoot, refLang, "root", 10, budget)
	score.Divs = strict.Divergences
	score.Incomplete = strict.Incomplete
	score.DeepParity = !strict.Incomplete && len(strict.Divergences) == 0
	return score
}
