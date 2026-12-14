package luapattern

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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

func TestCompileEscapedNonASCIIClassRange(t *testing.T) {
	// Lua 5.1 matchbracketclass (C/lstrlib.c) escapes exactly one
	// byte after '%'. When that byte starts a multi-byte UTF-8
	// character and the character is followed by '-' and another
	// character before ']', Lua reads a byte range starting at a
	// continuation byte, which a Go character class over whole
	// code points cannot express, so Compile rejects it.
	for _, pattern := range []string{`[%é-z]`, `[%à-%ÿ]`, `^[%é-z]$`, `[^%é-a]`, `[%😀-z]`} {
		rx, err := Compile(pattern)
		if err == nil {
			t.Errorf("Compile(%q) = %s, want error for range after escaped non-ASCII character", pattern, rx)
			continue
		}
		if !strings.Contains(err.Error(), "range after an escaped non-ASCII character is not supported") {
			t.Errorf("Compile(%q) error = %q, want range-after-escaped-non-ASCII error", pattern, err)
		}
		if !strings.Contains(err.Error(), pattern) {
			t.Errorf("Compile(%q) error = %q, want it to name the pattern", pattern, err)
		}
	}

	// Without that shape the class keeps its previous behaviour:
	// the escaped character is a whole Unicode code point here.
	// ascii is the exact set of ASCII bytes (0-127) matched by
	// the anchored class.
	allowed := []struct {
		pattern  string
		ascii    string
		nonASCII string
	}{
		{`[%é]`, "", "é"},
		{`[%é-]`, "-", "é"},
		{`[a%é]`, "a", "é"},
		{`[a-zà-ÿ]`, "abcdefghijklmnopqrstuvwxyz", "é"},
		{`[é-ú]`, "", "é"},
		// 3- and 4-byte characters must compile as whole code
		// points: `[a-€]` and `[a-😀]` match every ASCII byte
		// from 'a' to DEL (C/lstrlib.c matchbracketclass reads
		// a range byte by byte, to the first byte of '€'/'😀',
		// both above DEL), `[%a€]` matches the ASCII letters
		// plus '€', and `[%😀]` matches no ASCII byte (it
		// escapes only the first byte of '😀', and the other
		// bytes are all above DEL).
		{`[日]`, "", "日"},
		{`[a-€]`, "abcdefghijklmnopqrstuvwxyz{|}~\x7f", "€"},
		{`[a-😀]`, "abcdefghijklmnopqrstuvwxyz{|}~\x7f", "😀"},
		{`[%a€]`, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz", "€"},
		{`[%😀]`, "", "😀"},
		{`[😀]`, "", "😀"},
		{`[a😀]`, "a", "😀"},
		{`[日本]`, "", "日"},
	}
	for _, tc := range allowed {
		rx, err := Compile(`^` + tc.pattern + `$`)
		if err != nil {
			t.Errorf("Compile(%q): %v", tc.pattern, err)
			continue
		}
		var got []byte
		for c := 0; c < 128; c++ {
			if rx.MatchString(string([]byte{byte(c)})) {
				got = append(got, byte(c))
			}
		}
		if string(got) != tc.ascii {
			t.Errorf("Compile(%q) matches ASCII %q, want %q (regexp %s)", tc.pattern, got, tc.ascii, rx)
		}
		if !rx.MatchString(tc.nonASCII) {
			t.Errorf("Compile(%q) does not match %q (regexp %s)", tc.pattern, tc.nonASCII, rx)
		}
	}

	// The same byte-by-byte reading without '%': a range whose
	// upper end is a multi-byte character followed by '-' and
	// another character before ']' is rejected, because Lua
	// 5.1 (C/lstrlib.c matchbracketclass) starts a second range
	// at the continuation byte, where Go would join the upper
	// end into that character and read '-' as a literal minus.
	for _, pattern := range []string{`[a-ã-à]`, `[à-é-€]`, `[ã-ÿ-ã]`, `[]-€-ÿ]`, `[a-😀-z]`} {
		rx, err := Compile(pattern)
		if err == nil {
			t.Errorf("Compile(%q) = %s, want error for range ending in a non-ASCII character followed by another range", pattern, rx)
			continue
		}
		if !strings.Contains(err.Error(), "range ending in a non-ASCII character followed by another range is not supported") {
			t.Errorf("Compile(%q) error = %q, want range-ending-in-non-ASCII error", pattern, err)
		}
		if !strings.Contains(err.Error(), pattern) {
			t.Errorf("Compile(%q) error = %q, want it to name the pattern", pattern, err)
		}
	}

	// A range ending in a multi-byte character with nothing
	// after it, or only a trailing '-' after it, is not that
	// shape and must compile as before.
	for _, pattern := range []string{`[a-ã]`, `[a-ã-]`, `[a-zà-ÿ]`, `[é-ú]`} {
		if rx, err := Compile(pattern); err != nil {
			t.Errorf("Compile(%q): %v, want it to compile", pattern, err)
		} else if pattern == `[a-ã-]` && !rx.MatchString("-") {
			t.Errorf("Compile(%q) does not match %q (regexp %s)", pattern, "-", rx)
		}
	}

	// The anchored form of an allowed class must compile and
	// match a string of its characters.
	anchored, err := Compile(`^[a-zà-ÿ]+$`)
	if err != nil {
		t.Fatalf("Compile(%q): %v", `^[a-zà-ÿ]+$`, err)
	}
	if !anchored.MatchString("été") {
		t.Errorf("Compile(%q).MatchString(%q) = false, want true (regexp %s)", `^[a-zà-ÿ]+$`, "été", anchored)
	}

	// A 3-byte character in a quantified class must compile and
	// repeat as a whole character.
	anchoredJP, err := Compile(`^[a-z日]+$`)
	if err != nil {
		t.Fatalf("Compile(%q): %v", `^[a-z日]+$`, err)
	}
	if !anchoredJP.MatchString("ab日") {
		t.Errorf("Compile(%q).MatchString(%q) = false, want true (regexp %s)", `^[a-z日]+$`, "ab日", anchoredJP)
	}

}

func TestCompileBracketClassExactSets(t *testing.T) {
	// Each class must match exactly the stated set over ASCII
	// (bytes 0-127). The sets follow Lua 5.1 lstrlib.c
	// matchbracketclass: a range ends at the raw byte after '-'
	// (which may be '%' itself, leaving the next character as a
	// new item), a '-' at the start or end of the class or right
	// after a finished range or an escape is a literal minus, and
	// a range whose lower end is above its upper end is empty.
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
	isAlpha := func(c byte) bool {
		return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	}
	tests := []struct {
		pattern string
		want    func(byte) bool
	}{
		{`[-%d]`, func(c byte) bool { return c == '-' || isDigit(c) }},
		{`[^-%d]`, func(c byte) bool { return c != '-' && !isDigit(c) }},
		{`[a-z-%d]`, func(c byte) bool {
			return (c >= 'a' && c <= 'z') || c == '-' || isDigit(c)
		}},
		{`[a-zA-Z0-9-%.]`, func(c byte) bool {
			return isAlpha(c) || isDigit(c) || c == '-' || c == '.'
		}},
		// Ranges ending at '%': the range is empty and the
		// character after '%' is a new literal item.
		{`[0-%9]`, func(c byte) bool { return c == '9' }},
		{`[9-%b]`, func(c byte) bool { return c == 'b' }},
		{`[A-%f]`, func(c byte) bool { return c == 'f' }},
		{`[%b%z--%0]`, func(c byte) bool { return c == 'b' || c == 0 || c == '0' }},
		{`[%0-9]`, func(c byte) bool { return c == '0' || c == '-' || c == '9' }},
		{`[%b-d]`, func(c byte) bool { return c == 'b' || c == '-' || c == 'd' }},
		{`[a%-z]`, func(c byte) bool { return c == 'a' || c == '-' || c == 'z' }},
		{`[%a-]`, func(c byte) bool { return isAlpha(c) || c == '-' }},
		{`[%--%-]`, func(c byte) bool { return c == '-' }},
		{`[^%0-9]`, func(c byte) bool { return c != '0' && c != '-' && c != '9' }},
		{`[]]`, func(c byte) bool { return c == ']' }},
		{`[]a]`, func(c byte) bool { return c == ']' || c == 'a' }},
		{`[^]]`, func(c byte) bool { return c != ']' }},
		{`[a-]`, func(c byte) bool { return c == 'a' || c == '-' }},
		{`[-a]`, func(c byte) bool { return c == '-' || c == 'a' }},
		{`[z-a]`, func(byte) bool { return false }},
	}
	for _, tt := range tests {
		rx, err := Compile("^" + tt.pattern + "$")
		if err != nil {
			t.Errorf("Compile(%q): %v", "^"+tt.pattern+"$", err)
			continue
		}
		var diffs []int
		for c := 0; c < 128; c++ {
			if got := rx.MatchString(string([]byte{byte(c)})); got != tt.want(byte(c)) {
				diffs = append(diffs, c)
			}
		}
		if len(diffs) > 0 {
			t.Errorf("Compile(%q) (%s) differs from the wanted set on %d ASCII bytes, first: %v",
				"^"+tt.pattern+"$", rx, len(diffs), diffs[:min(len(diffs), 16)])
		}
	}

	// The pattern from the review: it must compile (so a query
	// using it compiles) and match strings of minus and digits.
	rx, err := Compile(`^[-%d]+$`)
	if err != nil {
		t.Fatalf("Compile(%q): %v", `^[-%d]+$`, err)
	}
	for _, input := range []string{"-12", "3-4", "-", "42"} {
		if !rx.MatchString(input) {
			t.Errorf("Compile(%q).MatchString(%q) = false, want true", `^[-%d]+$`, input)
		}
	}
	for _, input := range []string{"", "a", "1a", "-a"} {
		if rx.MatchString(input) {
			t.Errorf("Compile(%q).MatchString(%q) = true, want false", `^[-%d]+$`, input)
		}
	}
}

// lua51MatchClass ports match_class in C/lstrlib.c (Lua 5.1): it
// reports whether byte c (0-127 here) matches the class selected by
// cl, where cl is the byte after a '%' in a bracket class.
func lua51MatchClass(c, cl int) bool {
	lower := cl
	if cl >= 'A' && cl <= 'Z' {
		lower = cl + 32
	}
	isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	isDigit := c >= '0' && c <= '9'
	var res bool
	switch lower {
	case 'a':
		res = isAlpha
	case 'c':
		res = c < 32 || c == 127
	case 'd':
		res = isDigit
	case 'l':
		res = c >= 'a' && c <= 'z'
	case 'p':
		res = c > 32 && c < 127 && !isAlpha && !isDigit
	case 's':
		res = c == ' ' || (c >= '\t' && c <= '\r')
	case 'u':
		res = c >= 'A' && c <= 'Z'
	case 'w':
		res = isAlpha || isDigit
	case 'x':
		res = isDigit || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
	case 'z':
		res = c == 0
	default:
		return cl == c
	}
	if cl >= 'a' && cl <= 'z' {
		return res
	}
	return !res
}

// lua51ClassEnd ports classEnd in C/lstrlib.c (Lua 5.1) for a class
// starting at s[0] == '[': it returns the index of the closing ']',
// or -1 when the class is unterminated.
func lua51ClassEnd(s string) int {
	p := 1
	if p < len(s) && s[p] == '^' {
		p++
	}
	for {
		if p >= len(s) {
			return -1
		}
		c := s[p]
		p++
		if c == '%' {
			if p >= len(s) {
				return -1
			}
			p++
		}
		if p >= len(s) {
			return -1
		}
		if s[p] == ']' {
			return p
		}
	}
}

// lua51MatchBracketClass ports matchbracketclass in C/lstrlib.c
// (Lua 5.1): it reports whether byte c matches the bracket class in
// s, whose closing ']' is at index ec.
func lua51MatchBracketClass(c int, s string, ec int) bool {
	sig := true
	p := 0
	if s[p+1] == '^' {
		sig = false
		p++
	}
	for p++; p < ec; p++ {
		if s[p] == '%' {
			p++
			if lua51MatchClass(c, int(s[p])) {
				return sig
			}
		} else if s[p+1] == '-' && p+2 < ec {
			p += 2
			if int(s[p-2]) <= c && c <= int(s[p]) {
				return sig
			}
		} else if int(s[p]) == c {
			return sig
		}
	}
	return !sig
}

func TestCompileBracketClassesAgainstLua51Oracle(t *testing.T) {
	// Deadline: the whole generation/comparison must finish well
	// inside it, or the test fails rather than hanging.
	deadline := time.Now().Add(60 * time.Second)

	inputs := make([]string, 128)
	for c := 0; c < 128; c++ {
		inputs[c] = string([]byte{byte(c)})
	}

	// Alphabet of '%', '-', '^', ']', letters, digits, class
	// letters and punctuation. '%' and '-' are repeated so that
	// escapes and ranges are common; ']' and '^' are repeated
	// less often because they usually end or negate the class.
	const alphabet = "%%%%%------]]^^^" +
		"abcdefghijklmnopqrstuvwxyz" +
		"ABCDEFGHIJKLMNOPQRSTUVWXYZ" +
		"0123456789" +
		"._+*?(){}|$/!#@~=:;,<>\\[]\"'"

	rng := rand.New(rand.NewSource(20261213))
	const wantCompared = 20000
	const maxGenerated = 200000
	compared := 0
	generated := 0
	differed := 0
	var examples []string
	for compared < wantCompared && generated < maxGenerated {
		generated++
		var class strings.Builder
		class.WriteByte('[')
		if rng.Intn(4) == 0 {
			class.WriteByte('^')
		}
		for n := 1 + rng.Intn(7); n > 0; n-- {
			class.WriteByte(alphabet[rng.Intn(len(alphabet))])
		}
		class.WriteByte(']')
		s := class.String()

		// Only classes the oracle can read as one whole class
		// (its closing ']' is the last character) are compared.
		ec := lua51ClassEnd(s)
		if ec != len(s)-1 {
			continue
		}
		compared++
		rx, err := Compile("^" + s + "$")
		if err != nil {
			differed++
			if len(examples) < 10 {
				examples = append(examples, fmt.Sprintf("%q: Compile error %v", s, err))
			}
			continue
		}
		classDiffs := 0
		for c := 0; c < 128; c++ {
			want := lua51MatchBracketClass(c, s, ec)
			if got := rx.MatchString(inputs[c]); got != want {
				classDiffs++
				if len(examples) < 10 {
					examples = append(examples,
						fmt.Sprintf("%q (%s): byte %d got %v want %v", s, rx, c, got, want))
				}
			}
		}
		if classDiffs > 0 {
			differed++
		}
		if compared%512 == 0 && time.Now().After(deadline) {
			t.Fatalf("deadline exceeded after %d generated classes (%d compared, %d differed)",
				generated, compared, differed)
		}
	}
	t.Logf("compared %d classes (%d generated), %d differed", compared, generated, differed)
	if compared < wantCompared {
		t.Fatalf("only %d classes compared, want at least %d (generated %d)", compared, wantCompared, generated)
	}
	if differed > 0 {
		for _, ex := range examples {
			t.Error(ex)
		}
		t.Fatalf("%d of %d compared classes differed from the Lua 5.1 oracle", differed, compared)
	}
}

// lua51ClassNonASCIIRangeCause re-derives, from the class bytes
// alone, whether Lua 5.1's byte-by-byte reading of the class in
// s (whose closing ']' is at ec, per C/lstrlib.c
// matchbracketclass) hits either non-ASCII range shape that
// Compile must reject. It mirrors the class walk in compile.go,
// so it is not independent of compile.go: a change made to both
// in step would not be caught here, and the pinned counts in
// TestCompileBracketClassesNonASCIIAgainstLua51Oracle are what
// catch over-rejection. It returns "escaped" for
// a '%' followed by a multi-byte character followed by '-' and at
// least one more class byte before ']', "range-end" for a range
// whose upper end is a multi-byte character followed by '-' and
// at least one more class byte before ']', and "" for neither.
// The scan consumes items the way the byte loop does: an escape
// consumes the whole character after '%', a range consumes its
// lower byte, '-' and its upper byte, and anything else consumes
// one byte. The first shape met in that order is returned, which
// is the one Compile meets first.
func lua51ClassNonASCIIRangeCause(s string, ec int) string {
	p := 1
	if p < len(s) && s[p] == '^' {
		p++
	}
	for p < ec {
		if s[p] == '%' {
			if p+1 >= ec {
				break
			}
			_, size := utf8.DecodeRuneInString(s[p+1 : ec])
			if size > 1 {
				after := p + 1 + size
				if after+1 < ec && s[after] == '-' {
					return "escaped"
				}
			}
			if size < 1 {
				size = 1
			}
			p += 1 + size
			continue
		}
		if p+2 < ec && s[p+1] == '-' {
			if _, size := utf8.DecodeRuneInString(s[p+2 : ec]); size > 1 {
				after := p + 2 + size
				if after+1 < ec && s[after] == '-' {
					return "range-end"
				}
			}
			p += 3
			continue
		}
		p++
	}
	return ""
}

func TestCompileBracketClassesNonASCIIAgainstLua51Oracle(t *testing.T) {
	// Pinned counts for this seed. A change in them means
	// either the generator or Compile's set of accepted
	// classes changed, and both must be explained in the same
	// commit. In particular, over-rejecting valid classes
	// inflates generated and a rejection count, which these
	// pins catch. A range whose low end is a multi-byte
	// character is now read as one code point, so classes
	// that the regexp compiler used to reject as invalid
	// UTF-8 or an invalid range now compile: generated
	// falls because 10000 accepted classes are reached
	// sooner, and those two rejection counts fall to zero.
	// rejectedEscaped falls from 95 to 94 for the same reason:
	// the 95th escaped rejection is generated class 11258, and
	// the run now stops at class 11238, before reaching it.
	pinnedCounts := struct {
		compared             int
		generated            int
		rejected             int
		rejectedEscaped      int
		rejectedRangeEnd     int
		rejectedInvalidUTF8  int
		rejectedInvalidRange int
		rejectedUnclassified int
	}{
		compared:             10000,
		generated:            11238,
		rejected:             96,
		rejectedEscaped:      94,
		rejectedRangeEnd:     2,
		rejectedInvalidUTF8:  0,
		rejectedInvalidRange: 0,
		rejectedUnclassified: 0,
	}

	// Deadline: the whole generation/comparison must finish well
	// inside it, or the test fails rather than hanging.
	deadline := time.Now().Add(60 * time.Second)

	inputs := make([]string, 128)
	for c := 0; c < 128; c++ {
		inputs[c] = string([]byte{byte(c)})
	}

	// Same ASCII alphabet as
	// TestCompileBracketClassesAgainstLua51Oracle, plus the
	// non-ASCII pieces é, à, ÿ and 日 (as UTF-8 bytes) among the
	// class items, plain and after '%' and repeated so that
	// escapes of a multi-byte character followed by '-' are
	// common. The oracle below works on the class bytes, as Lua
	// 5.1 does.
	const alphabet = "%%%%%------]]^^^" +
		"abcdefghijklmnopqrstuvwxyz" +
		"ABCDEFGHIJKLMNOPQRSTUVWXYZ" +
		"0123456789" +
		"._+*?(){}|$/!#@~=:;,<>\\[]\"'"
	pieces := make([]string, 0, len(alphabet)+24)
	for i := 0; i < len(alphabet); i++ {
		pieces = append(pieces, alphabet[i:i+1])
	}
	for _, piece := range []string{"é", "à", "ÿ", "日"} {
		for r := 0; r < 3; r++ {
			pieces = append(pieces, piece, "%"+piece)
		}
	}

	rng := rand.New(rand.NewSource(20261213))
	const wantCompared = 10000
	const maxGenerated = 400000
	compared := 0
	generated := 0
	rejectedEscaped := 0
	rejectedRangeEnd := 0
	rejectedInvalidUTF8 := 0
	rejectedInvalidRange := 0
	rejectedUnclassified := 0
	differed := 0
	nonASCIICompared := 0
	var examples []string
	var unclassifiedExamples []string
	for compared < wantCompared && generated < maxGenerated {
		generated++
		if generated%512 == 0 && time.Now().After(deadline) {
			t.Fatalf("deadline exceeded after %d generated classes (%d compared, %d escaped-range rejected, %d range-end rejected, %d invalid-UTF-8 rejected, %d invalid-range rejected, %d unclassified rejected, %d differed)",
				generated, compared, rejectedEscaped, rejectedRangeEnd, rejectedInvalidUTF8, rejectedInvalidRange, rejectedUnclassified, differed)
		}
		var class strings.Builder
		class.WriteByte('[')
		if rng.Intn(4) == 0 {
			class.WriteByte('^')
		}
		for n := 1 + rng.Intn(7); n > 0; n-- {
			class.WriteString(pieces[rng.Intn(len(pieces))])
		}
		class.WriteByte(']')
		s := class.String()

		// Only classes the oracle can read as one whole class
		// (its closing ']' is the last character) are considered.
		ec := lua51ClassEnd(s)
		if ec != len(s)-1 {
			continue
		}
		rx, err := Compile("^" + s + "$")
		if err != nil {
			// Classify every rejection by its own cause,
			// re-derived here from the class bytes (see
			// lua51ClassNonASCIIRangeCause), not just counted:
			// a change that starts rejecting valid classes
			// must fail this test. The escaped and range-end
			// causes also require Compile's wording for that
			// shape. Cause (c) is the regexp compiler's errors
			// for a class whose byte ranges split a multi-byte
			// character: "invalid UTF-8" when it leaves a lone
			// lead or continuation byte, and "invalid character
			// class range" when the joined bytes form a reversed
			// range in Go. A descending range whose low end is
			// non-ASCII is now read as a code-point range, contributes
			// nothing, and compiles, so it no longer reaches this
			// cause. Deciding (c) from
			// the bytes alone would mean re-deriving which
			// dropped empty ranges leave a lone byte and which
			// joined ranges Go reads backwards, so it is matched
			// by its error text (and requires a non-ASCII byte
			// in the class and neither shape above) and counted
			// separately. Anything else is unclassified.
			hasNonASCII := false
			for i := 0; i < len(s); i++ {
				if s[i] >= 0x80 {
					hasNonASCII = true
					break
				}
			}
			switch cause := lua51ClassNonASCIIRangeCause(s, ec); {
			case cause == "escaped" && strings.Contains(err.Error(), "range after an escaped non-ASCII character is not supported"):
				rejectedEscaped++
			case cause == "range-end" && strings.Contains(err.Error(), "range ending in a non-ASCII character followed by another range is not supported"):
				rejectedRangeEnd++
			case cause == "" && hasNonASCII && strings.Contains(err.Error(), "invalid UTF-8"):
				rejectedInvalidUTF8++
			case cause == "" && hasNonASCII && strings.Contains(err.Error(), "invalid character class range"):
				rejectedInvalidRange++
			default:
				rejectedUnclassified++
				if len(unclassifiedExamples) < 10 {
					unclassifiedExamples = append(unclassifiedExamples, fmt.Sprintf("%q: unclassified Compile rejection %v (byte-derived cause %q)", s, err, cause))
				}
			}
			continue
		}
		compared++
		for i := 0; i < len(s); i++ {
			if s[i] >= 0x80 {
				nonASCIICompared++
				break
			}
		}
		classDiffs := 0
		for c := 0; c < 128; c++ {
			want := lua51MatchBracketClass(c, s, ec)
			if got := rx.MatchString(inputs[c]); got != want {
				classDiffs++
				if len(examples) < 10 {
					examples = append(examples,
						fmt.Sprintf("%q (%s): byte %d got %v want %v", s, rx, c, got, want))
				}
			}
		}
		if classDiffs > 0 {
			differed++
		}
	}
	rejected := rejectedEscaped + rejectedRangeEnd + rejectedInvalidUTF8 + rejectedInvalidRange + rejectedUnclassified
	t.Logf("compared %d classes (%d generated), %d rejected by Compile (escaped non-ASCII range: %d, range ending in a non-ASCII character: %d, invalid UTF-8: %d, invalid character class range: %d, unclassified: %d), %d differed, %d compared classes contain a non-ASCII piece", compared, generated, rejected, rejectedEscaped, rejectedRangeEnd, rejectedInvalidUTF8, rejectedInvalidRange, rejectedUnclassified, differed, nonASCIICompared)
	if compared != pinnedCounts.compared || generated != pinnedCounts.generated ||
		rejected != pinnedCounts.rejected || rejectedEscaped != pinnedCounts.rejectedEscaped ||
		rejectedRangeEnd != pinnedCounts.rejectedRangeEnd || rejectedInvalidUTF8 != pinnedCounts.rejectedInvalidUTF8 ||
		rejectedInvalidRange != pinnedCounts.rejectedInvalidRange || rejectedUnclassified != pinnedCounts.rejectedUnclassified {
		t.Fatalf("pinned counts changed: got compared %d, generated %d, rejected %d (escaped non-ASCII range: %d, range ending in a non-ASCII character: %d, invalid UTF-8: %d, invalid character class range: %d, unclassified: %d), want compared %d, generated %d, rejected %d (escaped non-ASCII range: %d, range ending in a non-ASCII character: %d, invalid UTF-8: %d, invalid character class range: %d, unclassified: %d): a change means either the generator or Compile's set of accepted classes changed, and both must be explained in the same commit",
			compared, generated, rejected, rejectedEscaped, rejectedRangeEnd, rejectedInvalidUTF8, rejectedInvalidRange, rejectedUnclassified,
			pinnedCounts.compared, pinnedCounts.generated, pinnedCounts.rejected, pinnedCounts.rejectedEscaped, pinnedCounts.rejectedRangeEnd, pinnedCounts.rejectedInvalidUTF8, pinnedCounts.rejectedInvalidRange, pinnedCounts.rejectedUnclassified)
	}
	if compared < wantCompared {
		t.Fatalf("only %d classes compared, want at least %d (generated %d, rejected by Compile %d)", compared, wantCompared, generated, rejected)
	}
	if nonASCIICompared < 500 {
		t.Fatalf("only %d compared classes contain a non-ASCII piece, want at least 500 (compared %d, generated %d)", nonASCIICompared, compared, generated)
	}
	if rejectedUnclassified > 0 {
		for _, ex := range unclassifiedExamples {
			t.Error(ex)
		}
		t.Fatalf("%d rejected classes were not an accepted cause (escaped non-ASCII range, range ending in a non-ASCII character, or invalid UTF-8 / invalid character class range from the regexp compiler)", rejectedUnclassified)
	}
	if differed > 0 {
		for _, ex := range examples {
			t.Error(ex)
		}
		t.Fatalf("%d of %d compared classes differed from the Lua 5.1 oracle", differed, compared)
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

func TestCompileLeadingDashNonASCIIRange(t *testing.T) {
	// A multi-byte character at the low end of a range is read
	// as one code point here, and a descending range emits
	// nothing, as for [z-a]. A '-' at the start of a class is
	// a literal before such a range.
	tests := []struct {
		name     string
		pattern  string
		matches  []string
		nonMatch []string
	}{
		{"leading dash then descending non-ASCII range", `^[-é-z]$`, []string{"-"}, []string{"é", "z", "y", "a"}},
		{"negated leading dash then descending non-ASCII range", `^[^-é-z]$`, []string{"é", "z", "a"}, []string{"-"}},
		{"leading dash then ascending non-ASCII range", `^[-à-ÿ]$`, []string{"-", "à", "é", "ÿ"}, []string{"a", "z"}},
		{"leading dash then ascending non-ASCII range two", `^[-é-ú]$`, []string{"-", "é", "ê", "ú"}, []string{"z", "a"}},
		{"descending non-ASCII range", `^[é-z]$`, nil, []string{"é", "z", "-", "a"}},
		{"descending non-ASCII range two", `^[ú-é]$`, nil, []string{"ú", "é", "ê"}},
		{"escaped class then trailing dash", `^[%a-]$`, []string{"a", "Z", "-"}, []string{"5", "_"}},
		{"trailing dash", `^[a-]$`, []string{"a", "-"}, []string{"b"}},
		{"leading close bracket range", `^[]-a]$`, []string{"]", "^", "_", "`", "a"}, []string{"-", "b"}},
		{"negated leading dash", `^[^-a]$`, []string{"b", "é"}, []string{"-", "a"}},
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
