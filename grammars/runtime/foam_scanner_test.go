//go:build !grammar_subset || grammar_subset_foam

package grammarruntime

import "testing"

// TestFoamMatchesCStringBoolean checks C strcmp boolean prefix detection
// (C/src/scanner.c:107-116), including stopping at an embedded NUL byte.
func TestFoamMatchesCStringBoolean(t *testing.T) {
	for _, tc := range []struct {
		buf  []byte
		want bool
	}{
		{[]byte{'o', 'n', 0, 0, 0, 0}, true},
		{[]byte{'o', 'f', 'f', 0, 0, 0}, true},
		{[]byte{'t', 'r', 'u', 'e', 0, 0}, true},
		{[]byte{'f', 'a', 'l', 's', 'e', 0}, true},
		{[]byte{'o', 'n', 0, 'x', 0, 0}, true},
		{[]byte{'o', 'n', 'l', 'y', 0, 0}, false},
		{[]byte{'t', 'r', 'u', 't', 'h', 0}, false},
	} {
		if got := foamMatchesCStringBoolean(tc.buf); got != tc.want {
			t.Errorf("foamMatchesCStringBoolean(%q) = %v, want %v", tc.buf, got, tc.want)
		}
	}
}
