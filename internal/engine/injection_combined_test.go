package engine_test

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// injections parses source with an InjectionParser that knows languages, the first of which is
// the language of source. queries has the injection query of some of them.
func injections(t testing.TB, source string, queries map[string]string, languages ...string) (*gts.InjectionParser, *gts.InjectionResult) {
	t.Helper()
	parser := gts.NewInjectionParser()
	for _, name := range languages {
		parser.RegisterLanguage(name, grammars.DetectLanguageByName(name).Language())
	}
	for name, query := range queries {
		if err := parser.RegisterInjectionQuery(name, query); err != nil {
			t.Fatal(err)
		}
	}
	result, err := parser.Parse([]byte(source), languages[0])
	if err != nil {
		t.Fatal(err)
	}
	return parser, result
}

// describeInjections lists the language and the text of each injection.
func describeInjections(source string, result *gts.InjectionResult) string {
	var out strings.Builder
	for _, injection := range result.Injections {
		fmt.Fprintf(&out, "%s %q\n", injection.Language, textOf([]byte(source), injection))
	}
	return out.String()
}

const erbQuery = `
((content) @injection.content (#set! injection.language "html") (#set! injection.combined))
((code) @injection.content (#set! injection.language "ruby") (#set! injection.combined))
`

// TestCombinedInjection has templates whose pieces make sense only together: a list with a
// loop around its items, and an attribute whose value comes from the code.
func TestCombinedInjection(t *testing.T) {
	source := "<ul>\n<% items.each do |i| %>\n<li class=\"<%= i.kind %>\"><%= i.name %></li>\n<% end %>\n</ul>\n"
	_, result := injections(t, source, map[string]string{"embedded_template": erbQuery}, "embedded_template", "html", "ruby")
	want := "html \"<ul>\\n\\n<li class=\\\"\\\"></li>\\n\\n</ul>\\n\"\n" +
		"ruby \" items.each do |i|  i.kind  i.name  end \"\n"
	if got := describeInjections(source, result); got != want {
		t.Fatalf("got\n%swant\n%s", got, want)
	}
	for _, injection := range result.Injections {
		if injection.Tree.RootNode().HasError() {
			t.Errorf("%s: %s", injection.Language, injection.Tree.RootNode().SExpr(injection.Tree.Language()))
		}
		if injection.Node == nil || injection.Node.StartByte() != injection.Ranges[0].StartByte {
			t.Errorf("%s: the node is not the first one", injection.Language)
		}
		sameAsInPlace(t, []byte(source), injection)
	}
}

// TestCombinedInjectionGroups checks what belongs to one document: the matches of one pattern
// that name the same language. Text that two of its matches share counts once.
func TestCombinedInjectionGroups(t *testing.T) {
	for _, tc := range []struct{ name, language, source, query, want string }{
		{"by language", "markdown", "```json\n[1,\n```\n```yaml\na: 1\n```\n```json\n2]\n```\n",
			`((fenced_code_block (info_string (language) @injection.language) (code_fence_content) @injection.content) (#set! injection.combined))`,
			"json \"[1,\\n2]\\n\"\nyaml \"a: 1\\n\"\n"},
		{"by pattern", "json", `[1, "a", 2, "b"]`,
			"((number) @injection.content (#set! injection.language \"yaml\") (#set! injection.combined))\n" +
				"((string_content) @injection.content (#set! injection.language \"yaml\") (#set! injection.combined))",
			"yaml \"12\"\nyaml \"ab\"\n"},
		{"one in another", "json", `[[1, [2]], [3]]`,
			`((array (array) @injection.content) (#set! injection.language "yaml") (#set! injection.combined) (#set! injection.include-children))`,
			"yaml \"[1, [2]][3]\"\n"},
		{"not combined", "json", `[1, 2]`, `((number) @injection.content (#set! injection.language "yaml"))`, "yaml \"1\"\nyaml \"2\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, result := injections(t, tc.source, map[string]string{tc.language: tc.query}, tc.language, "json", "yaml")
			if got := describeInjections(tc.source, result); got != tc.want {
				t.Errorf("got\n%swant\n%s", got, tc.want)
			}
		})
	}
}

// TestInjectionNamesItsLanguage checks who decides the language of an injection, as in
// tree-sitter-highlight: a captured name, then injection.language, then injection.self, then
// injection.parent, which the outermost document does not have.
func TestInjectionNamesItsLanguage(t *testing.T) {
	const all = `(#set! injection.parent) (#set! injection.self) (#set! injection.language "yaml")`
	markdown := `((html_block) @injection.content (#set! injection.language "html"))`
	for _, tc := range []struct{ name, html, want string }{
		{"captured", `((element (start_tag (tag_name) @injection.language) (text) @injection.content) ` + all + `)`, "json \"1\"\n"},
		{"set", `((element (text) @injection.content) ` + all + `)`, "yaml \"1\"\n"},
		{"self", `((element (text) @injection.content) (#set! injection.parent) (#set! injection.self))`, "html \"1\"\n"},
		{"parent", `((element (text) @injection.content) (#set! injection.parent))`, "markdown \"1\"\n"},
		{"none", `(element (text) @injection.content)`, " \"1\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			languages := []string{"markdown", "html", "json", "yaml"}
			source := "<json>\n1\n</json>\n"
			_, result := injections(t, source, map[string]string{"markdown": markdown, "html": tc.html}, languages...)
			if got, want := describeInjections(source, result), fmt.Sprintf("html %q\n", source)+tc.want; got != want {
				t.Errorf("in Markdown: got\n%swant\n%s", got, want)
			}
			languages[0], languages[1] = "html", "markdown"
			_, result = injections(t, source, map[string]string{"html": tc.html}, languages...)
			if got, want := describeInjections(source, result), strings.Replace(tc.want, "markdown", "", 1); got != want {
				t.Errorf("alone: got\n%swant\n%s", got, want)
			}
		})
	}
}

// TestCombinedInjectionIncremental edits templates at random and compares the injections of
// ParseIncremental with those of a new parser.
func TestCombinedInjectionIncremental(t *testing.T) {
	queries := map[string]string{
		"embedded_template": erbQuery,
		"html": `((script_element (raw_text) @injection.content) (#set! injection.language "javascript"))
			((comment) @injection.content (#set! injection.parent) (#set! injection.include-children))`,
	}
	languages := []string{"embedded_template", "html", "ruby", "javascript"}
	pieces := []string{"<p>", "</p>", "<% if a %>", "<% end %>", "<%= b %>", "<script>f(", ")</script>", "\"", "x", "\n", "<", "%>", "<!-- <%= c %> -->", "é"}
	rnd := rand.New(rand.NewSource(1))
	sessions := 40
	if testing.Short() {
		sessions = 8
	}
	for range sessions {
		var text strings.Builder
		for range 3 + rnd.Intn(12) {
			text.WriteString(pieces[rnd.Intn(len(pieces))])
		}
		source := text.String()
		parser, result := injections(t, source, queries, languages...)
		for range 6 {
			from := rnd.Intn(len(source) + 1)
			to := min(len(source), from+rnd.Intn(4))
			insert := ""
			if rnd.Intn(3) > 0 {
				insert = pieces[rnd.Intn(len(pieces))]
			}
			edited := source[:from] + insert + source[to:]
			result.Tree.Edit(gts.InputEdit{
				StartByte: uint32(from), OldEndByte: uint32(to), NewEndByte: uint32(from + len(insert)),
				StartPoint: pointIn(source, from), OldEndPoint: pointIn(source, to), NewEndPoint: pointIn(edited, from+len(insert)),
			})
			next, err := parser.ParseIncremental([]byte(edited), "embedded_template", result)
			if err != nil {
				t.Fatal(err)
			}
			_, want := injections(t, edited, queries, languages...)
			if got, want := outlineOfInjections(next), outlineOfInjections(want); got != want {
				t.Fatalf("%q -> %q\ngot  %s\nwant %s", source, edited, got, want)
			}
			source, result = edited, next
		}
	}
}

func outlineOfInjections(result *gts.InjectionResult) string {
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
