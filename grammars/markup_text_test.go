//go:build !grammar_subset

package grammars

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// TestMarkupTextInIncludedRanges parses texts as a whole and split into two included ranges without a
// gap. In ranges, a scanner reads one character after the other; otherwise it reads runs of text at
// once. The trees must be equal.
func TestMarkupTextInIncludedRanges(t *testing.T) {
	const html = "<!-- a - b -- c\n--->\n<div><script>\nlet é = 1 < 2, b = '<b></b></scrip<</script';\n</script>\n" +
		"<style>\np > a { color: red } /* </s */\n</style><p>x</p></div>\n<!-- end -->\n"
	const xml = "<?xml version=\"1.0\"?>\n<!-- a - b\n c -->\n<a x=\"1\">é ] ]] text &amp; more\n<b><![CDATA[ x ] ]] < & é\n ]]></b></a>\n"
	for _, tc := range []struct {
		language, source string
		nodes            []string
	}{
		{"html", html, []string{"comment", "raw_text"}},
		{"vue", "<template><p>x</p></template>\n" + html, []string{"comment", "raw_text"}},
		{"svelte", html, []string{"comment", "raw_text"}},
		{"astro", "---\nconst a = 1;\n---\n" + html, []string{"comment", "raw_text"}},
		{"angular", html, []string{"comment", "raw_text"}},
		{"blade", html, []string{"comment", "raw_text"}},
		{"xml", xml, []string{"Comment", "CharData", "CData"}},
	} {
		t.Run(tc.language, func(t *testing.T) {
			source := []byte(tc.source)
			language := DetectLanguageByName(tc.language).Language()
			parser := gotreesitter.NewParser(language)
			parse := func(ranges []gotreesitter.Range) string {
				parser.SetIncludedRanges(ranges)
				tree, err := parser.Parse(source)
				if err != nil {
					t.Fatal(err)
				}
				defer tree.Release()
				var out strings.Builder
				var walk func(n *gotreesitter.Node, depth int)
				walk = func(n *gotreesitter.Node, depth int) {
					fmt.Fprintf(&out, "%*s%s %v %d-%d\n", depth, "", n.Type(language), n.Range(), n.StartByte(), n.EndByte())
					for i := range n.ChildCount() {
						walk(n.Child(i), depth+1)
					}
				}
				walk(tree.RootNode(), 0)
				return out.String()
			}
			want := parse(nil)
			for _, node := range tc.nodes {
				if !strings.Contains(want, " "+node+" ") {
					t.Fatalf("no node %s in\n%s", node, want)
				}
			}
			at := func(offset int) gotreesitter.Point {
				before := source[:offset]
				return gotreesitter.Point{Row: uint32(bytes.Count(before, []byte("\n"))), Column: uint32(offset - bytes.LastIndexByte(before, '\n') - 1)}
			}
			for offset := range source {
				if source[offset]&0xC0 == 0x80 {
					continue // inside a character
				}
				middle, end := uint32(offset), uint32(len(source))
				got := parse([]gotreesitter.Range{
					{StartByte: 0, EndByte: middle, EndPoint: at(offset)},
					{StartByte: middle, EndByte: end, StartPoint: at(offset), EndPoint: at(len(source))},
				})
				if got != want {
					t.Fatalf("ranges that meet at byte %d give\n%s\nwant\n%s", offset, got, want)
				}
			}
		})
	}
}
