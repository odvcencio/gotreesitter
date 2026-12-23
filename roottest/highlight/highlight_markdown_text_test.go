package highlight_test

import (
	"strings"
	"testing"
)

// TestHighlightMarkdownText covers what is inside the blocks of a Markdown file: the
// marks in its text, tables, HTML, and the metadata at the top.
func TestHighlightMarkdownText(t *testing.T) {
	const source = "---\nmeta: 1\n---\n" +
		"# Head with `raw0`\n\n" +
		"Plain **strong1** and *italic1*, `raw1`, ~~gone1~~, [label1](http://url1), ![alt1](img1.png),\n" +
		"<http://auto1>, \\* and <kbd>key1</kbd> &amp; done.\n\n" +
		"> Quote *italic2*\n> next `raw2`\n\n" +
		"- item `raw3`\n\n" +
		"| `raw4` | cell |\n|---|---|\n| **strong4** | cell |\n\n" +
		"<p class=\"class5\">text</p>\n"
	h, _ := highlighterForEntry(t, "markdown")
	ranges := h.Highlight([]byte(source))
	for text, want := range map[string]string{
		"meta": "property", "Head": "text.title", "raw0": "markup.raw",
		"Plain": "", "strong1": "markup.strong", "italic1": "markup.italic", "raw1": "markup.raw", "gone1": "markup.strikethrough",
		"label1": "markup.link.label", "http://url1": "markup.link.url", "alt1": "markup.link.label", "img1": "markup.link.url",
		"<http://auto1": "markup.link.url", "\\*": "string.escape", "<kbd>": "tag", "key1": "", "&amp;": "character.special",
		"> next": "punctuation.special", "italic2": "markup.italic", "raw2": "markup.raw", "raw3": "markup.raw",
		"raw4": "markup.raw", "cell": "", "strong4": "markup.strong",
		"p class": "tag", "class5": "string",
	} {
		if got := captureAt(ranges, uint32(strings.Index(source, text))); got != want {
			t.Errorf("%q has capture %q, want %q", text, got, want)
		}
	}
}
