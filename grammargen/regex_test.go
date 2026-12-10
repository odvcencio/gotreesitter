package grammargen

import (
	"strings"
	"testing"
)

func TestParseRegexRejectsReversedCharClassRange(t *testing.T) {
	for _, pattern := range []string{`[z-a]`, `[a-zz-a]`, `[^9-0]`, `[\x7a-\x61]`} {
		if _, err := parseRegex(pattern); err == nil || !strings.Contains(err.Error(), "invalid character class range") {
			t.Errorf("parseRegex(%q) error = %v, want invalid character class range", pattern, err)
		}
	}
	// Valid ranges, including single-character ranges, still parse.
	for _, pattern := range []string{`[a-z]`, `[a-a]`, `[a-]`, `[-a]`, `[a-zA-Z0-9_]`} {
		if _, err := parseRegex(pattern); err != nil {
			t.Errorf("parseRegex(%q) unexpected error: %v", pattern, err)
		}
	}
}
