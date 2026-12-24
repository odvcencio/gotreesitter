package grammars

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// colorsOf returns the capture that each byte of source is shown with.
func colorsOf(t *testing.T, highlighter *gotreesitter.Highlighter, source []byte) []string {
	t.Helper()
	colors := make([]string, len(source))
	for _, r := range highlighter.Highlight(source) {
		for i := r.StartByte; i < r.EndByte; i++ {
			colors[i] = r.Capture
		}
	}
	return colors
}

func highlighterFor(t *testing.T, name string) *gotreesitter.Highlighter {
	t.Helper()
	entry := DetectLanguageByName(name)
	highlighter, err := gotreesitter.NewHighlighter(entry.Language(), entry.HighlightQuery)
	if err != nil {
		t.Fatal(err)
	}
	return highlighter
}

// inContainer writes text with first in front of its first line and next in front of the
// others, and returns where each byte of the text is then.
func inContainer(text, first, next string) (string, []int) {
	var out strings.Builder
	places := make([]int, 0, len(text))
	for i, line := range strings.SplitAfter(text, "\n") {
		if line == "" {
			break
		}
		if i == 0 {
			out.WriteString(first)
		} else {
			out.WriteString(next)
		}
		for b := range len(line) {
			places = append(places, out.Len()+b)
		}
		out.WriteString(line)
	}
	return out.String(), places
}

// TestCodeInContainersHasItsColors puts a fence with code in a quote and in lists. The code
// must have the colors that it has without them.
func TestCodeInContainersHasItsColors(t *testing.T) {
	highlighter := highlighterFor(t, "markdown")
	for _, name := range codeInContainers {
		code := strings.TrimRight(ParseSmokeSample(name), "\n") + "\n"
		fence := "```" + name + "\n" + code + "```\n"
		alone := colorsOf(t, highlighter, []byte(fence))
		for _, container := range []struct{ name, first, next string }{
			{"quote", "> ", "> "}, {"list", "1. ", "   "}, {"quote in a list", "- > ", "  > "},
		} {
			t.Run(name+"/"+container.name, func(t *testing.T) {
				text, places := inContainer(fence, container.first, container.next)
				colors := colorsOf(t, highlighter, []byte(text))
				var wrong bytes.Buffer
				for i, place := range places {
					if colors[place] != alone[i] && strings.TrimSpace(fence[i:i+1]) != "" {
						fmt.Fprintf(&wrong, "\n%d %q: %q, want %q", place, fence[i:i+1], colors[place], alone[i])
					}
				}
				if wrong.Len() > 0 {
					t.Errorf("in %q:%.600s", text, wrong.String())
				}
			})
		}
	}
}

var codeInContainers = []string{"yaml", "python", "haskell", "go", "rust", "json", "javascript", "nix", "bash", "php"}

// TestSameTextInAnotherContainer has two blocks with the same bytes from the first line of
// the code to the last. In the list, the spaces belong to the list.
func TestSameTextInAnotherContainer(t *testing.T) {
	list := "1. x\n\n   ```yaml\n   a: 1\n   b: 2\n   ```\n"
	plain := "```yaml\na: 1\n   b: 2\n```\n"
	highlighter := highlighterFor(t, "markdown")
	for _, order := range [][]string{{plain, list}, {list, plain}} {
		text := order[0] + "\n# x\n\n" + order[1]
		together := colorsOf(t, highlighter, []byte(text))
		for i, part := range order {
			at := i * (len(text) - len(part))
			if got, want := together[at:at+len(part)], colorsOf(t, highlighterFor(t, "markdown"), []byte(part)); strings.Join(got, "|") != strings.Join(want, "|") {
				t.Errorf("%q in %q\ngot  %q\nwant %q", part, text, got, want)
			}
		}
	}
}
