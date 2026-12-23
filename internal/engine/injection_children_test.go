package engine_test

import (
	"bytes"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

const fenceQuery = `((fenced_code_block (info_string (language) @injection.language) (code_fence_content) @injection.content))`

func fenceParser(t testing.TB, query string, languages ...string) *gts.InjectionParser {
	t.Helper()
	parser := gts.NewInjectionParser()
	parser.RegisterLanguage("markdown", grammars.MarkdownLanguage())
	for _, name := range languages {
		parser.RegisterLanguage(name, grammars.DetectLanguageByName(name).Language())
	}
	if err := parser.RegisterInjectionQuery("markdown", query); err != nil {
		t.Fatal(err)
	}
	return parser
}

// textOf is the text of an injected document.
func textOf(source []byte, injection gts.Injection) string {
	var text strings.Builder
	for _, r := range injection.Ranges {
		text.Write(source[r.StartByte:r.EndByte])
	}
	return text.String()
}

// TestInjectionLeavesOutChildren parses code in a list and in a quote. The indentation and
// the > in front of each line belong to the list and the quote. So the code is parsed without
// the named children of the captured node, and with injection.include-children it is parsed
// whole.
func TestInjectionLeavesOutChildren(t *testing.T) {
	whole := strings.TrimSuffix(fenceQuery, ")") + " (#set! injection.include-children))"
	for _, tc := range []struct {
		name, source, query, want string
		clean                     bool
	}{
		{"list", "1. text\n\n   ```yaml\n   a: 1\n   b:\n     c: 2\n   d: 3\n   ```\n", fenceQuery, "a: 1\nb:\n  c: 2\nd: 3\n", true},
		{"quote", "> ```yaml\n> a: 1\n> b:\n>   c: 2\n> d: 3\n> ```\n", fenceQuery, "a: 1\nb:\n  c: 2\nd: 3\n", true},
		{"quote in a list", "- > ```yaml\n  > a:\n  >   - b\n  > ```\n", fenceQuery, "a:\n  - b\n", true},
		{"no container", "```yaml\na: 1\nb:\n  c: 2\n```\n", fenceQuery, "a: 1\nb:\n  c: 2\n", true},
		{"with the children", "> ```yaml\n> a: 1\n> b:\n>   c: 2\n> ```\n", whole, "a: 1\n> b:\n>   c: 2\n> ", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := []byte(tc.source)
			result, err := fenceParser(t, tc.query, "yaml").Parse(source, "markdown")
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Injections) != 1 {
				t.Fatalf("%d injections", len(result.Injections))
			}
			injection := result.Injections[0]
			if got := textOf(source, injection); got != tc.want {
				t.Errorf("text %q, want %q", got, tc.want)
			}
			if got := !injection.Tree.RootNode().HasError(); got != tc.clean {
				t.Errorf("parsed without an error: %t, want %t", got, tc.clean)
			}
			sameAsInPlace(t, source, injection)
		})
	}
}

// sameAsInPlace compares the tree of an injection with a parse of the whole source that
// includes only its ranges.
func sameAsInPlace(t *testing.T, source []byte, injection gts.Injection) {
	t.Helper()
	if injection.Tree == nil || injection.Tree.RootNode().HasError() {
		return // the text in front of the ranges has a part in the cost of an error
	}
	parser := gts.NewParser(injection.Tree.Language())
	parser.SetIncludedRanges(injection.Ranges)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	if got, want := outlineOf(injection.Tree.RootNode()), outlineOf(tree.RootNode()); got != want {
		t.Errorf("%s in %q\nranges %v\ngot  %s\nwant %s", injection.Language, source, injection.Ranges, got, want)
	}
}

func outlineOf(n *gts.Node) string {
	var out strings.Builder
	var walk func(n *gts.Node)
	walk = func(n *gts.Node) {
		fmt.Fprintf(&out, "(%d %d-%d %v-%v %t %t", n.Symbol(), n.StartByte(), n.EndByte(), n.StartPoint(), n.EndPoint(), n.IsMissing(), n.HasError())
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
		out.WriteByte(')')
	}
	walk(n)
	return out.String()
}

// TestInjectionOfChildrenOnly has a content node whose text all belongs to its children.
func TestInjectionOfChildrenOnly(t *testing.T) {
	source := []byte("```yaml\na: 1\n```\n")
	result, err := fenceParser(t, `((fenced_code_block) @injection.content (#set! injection.language "yaml"))`, "yaml").Parse(source, "markdown")
	if err != nil {
		t.Fatal(err)
	}
	for _, injection := range result.Injections {
		if text := textOf(source, injection); strings.TrimSpace(text) != "" {
			t.Errorf("an injection of %q", text)
		}
	}
}

// TestInjectionInsideInjection has a script in HTML code in a quote. The > in front of its
// lines belongs to neither of the two.
func TestInjectionInsideInjection(t *testing.T) {
	parser := fenceParser(t, fenceQuery, "html", "javascript")
	if err := parser.RegisterInjectionQuery("html", `((script_element (raw_text) @injection.content) (#set! injection.language "javascript"))`); err != nil {
		t.Fatal(err)
	}
	source := []byte("> ```html\n> <script>\n> let a = `b\n> c`;\n> </script>\n> ```\n")
	result, err := parser.Parse(source, "markdown")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Injections) != 2 {
		t.Fatalf("%d injections", len(result.Injections))
	}
	script := result.Injections[1]
	if got, want := textOf(source, script), "\nlet a = `b\nc`;\n"; got != want {
		t.Errorf("text %q, want %q", got, want)
	}
	if script.Tree.RootNode().HasError() {
		t.Error("the script has a syntax error")
	}
	sameAsInPlace(t, source, script)
}

// TestInjectionChildrenIncremental edits documents with code in lists and quotes at random.
// The result must be that of a new parse.
func TestInjectionChildrenIncremental(t *testing.T) {
	const document = "# T\n\n1. one\n\n   ```yaml\n   a: 1\n   b:\n     - c\n   ```\n\n> ```python\n> if x:\n>     \"\"\"a\n>     b\"\"\"\n> ```\n\n- > ```json\n  > {\"a\": [1,\n  > 2]}\n  > ```\n\n```yaml\nk: v\n```\n"
	pieces := []string{"", "", "\n", " ", "> ", "   ", "x", "\"", "- ", "```", "```yaml\n", "   a: 2\n", "> y = 1\n"}
	random := rand.New(rand.NewSource(1))
	rounds := 400
	if testing.Short() {
		rounds = 60
	}
	for range rounds {
		parser, source := fenceParser(t, fenceQuery, "yaml", "python", "json"), []byte(document)
		result, err := parser.Parse(source, "markdown")
		if err != nil {
			t.Fatal(err)
		}
		var edits []gts.InputEdit
		for range 1 + random.Intn(4) {
			start := random.Intn(len(source) + 1)
			end := min(start+random.Intn(4)*random.Intn(3), len(source))
			piece := pieces[random.Intn(len(pieces))]
			next := slices.Concat(source[:start], []byte(piece), source[end:])
			edit := gts.InputEdit{StartByte: uint32(start), OldEndByte: uint32(end), NewEndByte: uint32(start + len(piece)),
				StartPoint: placeOf(source, start), OldEndPoint: placeOf(source, end), NewEndPoint: placeOf(next, start+len(piece))}
			edits = append(edits, edit)
			result.Tree.Edit(edit)
			source = next
			if result, err = parser.ParseIncremental(source, "markdown", result); err != nil {
				t.Fatal(err)
			}
			fresh, err := fenceParser(t, fenceQuery, "yaml", "python", "json").Parse(source, "markdown")
			if err != nil {
				t.Fatal(err)
			}
			if got, want := outlineOfResult(result), outlineOfResult(fresh); got != want {
				t.Fatalf("after the edits %+v: %q\ngot  %s\nwant %s", edits, source, got, want)
			}
		}
		for _, injection := range result.Injections {
			sameAsInPlace(t, source, injection)
		}
	}
}

func outlineOfResult(result *gts.InjectionResult) string {
	var out strings.Builder
	for _, injection := range result.Injections {
		fmt.Fprintf(&out, "%s %v", injection.Language, injection.Ranges)
		if injection.Tree != nil {
			out.WriteString(outlineOf(injection.Tree.RootNode()))
		}
		out.WriteByte('\n')
	}
	return out.String()
}

func placeOf(text []byte, offset int) gts.Point {
	line := bytes.LastIndexByte(text[:offset], '\n') + 1
	return gts.Point{Row: uint32(bytes.Count(text[:line], []byte("\n"))), Column: uint32(offset - line)}
}
