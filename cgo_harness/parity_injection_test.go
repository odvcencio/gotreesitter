//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// injectionTemplates are templates whose embedded documents consist of many pieces.
var injectionTemplates = []struct{ language, query, source string }{
	{"embedded_template", `((content) @injection.content (#set! injection.language "html") (#set! injection.combined))
		((code) @injection.content (#set! injection.language "ruby") (#set! injection.combined))`,
		"<!DOCTYPE html>\n<ul class=\"a <%= kind + 1 %> b\" <%= more %>>\n<% items.each do |i| %>\n  <li id=<%= i.id %>x>" +
			"<%= i.name(\"three #{4}\") %> &amp; é</li>\n<% end %>\n</ul>\n<script>let a = [<%= 5 %>, `b`];</script>\n<!-- <%= c %> --><br>\n" +
			"<%= <<~TEXT %>\n  one #{two}\n<% TEXT %>\n<style>p { margin: <%= x %>px }</style>\n"},
	{"php", `((text) @injection.content (#set! injection.language "html") (#set! injection.combined))`,
		"<html <?php echo $a ?> lang=\"<?= $b ?>\">\n<?php foreach ($c as $d): ?>\n<p><?= $d ?> x</p>\n<?php endforeach ?>\n<script>if (a < <?= 1 ?>) {}</script>\n</html>\n"},
	{"liquid", `((template_content) @injection.content (#set! injection.language "html") (#set! injection.combined))
		((style_content) @injection.content (#set! injection.language "css") (#set! injection.combined))
		((js_content) @injection.content (#set! injection.language "javascript") (#set! injection.combined))`,
		"<p a=\"{{ b }}\">{% if c %}<i>{% endif %}x</i></p>\n{% style %}\np { color: {{ d }}; margin: 1px }\n{% endstyle %}\n" +
			"{% javascript %}\nlet e = `f {{ g }} ${h}`\nlet i = /{{ j }}/\n{% endjavascript %}\n"},
	{"eex", `((partial_expression) @injection.content (#set! injection.language "elixir") (#set! injection.include-children) (#set! injection.combined))`,
		"<%= for i <- @items do %>\n  <li><%= i.name %></li>\n<% end %>\n<%= if a -> %>\"<% else %>b<% end %>\n"},
}

// TestParityInjections compares embedded documents, which consist of many ranges of the text,
// with those of pinned C: of the templates and of random changes to them.
func TestParityInjections(t *testing.T) {
	changed := 40
	if parityRunExhaustive() {
		changed = 600
	}
	pieces := []string{"<%", "%>", "<?php ", "?>", "{{", "}}", "{%", "<b>", "</", ">", "\"", "'", "`", "\n", "<script>", "<!--", "end", "do", "é", "=", "x "}
	for _, tc := range injectionTemplates {
		t.Run(tc.language, func(t *testing.T) {
			parser := gotreesitter.NewInjectionParser()
			for _, name := range []string{tc.language, "html", "ruby", "css", "javascript", "elixir"} {
				parser.RegisterLanguage(name, grammars.DetectLanguageByName(name).Language())
			}
			if err := parser.RegisterInjectionQuery(tc.language, tc.query); err != nil {
				t.Fatal(err)
			}
			rnd := rand.New(rand.NewSource(1))
			documents, ranges, failed := 0, 0, 0
			for i := range changed + 1 {
				source := tc.source
				for range min(i, 1+i%4) {
					at := rnd.Intn(len(source) + 1)
					if rnd.Intn(2) == 0 {
						source = source[:at] + pieces[rnd.Intn(len(pieces))] + source[at:]
					} else {
						source = source[:at] + source[min(len(source), at+1+rnd.Intn(6)):]
					}
				}
				result, err := parser.Parse([]byte(source), tc.language)
				if err != nil {
					t.Fatal(err)
				}
				for _, injection := range result.Injections {
					documents++
					ranges += len(injection.Ranges)
					if diff := differentFromCInRanges(t, source, injection); diff != "" {
						failed++
						if failed <= 5 {
							t.Errorf("%s in %q: %s", injection.Language, source, diff)
						}
					}
				}
			}
			t.Logf("%s: %d documents of %d ranges, %d different from C", tc.language, documents, ranges, failed)
			if documents < changed || ranges < 2*documents {
				t.Errorf("only %d documents of %d ranges", documents, ranges)
			}
		})
	}
}

// differentFromCInRanges parses the ranges of an injection in the whole text, here and in C,
// and compares the trees. The tree of the injection must be the same if it has no error: an
// error costs more if there is text in front of the first range.
func differentFromCInRanges(t *testing.T, source string, injection gotreesitter.Injection) string {
	t.Helper()
	lang := grammars.DetectLanguageByName(injection.Language).Language()
	parser := gotreesitter.NewParser(lang)
	parser.SetIncludedRanges(injection.Ranges)
	tree, err := parser.Parse([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()

	cLang, err := ParityCLanguage(injection.Language)
	if err != nil {
		t.Fatal(err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	cRanges := make([]sitter.Range, len(injection.Ranges))
	for i, r := range injection.Ranges {
		cRanges[i] = sitter.Range{StartByte: uint(r.StartByte), EndByte: uint(r.EndByte),
			StartPoint: sitter.Point{Row: uint(r.StartPoint.Row), Column: uint(r.StartPoint.Column)},
			EndPoint:   sitter.Point{Row: uint(r.EndPoint.Row), Column: uint(r.EndPoint.Column)}}
	}
	if err := cParser.SetIncludedRanges(cRanges); err != nil {
		t.Fatal(err)
	}
	cTree := cParser.Parse([]byte(source), nil)
	defer cTree.Close()

	var errs []string
	compareNodes(tree.RootNode(), lang, cTree.RootNode(), "root", &errs)
	if len(errs) == 0 && !cTree.RootNode().HasError() {
		compareNodes(injection.Tree.RootNode(), lang, cTree.RootNode(), "injection", &errs)
	}
	if len(errs) > 0 {
		return fmt.Sprintf("%d differences: %s", len(errs), strings.Join(slices.Clip(errs[:min(3, len(errs))]), "; "))
	}
	return ""
}
