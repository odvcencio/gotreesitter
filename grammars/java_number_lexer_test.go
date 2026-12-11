//go:build !grammar_subset || grammar_subset_java

package grammars

import (
	"strings"
	"testing"
	"time"
)

func javaTokenKinds(t *testing.T, src string) []string {
	t.Helper()
	lang := JavaLanguage()
	ts, err := NewJavaTokenSource([]byte(src), lang)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for i := 0; i < 64; i++ {
		tok := ts.Next()
		if tok.Symbol == 0 || tok.EndByte >= uint32(len(src)) && tok.Text == "" {
			break
		}
		name := lang.SymbolNames[tok.Symbol]
		out = append(out, name+":"+tok.Text)
		if int(tok.EndByte) >= len(src) {
			break
		}
	}
	return out
}

func TestJavaNumberLiteralTokens(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		cases := []struct {
			src  string
			want string
		}{
			{"1f", "decimal_floating_point_literal:1f"},
			{"1e5", "decimal_floating_point_literal:1e5"},
			{"1.5d", "decimal_floating_point_literal:1.5d"},
			{"0x1F", "hex_integer_literal:0x1F"},
			{"0x1.8p1f", "hex_floating_point_literal:0x1.8p1f"},
			{"0b101L", "binary_integer_literal:0b101L"},
			{"0b1f", "binary_integer_literal:0b1 identifier:f"},
			{"0b1d", "binary_integer_literal:0b1 identifier:d"},
			{"0x", "decimal_integer_literal:0 identifier:x"},
			{"0b", "decimal_integer_literal:0 identifier:b"},
			{"1e", "decimal_integer_literal:1 identifier:e"},
			{"1e+", "decimal_integer_literal:1 identifier:e +:+"},
			{"0x1p", "hex_integer_literal:0x1 identifier:p"},
			{"0x.8", "decimal_integer_literal:0 identifier:x .:. decimal_integer_literal:8"},
			{"0x.8p", "decimal_integer_literal:0 identifier:x .:. decimal_integer_literal:8 identifier:p"},
			{"0x1_", "hex_integer_literal:0x1 underscore_pattern:_"},
			{"0x_1", "decimal_integer_literal:0 identifier:x_1"},
			{"0x1_2", "hex_integer_literal:0x1_2"},
			{"0b_1", "decimal_integer_literal:0 identifier:b_1"},
			{"0b1_", "binary_integer_literal:0b1 underscore_pattern:_"},
			{"0b1_0", "binary_integer_literal:0b1_0"},
			{"0x_.8", "decimal_integer_literal:0 identifier:x_ .:. decimal_integer_literal:8"},
			{"0x.8p1", "hex_floating_point_literal:0x.8p1"},
			{"0x1.8", "hex_integer_literal:0x1 .:. decimal_integer_literal:8"},
			{"0x1__2", "hex_integer_literal:0x1 identifier:__2"},
			{"0b1__0", "binary_integer_literal:0b1 identifier:__0"},
			{"0x1___2", "hex_integer_literal:0x1 identifier:___2"},
			{"1__2", "decimal_integer_literal:1 identifier:__2"},
			{"0_1__2", "decimal_integer_literal:0 identifier:_1__2"},
		}
		for _, c := range cases {
			got := strings.Join(javaTokenKinds(t, c.src), " ")
			if got != c.want {
				t.Errorf("%q: tokens = %q, want %q", c.src, got, c.want)
			}
		}
		if got := javaTokenKinds(t, ""); len(got) != 0 {
			t.Errorf("empty input: tokens = %q, want none", got)
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("Java number lexing did not finish within 20s")
	}
}
