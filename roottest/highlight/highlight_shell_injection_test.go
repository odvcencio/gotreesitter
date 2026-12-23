package highlight_test

import (
	"strings"
	"testing"
)

// TestHighlightShellInBuildFiles covers the shell code in the files that run it.
func TestHighlightShellInBuildFiles(t *testing.T) {
	for _, tc := range []struct {
		language, source string
		want             map[string]string
	}{
		{"dockerfile", "FROM scratch\n" +
			"RUN --mount=type=cache,target=/x set1 -e; \\\n    # note\n    if [ -f x ]; then get2 \"$PKG\"; fi\n" +
			"RUN [\"go3\"]\n" +
			"CMD serve4 | tee log\n" +
			"RUN <<EOF\ncd5 /x\nmake6 all\nEOF\n" +
			"RUN <<END\nlone7\nEND\n" +
			"COPY <<TXT /etc/x\nplain8\nTXT\n", map[string]string{
			"--mount": "", "set1": "function", "# note": "comment", "if [": "keyword", "get2": "function", "PKG": "property",
			"go3": "string", "serve4": "function", "tee": "function",
			"cd5": "function", "make6": "function", "EOF\nRUN": "keyword", "lone7": "function", "plain8": "string",
		}},
		{"earthfile", "VERSION 0.8\nbuild:\n  FROM alpine\n  RUN get1 -o x && put2 \"$A\"\n", map[string]string{
			"get1": "function", "put2": "function", "A\"": "property",
		}},
		{"just", "x := `date1`\n" +
			"build target:\n  #!/usr/bin/env python3\n  print(\"hi {{target}}\")\n\n" +
			"test:\n  @get2 {{x}} \"a\"\n  -put3 x\n  if [ -f x ]; then \\\n    end4 x; \\\n  fi\n", map[string]string{
			"date1": "function", "print": "function.builtin", "\"hi": "string", "@": "operator", "get2": "function", "{{x": "punctuation.bracket",
			"put3": "function", "if [": "keyword", "end4": "function",
		}},
		{"yaml", "on: push\n" +
			"steps:\n  - run: get1 ./... | tee \"$OUT\"\n  - name: other2\n    run: |\n      cd3 x\n      if true; then put4; fi\n" +
			"script:\n  - make5 x\n  - end6\n" +
			"names:\n  - plain7\n", map[string]string{
			"push": "string", "get1": "function", "tee": "function", "OUT": "property", "other2": "string",
			"cd3": "function", "if true": "keyword", "put4": "function", "make5": "function", "end6": "function", "plain7": "string",
		}},
	} {
		h, _ := highlighterForEntry(t, tc.language)
		ranges := h.Highlight([]byte(tc.source))
		for text, want := range tc.want {
			if got := captureAt(ranges, uint32(strings.Index(tc.source, text))); got != want {
				t.Errorf("%s: %q has capture %q, want %q", tc.language, text, got, want)
			}
		}
	}
}
