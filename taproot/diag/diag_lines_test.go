package diag

import (
	"strings"
	"testing"
)

func TestRenderCaretAlignsAfterTabs_Scenario(t *testing.T) {
	src := []byte("\t\tx := ;\n")
	out := Render(src, Diagnostic{Code: "X1", Line: 1, Col: 3, Message: "bad"})
	if !strings.Contains(out, "  \t\tx := ;\n  \t\t^\n") {
		t.Fatalf("Render = %q, want caret padded with the line's two tabs", out)
	}
}

func TestExtractLine_Scenario(t *testing.T) {
	src := []byte("one\ntwo\r\nthree")
	cases := []struct {
		n    int
		want string
	}{
		{1, "one"},
		{2, "two"},
		{3, "three"},
		{4, ""},
		{0, ""},
	}
	for _, c := range cases {
		if got := extractLine(src, c.n); got != c.want {
			t.Errorf("extractLine(src, %d) = %q, want %q", c.n, got, c.want)
		}
	}
	if got := extractLine([]byte("one\n"), 2); got != "" {
		t.Errorf("extractLine(trailing newline, 2) = %q, want empty", got)
	}
	if got := extractLine(nil, 1); got != "" {
		t.Errorf("extractLine(nil, 1) = %q, want empty", got)
	}
}
