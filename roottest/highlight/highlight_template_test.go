package highlight_test

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// templates has a file in each template language. The pieces of its HTML and of its code make
// sense only together: tags that are open across the code, attributes whose value comes from
// it, and blocks of code around text.
var templates = []struct {
	language, source string
	colors           []colored
}{
	{"embedded_template", `<ul class="a <%= kind + 1 %> b">
<% items.each do |i| %>
  <li id="two"><%= i.name("three") %></li>
<% end %>
</ul>
<script>let four = [<%= i.count %>, 5];</script>
<style>p { margin: 6px }</style>
<%graphql query { user } %>
`, []colored{
		{"ul class", "tag"}, {"a <", "string"}, {"kind", "function.method"}, {"1 %", "number"}, {" %> b", ""}, {"b\">", "string"},
		{"do |", "keyword"}, {"id=", "attribute"}, {`two"`, "string"}, {`"three"`, "string"}, {"li>", "tag"}, {"end %", "keyword"}, {"ul>\n", "tag"},
		{"let four", "keyword"}, {"5];", "number"}, {"margin", "property"}, {"6px", "number"}, {"query {", "keyword"},
	}},
	{"php", `<ul class="a <?php echo $kind ?> b">
<?php foreach ($items as $i): ?>
  <li id="two"><?= $i->name("three") ?></li>
<?php endforeach ?>
</ul>
<?php $page = <<<HTML
<b title="four">x</b>
HTML;
`, []colored{
		{"ul class", "tag"}, {"a <", "string"}, {"echo", "keyword"}, {"b\">", "string"}, {"foreach (", "keyword"},
		{"id=", "attribute"}, {`two"`, "string"}, {"li>", "tag"}, {"ul>\n", "tag"}, {"title=", "attribute"}, {`four"`, "string"},
	}},
	{"twig", `<ul class="a {{ kind }} b">
{% for i in items %}
  <li id="two">{{ i.name }}</li>
{% endfor %}
</ul>
`, []colored{
		{"ul class", "tag"}, {"a {", "string"}, {"b\">", "string"}, {"id=", "attribute"}, {`two"`, "string"}, {"li>", "tag"}, {"ul>\n", "tag"},
	}},
	{"liquid", `---
title: one
---
<ul class="a {{ kind }} b">
{% for i in items %}
  <li id="two">{{ i.name }}</li>
{% endfor %}
</ul>
{% javascript %} let three = 3; {% endjavascript %}
{% stylesheet %} p { color: {{ color }}; margin: 4px } {% endstylesheet %}
{% schema %} {"five": true} {% endschema %}
`, []colored{
		{"title", "property"}, {"ul class", "tag"}, {"a {", "string"}, {"b\">", "string"}, {"id=", "attribute"}, {`two"`, "string"}, {"li>", "tag"},
		{"let three", "keyword"}, {"margin", "property"}, {"4px", "number"}, {`"five"`, "string.special.key"},
	}},
	{"heex", `<ul class={kind <> "one"}>
<%= for i <- @items do %>
  <li id="two"><%= i.name("three") %></li>
<% end %>
</ul>
`, []colored{
		{"kind", "variable"}, {`"one"`, "string"}, {"for i", "keyword"}, {"do %", "keyword"}, {`"three"`, "string"}, {"end %", "keyword"},
	}},
	{"eex", `<ul>
<%= for i <- @items do %>
  <li id="two"><%= i.name("three") %></li>
<% end %>
</ul>
`, []colored{
		{"for i", "keyword"}, {"do %", "keyword"}, {`"three"`, "string"}, {"end %", "keyword"}, {"li id", ""},
	}},
	{"templ", `package p

templ List(kind string) {
	<style>p { margin: 1px }</style>
	<script>let two = 2</script>
}
`, []colored{
		{"package", "keyword"}, {"margin", "property"}, {"let two", "keyword"},
	}},
}

func TestHighlightTemplates(t *testing.T) {
	for _, tc := range templates {
		t.Run(tc.language, func(t *testing.T) {
			requireColors(t, tc.language, tc.source, tc.colors)
		})
	}
}

// TestHighlightPartOfTemplate wants a part of a template to have the colors that it has in the
// whole. The code or HTML in a part belongs to a document that the rest of the text decides.
func TestHighlightPartOfTemplate(t *testing.T) {
	for _, tc := range templates {
		t.Run(tc.language, func(t *testing.T) {
			h, _ := highlighterForEntry(t, tc.language)
			source := []byte(tc.source)
			whole, tree := h.HighlightIncremental(source, nil)
			defer tree.Release()
			for _, size := range []uint32{1, 3, 20, 70} {
				for start := uint32(0); start < uint32(len(source)); start++ {
					got, want := h.HighlightTreeRange(tree, start, start+size), cutRanges(whole, start, start+size)
					if !slices.Equal(got, want) {
						t.Fatalf("bytes %d to %d: got%s\nwant%s", start, start+size, describeRanges(source, got), describeRanges(source, want))
					}
				}
			}
		})
	}
}

// TestHighlightTemplateEditSession edits templates at random places. After each edit the
// highlighter that has seen the whole session must return what a new one returns.
func TestHighlightTemplateEditSession(t *testing.T) {
	insert := []string{"x", "\n", " ", "\"", "1", "<%", "%>", "<?php ", "?>", "{{", "}}", "<b>", "</", ">", "end"}
	for i, tc := range templates {
		t.Run(tc.language, func(t *testing.T) {
			h, _ := highlighterForEntry(t, tc.language)
			source := []byte(tc.source)
			ranges, tree := h.HighlightIncremental(source, nil)
			rng := rand.New(rand.NewSource(int64(i)))
			for step := range 120 {
				start := rng.Intn(len(source) + 1)
				end, text := start, insert[rng.Intn(len(insert))]
				if len(source) > len(tc.source) {
					end, text = min(len(source), start+1+rng.Intn(3)), ""
				}
				next := slices.Concat(source[:start], []byte(text), source[end:])
				tree.Edit(gotreesitter.InputEdit{
					StartByte: uint32(start), OldEndByte: uint32(end), NewEndByte: uint32(start + len(text)),
					StartPoint: pointAt(source, start), OldEndPoint: pointAt(source, end), NewEndPoint: pointAt(next, start+len(text)),
				})
				old := tree
				ranges, tree = h.HighlightIncremental(next, old)
				old.Release()
				source = next
				fresh, _ := highlighterForEntry(t, tc.language)
				if want := fresh.HighlightTreeRange(tree, 0, uint32(len(source))); !slices.Equal(ranges, want) {
					t.Fatalf("step %d: got%s\nwant%s", step, describeRanges(source, ranges), describeRanges(source, want))
				}
			}
			tree.Release()
		})
	}
}

// TestHighlightPHPFragment has PHP without its open tag, as most examples in Markdown files
// are. PHP itself takes such a text for HTML.
func TestHighlightPHPFragment(t *testing.T) {
	const fence = "```"
	code := "if ($a < 2) { echo \"one\"; }\n$page = <<<HTML\n<b title=\"two\">x</b>\nHTML;\n"
	colors := []colored{{"if (", "keyword"}, {"a <", "variable"}, {"2)", "number"}, {"echo", "keyword"}, {`one"`, "string"}, {"b title", "tag"}, {"title", "attribute"}, {`two"`, "string"}}
	t.Run("in Markdown", func(t *testing.T) { requireColors(t, "markdown", fence+"php\n"+code+fence+"\n", colors) })
	t.Run("in a list", func(t *testing.T) {
		requireColors(t, "markdown", "- "+fence+"php\n  if ($a < 2) {\n    echo \"one\";\n  }\n  "+fence+"\n", colors[:5])
	})
	t.Run("in PHP", func(t *testing.T) {
		requireColors(t, "php", "<?php\n$b = <<<'PHP'\n"+strings.Split(code, "$page")[0]+"PHP;\n", colors[:5])
	})
	t.Run("only HTML", func(t *testing.T) {
		requireColors(t, "markdown", fence+"php\n<p title=\"one\">if</p>\n"+fence+"\n", []colored{{"p title", "tag"}, {`one"`, "string"}, {"if<", ""}})
	})
	t.Run("with its tag", func(t *testing.T) {
		requireColors(t, "markdown", fence+"php\n<p><?php echo 1 ?></p>\n"+fence+"\n", []colored{{"p><", "tag"}, {"echo", "keyword"}, {"1 ?", "number"}})
	})
}

// TestHighlightKeepsToItsText has a string in HTML with code in the middle. The color of the
// string must leave out the code, also where the code has no color of its own.
func TestHighlightKeepsToItsText(t *testing.T) {
	source := "<p id=\"one <%= [two  ,  three] %> four\">"
	h, _ := highlighterForEntry(t, "embedded_template")
	ranges := h.Highlight([]byte(source))
	from, to := len("<p id=\"one "), len("<p id=\"one <%= [two  ,  three] %>")
	for at := range len(source) {
		capture, inside := captureAt(ranges, uint32(at)), at >= from && at < to
		if want := at >= len("<p id=\"") && at < len(source)-len("\">") && !inside; (capture == "string") != want {
			t.Errorf("%q at %d has capture %q", source[at], at, capture)
		}
	}
	if t.Failed() {
		fmt.Println(describeRanges([]byte(source), ranges))
	}
}

// TestHighlightInsideInjections covers embedded languages in embedded languages.
func TestHighlightInsideInjections(t *testing.T) {
	const fence = "```"
	requireColors(t, "markdown", "# Title\n\n"+fence+"html\n<p>x</p>\n<script>let one = `2${3}`</script>\n"+fence+"\n\n"+
		"<div>\n<style>p { margin: 4px }</style>\n</div>\n\n"+
		"> "+fence+"markdown\n> "+fence+fence+"\n> "+fence+"\n\n"+
		"- "+fence+"yaml\n  jobs:\n    run: echo \"$five\"\n  "+fence+"\n", []colored{
		{"p>x", "tag"}, {"let one", "keyword"}, {"3}", "number"}, {"margin", "property"}, {"4px", "number"},
		{"echo", "function"}, {"five", "property"},
	})
}

// TestHighlightInjectionInItself has Markdown in Markdown. Ten levels have colors.
func TestHighlightInjectionInItself(t *testing.T) {
	for _, tc := range []struct {
		levels int
		want   string
	}{{0, "text.title"}, {1, "text.title"}, {10, "text.title"}, {11, ""}} {
		source := "# Title\n"
		for level := range tc.levels {
			fence := strings.Repeat("`", 3+level)
			source = fence + "markdown\n" + source + fence + "\n"
		}
		requireColors(t, "markdown", source, []colored{{"Title", tc.want}})
	}
}
