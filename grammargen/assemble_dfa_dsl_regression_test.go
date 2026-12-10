package grammargen

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func TestBuildFieldMapsRejectsChildIndexAboveUint8(t *testing.T) {
	build := func(idx int) error {
		ng := &NormalizedGrammar{
			GrammarName: "wide",
			FieldNames:  []string{"", "name"},
			Productions: []Production{
				{LHS: 10, RHS: make([]int, idx+1), ProductionID: 1, Fields: []FieldAssign{{ChildIndex: idx, FieldName: "name"}}},
			},
		}
		return buildFieldMaps(&gotreesitter.Language{}, ng)
	}
	if err := build(255); err != nil {
		t.Fatalf("child index 255 must be accepted: %v", err)
	}
	err := build(256)
	if err == nil || !strings.Contains(err.Error(), "child index 256") {
		t.Fatalf("child index 256: err = %v, want a child index error", err)
	}
}

func TestLineCommentPrefixIgnoresWideRunes(t *testing.T) {
	// U+012F has the low byte 0x2f, the byte for '/'.
	wide := Seq(Str("į"), Str("į"), Pat("[^\\n]*"))
	if expandedRuleStartsWithPrefixAndCanContinue(wide, "//") {
		t.Fatal("U+012F matched '/' through a truncated low byte")
	}
	ascii := Seq(Str("//"), Pat("[^\\n]*"))
	if !expandedRuleStartsWithPrefixAndCanContinue(ascii, "//") {
		t.Fatal("ASCII // prefix no longer matches")
	}
}

func TestParseGrammarFileDSLArity(t *testing.T) {
	cases := []struct {
		name, expr, want string
	}{
		{"alias extra arg", `alias(a, "b", c)`, "alias expects 2 args"},
		{"field unquoted", `field(name, a)`, "field name must be a quoted string"},
		{"field single quoted", `field('name', a)`, "field name must be a quoted string"},
		{"field two strings", `field("a" "b", x)`, "field name must be a quoted string"},
		{"field empty", `field("", a)`, "must not be empty"},
		{"prec not integer", `prec(abc, a)`, "integer precedence"},
	}
	for _, c := range cases {
		if _, err := parseRuleExpr(c.expr); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
	for _, ok := range []string{`alias(a, "b")`, `field("name", a)`, `prec(-1, a)`} {
		if _, err := parseRuleExpr(ok); err != nil {
			t.Errorf("%s: unexpected error %v", ok, err)
		}
	}
}

func TestConflictResolutionMessagesNameTheDecidingRule(t *testing.T) {
	neg := &Production{Prec: -1}
	if got := shiftWinsResolution(0, neg); got != "shift wins (prec 0 > -1)" {
		t.Errorf("negative-precedence reduce: %q", got)
	}
	if got := shiftWinsResolution(0, &Production{}); got != "shift wins (default yacc behavior)" {
		t.Errorf("plain shift: %q", got)
	}
	if got := shiftWinsResolution(0, &Production{Assoc: AssocRight}); got != "shift wins (right-associative)" {
		t.Errorf("right assoc: %q", got)
	}
	shift := []lrAction{{kind: lrShift, prec: 1}}
	left := &Production{Prec: 3, Assoc: AssocLeft}
	if got := reduceWinsResolution(left, shift, true); got != "reduce wins (prec 3 > 1)" {
		t.Errorf("reduce wins on precedence: %q", got)
	}
	tie := &Production{Prec: 1, Assoc: AssocLeft}
	if got := reduceWinsResolution(tie, shift, true); got != "reduce wins (left-associative)" {
		t.Errorf("equal precedence, left assoc: %q", got)
	}
	if got := reduceWinsResolution(left, nil, false); got != "reduce wins (prec 3)" {
		t.Errorf("reduce/reduce: %q", got)
	}
}
