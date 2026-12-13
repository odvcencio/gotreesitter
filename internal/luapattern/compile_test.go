package luapattern

import (
	"strings"
	"testing"
)

func TestCompileUppercaseClassesAndNonGreedy(t *testing.T) {
	tests := []struct {
		name      string
		pattern   string
		matches   []string
		nonMatch  []string
		findInput string
		findWant  string
	}{
		{
			name:     "non-digit",
			pattern:  `^%D+$`,
			matches:  []string{"abc", "_-"},
			nonMatch: []string{"123", "abc1"},
		},
		{
			name:     "non-space",
			pattern:  `^%S+$`,
			matches:  []string{"abc"},
			nonMatch: []string{"a b", "\t"},
		},
		{
			name:     "non-word",
			pattern:  `^%W+$`,
			matches:  []string{"-!", "_"},
			nonMatch: []string{"abc", "A1"},
		},
		{
			name:      "non-greedy",
			pattern:   `a.-b`,
			findInput: "a123b456b",
			findWant:  "a123b",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rx, err := Compile(tt.pattern)
			if err != nil {
				t.Fatalf("Compile(%q): %v", tt.pattern, err)
			}
			for _, input := range tt.matches {
				if !rx.MatchString(input) {
					t.Fatalf("Compile(%q).MatchString(%q) = false, want true", tt.pattern, input)
				}
			}
			for _, input := range tt.nonMatch {
				if rx.MatchString(input) {
					t.Fatalf("Compile(%q).MatchString(%q) = true, want false", tt.pattern, input)
				}
			}
			if tt.findInput != "" {
				if got := rx.FindString(tt.findInput); got != tt.findWant {
					t.Fatalf("Compile(%q).FindString(%q) = %q, want %q", tt.pattern, tt.findInput, got, tt.findWant)
				}
			}
		})
	}
}

func TestCompileLuaSemantics(t *testing.T) {
	tests := []struct {
		name     string
		pattern  string
		matches  []string
		nonMatch []string
	}{
		// Bug (a): complement classes inside a bracket class.
		{"class complement not first", `^[a%D]$`, []string{"a", "x", "-"}, []string{"1", "5"}},
		{"class complement first", `^[%Ax]$`, []string{"1", "x", "-"}, []string{"a", "Z"}},
		{"class complement S", `^[%S]+$`, []string{"ab"}, []string{"a b"}},
		{"class complement negated", `^[^%A]$`, []string{"a", "Q"}, []string{"1", "-"}},
		{"class z", `^[%z]$`, []string{"\x00"}, []string{"a"}},
		{"class Z", `^[%Z]$`, []string{"a", "é"}, []string{"\x00"}},
		{"class lower and digit", `^[%l%d_]+$`, []string{"ab_1"}, []string{"aB"}},
		{"class escaped dash", `^[a%-]+$`, []string{"a-a"}, []string{"b"}},
		{"class escaped dash between characters", `^[a%-z]$`, []string{"a", "-", "z"}, []string{"b", "y"}},
		{"class escaped dash before a lower character", `^[z%-a]$`, []string{"z", "-", "a"}, []string{"b"}},
		// Bug (b): regex operators that are literals in Lua.
		{"literal pipe", `^a|b$`, []string{"a|b"}, []string{"a", "b"}},
		{"literal braces", `^a{2}$`, []string{"a{2}"}, []string{"aa"}},
		{"literal backslash", `^a\d$`, []string{`a\d`}, []string{"a1"}},
		{"caret mid pattern", `a^b`, []string{"a^b"}, []string{"ab"}},
		{"dollar mid pattern", `a$b`, []string{"a$b"}, []string{"ab"}},
		{"anchors still work", `^ab$`, []string{"ab"}, []string{"xab", "abx"}},
		{"class backslash", `^[\]+$`, []string{`\\`}, []string{"n"}},
		{"class open bracket", `^[[]+$`, []string{"[["}, []string{"]"}},
		{"class leading close bracket", `^[]a]+$`, []string{"]a]"}, []string{"b"}},
		{"negated class leading close bracket", `^[^]]+$`, []string{"abc"}, []string{"a]"}},
		// Bug (c): '.' matches newline.
		{"dot matches newline", `^a.b$`, []string{"a\nb", "axb"}, []string{"ab"}},
		// Bug (d): %s includes \v.
		{"space includes vertical tab", `^%s$`, []string{"\v", " ", "\t", "\n", "\f", "\r"}, []string{"a"}},
		{"class space includes vertical tab", `^[%s]$`, []string{"\v"}, []string{"a"}},
		{"non-space excludes vertical tab", `^%S$`, []string{"a"}, []string{"\v"}},
		// Outside-class classes.
		{"alpha", `^%a+$`, []string{"abC"}, []string{"a1"}},
		{"cntrl", `^%c$`, []string{"\x01"}, []string{"a"}},
		{"punct", `^%p$`, []string{"!"}, []string{"a"}},
		{"upper lower", `^%u%l$`, []string{"Ab"}, []string{"ab", "AB"}},
		{"xdigit", `^%x+$`, []string{"fF09"}, []string{"g"}},
		{"alnum complement", `^%W$`, []string{"-"}, []string{"a"}},
		{"z outside", `^%z$`, []string{"\x00"}, []string{"a"}},
		{"Z outside", `^%Z$`, []string{"a"}, []string{"\x00"}},
		{"escaped dot", `^%.$`, []string{"."}, []string{"a"}},
		{"escaped percent", `^%%$`, []string{"%"}, []string{"a"}},
		{"escaped multibyte", `^%é$`, []string{"é"}, []string{"e"}},
		// Shipped patterns.
		{"shipped constant", `^[%u_][%u%d_]+$`, []string{"FOO_1", "_A1"}, []string{"foo", "Foo"}},
		{"shipped constant at", `^[%u@][%u%d_]+$`, []string{"@AB"}, []string{"ab"}},
		{"shipped parameter", `^%$[1-9]?$`, []string{"$", "$3"}, []string{"$0", "3"}},
		{"shipped macro", `^[a-z]?[0-9]*[A-Z-_]+$`, []string{"A_B", "x1A"}, []string{"abc"}},
		{"shipped doc comment", `^/[*][*][^*].*[*]/$`, []string{"/** hi */", "/** a\nb */"}, []string{"/* hi */"}},
		{"shipped comment dashes", `^[-][-](%s?)`, []string{"-- x", "--x"}, []string{"-x"}},
		{"shipped field", `^[%l_].*$`, []string{"foo", "_x\ny"}, []string{"Foo"}},
		{"shipped label", `^%.`, []string{".x"}, []string{"x."}},
		{"shipped hash bang", `^#!/`, []string{"#!/bin/sh"}, []string{" #!/"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rx, err := Compile(tt.pattern)
			if err != nil {
				t.Fatalf("Compile(%q): %v", tt.pattern, err)
			}
			for _, input := range tt.matches {
				if !rx.MatchString(input) {
					t.Errorf("Compile(%q).MatchString(%q) = false, want true (regexp %s)", tt.pattern, input, rx)
				}
			}
			for _, input := range tt.nonMatch {
				if rx.MatchString(input) {
					t.Errorf("Compile(%q).MatchString(%q) = true, want false (regexp %s)", tt.pattern, input, rx)
				}
			}
		})
	}
}

func TestCompileUnsupportedPatterns(t *testing.T) {
	for _, pattern := range []string{`%bxy`, `%f[%w]`, `(a)%1`, `a%9`, `abc%`, `%bxy*`, `%f[%w]*`, `(a)%1*`, `%0`, `a%0`} {
		if rx, err := Compile(pattern); err == nil {
			t.Errorf("Compile(%q) = %s, want error", pattern, rx)
		}
	}
}

func TestCompilePercentLiteralInClass(t *testing.T) {
	// Inside a character class, %0-%9, %b and %f are the literal
	// characters in Lua, not errors or constructs.
	matches := []struct {
		pattern string
		input   string
	}{
		{`[%0]`, "0"},
		{`^[%0]$`, "0"},
		{`^[%1]$`, "1"},
		{`^[%9]$`, "9"},
		{`^[%b]$`, "b"},
		{`^[%f]$`, "f"},
		{`^[a%0z]$`, "0"},
	}
	for _, tc := range matches {
		rx, err := Compile(tc.pattern)
		if err != nil {
			t.Errorf("Compile(%q): %v", tc.pattern, err)
			continue
		}
		if !rx.MatchString(tc.input) {
			t.Errorf("Compile(%q).MatchString(%q) = false, want true", tc.pattern, tc.input)
		}
	}
	// Outside a character class they remain errors.
	for _, pattern := range []string{`%0`, `%1`, `%9`, `%b`, `%f`, `a%0`} {
		if rx, err := Compile(pattern); err == nil {
			t.Errorf("Compile(%q) = %s, want error outside a character class", pattern, rx)
		}
	}
}

func TestCompileDashAfterEscapeInClassIsLiteral(t *testing.T) {
	// In Lua a '-' that directly follows a '%' escape inside a
	// character class is a literal, not a range operator.
	tests := []struct {
		name     string
		pattern  string
		matches  []string
		nonMatch []string
	}{
		{"escaped digit then dash", `^[%0-9]$`, []string{"0", "-", "9"}, []string{"5", "1", "a"}},
		{"escaped b then dash", `^[%b-d]$`, []string{"b", "-", "d"}, []string{"c", "a"}},
		{"escaped dot then dash", `^[%.-z]$`, []string{".", "-", "z"}, []string{"a", "y"}},
		{"escaped percent dash", `^[a%-z]$`, []string{"a", "-", "z"}, []string{"b", "y", "m"}},
		{"escaped class then trailing dash", `^[%a-]$`, []string{"a", "Z", "-"}, []string{"5", "_", "0"}},
		{"escaped dashes only", `^[%--%-]$`, []string{"-"}, []string{"a", "0", "%", ".", "/"}},
		{"negated escaped digit then dash", `^[^%0-9]$`, []string{"a", "5", "1"}, []string{"0", "-", "9"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rx, err := Compile(tt.pattern)
			if err != nil {
				t.Fatalf("Compile(%q): %v", tt.pattern, err)
			}
			for _, input := range tt.matches {
				if !rx.MatchString(input) {
					t.Errorf("Compile(%q).MatchString(%q) = false, want true (regexp %s)", tt.pattern, input, rx)
				}
			}
			for _, input := range tt.nonMatch {
				if rx.MatchString(input) {
					t.Errorf("Compile(%q).MatchString(%q) = true, want false (regexp %s)", tt.pattern, input, rx)
				}
			}
		})
	}
}

func TestCompileRangeEndingInEscapeInClassIsError(t *testing.T) {
	// A '-' inside a character class that is followed by '%' would
	// end a range in an escape. Compiling it silently would change
	// the set (for example [0-%9] would become the range 0-9), so
	// it is rejected instead. A '-' that directly follows an escape
	// is still a literal; see TestCompileDashAfterEscapeInClassIsLiteral.
	for _, pattern := range []string{`[0-%9]`, `[9-%b]`, `[A-%f]`, `[%b%z--%0]`} {
		rx, err := Compile(pattern)
		if err == nil {
			t.Errorf("Compile(%q) = %s, want error", pattern, rx)
			continue
		}
		if !strings.Contains(err.Error(), "range cannot end in an escape") {
			t.Errorf("Compile(%q) error = %q, want it to say a range cannot end in an escape", pattern, err)
		}
	}
}

func TestCompileQuantifierAfterSingleCharClassOnly(t *testing.T) {
	tests := []struct {
		name     string
		pattern  string
		matches  []string
		nonMatch []string
	}{
		{"leading dash literal", `^-foo`, []string{"-foo"}, []string{"foo"}},
		{"dash after capture literal", `^(ab)-$`, []string{"ab-"}, []string{"abab", "ab"}},
		{"dash after plus quantifier literal", `^a+-$`, []string{"a-", "aa-"}, []string{"aa", "b"}},
		{"leading star literal", `^*foo`, []string{"*foo"}, []string{"foo"}},
		{"leading plus literal", `^+foo`, []string{"+foo"}, []string{"foo"}},
		{"leading question literal", `^?foo`, []string{"?foo"}, []string{"foo"}},
		{"star after capture start literal", `^(*a)$`, []string{"*a"}, []string{"a", "aa"}},
		{"lazy dash after letter", `^a-b$`, []string{"b", "ab", "aab", "aaab"}, []string{"a", "ba"}},
		{"lazy dash after class", `^%d-$`, []string{"", "1", "123"}, []string{"a", "12a"}},
		{"dash after capture close exact", `(ab)-`, []string{"ab-", "xab-y"}, []string{"abab", "ab"}},
		{"dash after plus exact", `a+-`, []string{"aa-", "a-"}, []string{"aa", "b"}},
		{"lazy dash after letter exact", `a-b`, []string{"ab", "aab"}, []string{"a", "aa", "ax"}},
		{"lazy dash after percent class exact", `%d-x`, []string{"x", "12x"}, []string{"a", "12"}},
		{"lazy dash after percent class anchored", `^%d-x$`, []string{"x", "1x", "123x"}, []string{"a", "12", "123a"}},
		{"lazy dash after bracket set", `^[0-9]-x$`, []string{"x", "12x"}, []string{"a-x", "12", "-x"}},
		{"lazy dash after dot anchored", `^.-$`, []string{"", "a", "abc"}, nil},
		{"dash after capture open exact", `(-x)`, []string{"-x"}, []string{"x", "-y"}},
		{"star after anchor exact", `^*a`, []string{"*a"}, []string{"a", "aa"}},
		{"literal quantifier dash quantified", `^-*$`, []string{"", "-", "--"}, []string{"a"}},
		{"literal quantifier star quantified", `^**$`, []string{"", "*", "**"}, []string{"a"}},
		{"literal quantifier plus quantified", `^++$`, []string{"+", "++"}, []string{"", "a"}},
		{"literal quantifier question quantified", `^??$`, []string{"", "?"}, []string{"a", "??"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rx, err := Compile(tt.pattern)
			if err != nil {
				t.Fatalf("Compile(%q): %v", tt.pattern, err)
			}
			for _, input := range tt.matches {
				if !rx.MatchString(input) {
					t.Errorf("Compile(%q).MatchString(%q) = false, want true (regexp %s)", tt.pattern, input, rx)
				}
			}
			for _, input := range tt.nonMatch {
				if rx.MatchString(input) {
					t.Errorf("Compile(%q).MatchString(%q) = true, want false (regexp %s)", tt.pattern, input, rx)
				}
			}
		})
	}
}

// TestCompileLazyDashExtent pins '-' as the lazy form of '*' after a
// single-character class: a greedy translation would give longer matches.
func TestCompileLazyDashExtent(t *testing.T) {
	rx, err := Compile(`a-a`)
	if err != nil {
		t.Fatalf("Compile(%q): %v", `a-a`, err)
	}
	if got := rx.FindString("aaa"); got != "a" {
		t.Errorf("Compile(%q).FindString(%q) = %q, want %q (regexp %s)", `a-a`, "aaa", got, "a", rx)
	}

	rx, err = Compile(`.-b`)
	if err != nil {
		t.Fatalf("Compile(%q): %v", `.-b`, err)
	}
	if got := rx.FindString("aaabaaab"); got != "aaab" {
		t.Errorf("Compile(%q).FindString(%q) = %q, want %q (regexp %s)", `.-b`, "aaabaaab", got, "aaab", rx)
	}

	rx, err = Compile(`a-b`)
	if err != nil {
		t.Fatalf("Compile(%q): %v", `a-b`, err)
	}
	if got := rx.FindString("aabaaab"); got != "aab" {
		t.Errorf("Compile(%q).FindString(%q) = %q, want %q (regexp %s)", `a-b`, "aabaaab", got, "aab", rx)
	}
}
