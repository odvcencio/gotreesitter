package grammargen

import (
	"strings"
	"testing"
)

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
