package highlightquery

import (
	"strings"
	"testing"
	"time"
)

func TestDropQueryPatternsUnterminatedElement(t *testing.T) {
	for _, q := range []string{
		``,
		`"abc`,
		`(a) "abc`,
		`"abc\`,
		`(foo "unterminated`,
		`(a (b) @x`,
		`((((`,
		`) ] "`,
		"(keep) @k\n\"open",
	} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("DropQueryPatterns(%q) panicked: %v", q, r)
				}
			}()
			_ = DropQueryPatterns(q, []string{"module_name"})
			_ = EndOfQueryPattern(q, 0)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("DropQueryPatterns(%q) did not finish", q)
		}
	}
	if got := DropQueryPatterns(`(a module_name) (b "x`, []string{"module_name"}); !strings.Contains(got, `(b "x`) {
		t.Errorf("kept pattern lost: %q", got)
	}
}
