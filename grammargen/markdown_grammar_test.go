package grammargen

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/tablebuild/ref"
)

// TestMarkdownGrammarEqualsPinnedGrammarJSON checks that MarkdownGrammar is
// the grammar.json of the pinned tree-sitter-markdown commit, rule for rule
// and in the same order. The tests of internal/tablebuild compare the tables
// of that file with the parser.c of the same commit.
func TestMarkdownGrammarEqualsPinnedGrammarJSON(t *testing.T) {
	text, err := ExportGrammarJSON(MarkdownGrammar())
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := os.ReadFile("../internal/tablebuild/testdata/markdown/grammar.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ref.GrammarRecords(text)
	if err != nil {
		t.Fatal(err)
	}
	want, err := ref.GrammarRecords(pinned)
	if err != nil {
		t.Fatal(err)
	}
	if d := ref.Compare(got, want); d != nil {
		t.Fatalf("MarkdownGrammar differs from the pinned grammar.json:\n%s", d)
	}
	var gotDoc, wantDoc map[string]any
	if err := json.Unmarshal(text, &gotDoc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(pinned, &wantDoc); err != nil {
		t.Fatal(err)
	}
	delete(wantDoc, "$schema")
	if !reflect.DeepEqual(gotDoc, wantDoc) {
		t.Fatal("the exported document differs from the pinned grammar.json")
	}
}

// markdownParser generates the language of g and attaches the scanner.
func markdownParser(t *testing.T, g *Grammar) (*gotreesitter.Parser, *gotreesitter.Language) {
	t.Helper()
	lang := mustGenerate(t, g)
	if !grammars.AdaptScannerForLanguage("markdown", lang) {
		t.Fatal("the Markdown scanner does not fit the generated language")
	}
	return gotreesitter.NewParser(lang), lang
}

func markdownTree(t *testing.T, p *gotreesitter.Parser, lang *gotreesitter.Language, src string) string {
	t.Helper()
	tree, err := p.Parse([]byte(src))
	if err != nil {
		t.Fatalf("%q: %v", src, err)
	}
	defer tree.Release()
	if end := tree.RootNode().EndByte(); int(end) != len(src) {
		t.Errorf("%q: the tree ends at byte %d", src, end)
	}
	return tree.RootNode().SExpr(lang)
}

// commonMarkCases has one text for each construct of CommonMark sections 3 to
// 6 and for tables. MarkdownGrammar is the block grammar: it leaves the text
// of a line in one (inline) node.
var commonMarkCases = []struct{ name, src string }{
	// §4.1 Thematic breaks
	{"tb_star", "***\n"},
	{"tb_dash", "---\n"},
	{"tb_under", "___\n"},
	{"tb_spaced", " - - -\n"},
	{"tb_after_para", "a\n\n***\n"},

	// §4.2 ATX headings
	{"atx_h1", "# h\n"},
	{"atx_h6", "###### h\n"},
	{"atx_closed", "# h #\n"},
	{"atx_trailing_hashes", "## h ##\n"},
	{"atx_empty", "#\n"},

	// §4.3 Setext headings
	{"setext_h1", "H\n=\n"},
	{"setext_h2", "H\n-\n"},
	{"setext_multiline", "a\nb\n===\n"},

	// §4.4 Indented code blocks
	{"indent_code", "    code\n"},
	{"indent_code_after_para", "para\n\n    code\n"},

	// §4.5 Fenced code blocks
	{"fence_basic", "```\nx\n```\n"},
	{"fence_info", "```go\nx\n```\n"},
	{"fence_tilde", "~~~\nx\n~~~\n"},
	{"fence_blank_lines", "```\n\nx\n\n```\n"},
	{"fence_no_close", "```\nx\n"},
	{"fence_after_para", "p\n\n```\nx\n```\n"},
	{"fence_after_heading", "# h\n\n```\nx\n```\n"},

	// §4.6 HTML blocks (types 1-7)
	{"html_pre", "<pre>x</pre>\n"},
	{"html_comment", "<!-- c -->\n"},
	{"html_pi", "<?php ?>\n"},
	{"html_decl", "<!DOCTYPE html>\n"},
	{"html_cdata", "<![CDATA[x]]>\n"},
	{"html_div", "<div>x</div>\n"},
	{"html_div_blank_para", "<div>x</div>\n\npara\n"},
	{"html_aside_then_fence", "<aside>x</aside>\n\n```\nc\n```\n"},
	{"html_type7_blank_para", "<custom>x</custom>\n\npara\n"},

	// §4.7 Link reference definitions
	{"lrd_basic", "[a]: /url\n"},
	{"lrd_title", "[a]: /url \"t\"\n"},
	{"lrd_two_consecutive", "[a]: /u1\n[b]: /u2\n"},
	{"lrd_after_para", "p\n\n[a]: /url\n"},
	{"lrd_title_next_line", "[a]: /url\n\"title\"\n"},
	{"lrd_dest_next_line", "[a]:\n/url\n"},
	{"lrd_then_setext_underline", "[a]: /url\n---\n"},

	// §4.8/§4.9 Paragraphs & blank lines
	{"para", "hello world\n"},
	{"para_multiline", "line one\nline two\n"},
	{"blank_lines", "a\n\n\n\nb\n"},

	// §5.1 Block quotes
	{"bq", "> q\n"},
	{"bq_nested", "> > inner\n"},
	{"bq_lazy", "> a\nb\n"},
	{"bq_multi_para", "> a\n>\n> b\n"},
	{"bq_then_list", "> q\n\n- a\n"},
	{"bq_contains_fence", "> ```\n> x\n> ```\n"},

	// §5.2/§5.3 List items & lists
	{"ul_dash", "- a\n"},
	{"ul_two_items", "- a\n- b\n"},
	{"ul_star", "* a\n"},
	{"ul_plus", "+ a\n"},
	{"ol_dot", "1. a\n"},
	{"ol_paren", "1) a\n"},
	{"ul_loose", "- a\n\n- b\n"},
	{"ul_nested", "- a\n  - b\n"},
	{"ul_multi_para_item", "- a\n\n  b\n"},
	{"list_mixed_types", "1. a\n- b\n"},
	{"list_after_para", "p\n\n- a\n"},
	{"heading_between_lists", "1. a\n\n## h\n\n2. b\n"},
	{"para_after_list", "- a\n\nfoo\n"},
	{"task_list", "- [ ] a\n- [x] b\n"},

	// §6 Inlines (block-level wrapping parity)
	{"emph", "*em* and _em_\n"},
	{"strong", "**strong**\n"},
	{"code_span", "`code`\n"},
	{"code_span_with_pipe", "`a|b`\n"},
	{"strikethrough", "~~x~~\n"},
	{"link_inline", "[t](/u)\n"},
	{"link_reference_use", "[t][r]\n\n[r]: /u\n"},
	{"image", "![alt](/u)\n"},
	{"autolink", "<http://example.com>\n"},
	{"raw_html_inline", "a <span>b</span> c\n"},
	{"hard_break_backslash", "a\\\nb\n"},
	{"hard_break_spaces", "a  \nb\n"},
	{"backslash_escape", "\\*not emph\\*\n"},
	{"entities", "&amp; &#35; &#X22;\n"},

	// GFM tables
	{"table_basic", "| a | b |\n|---|---|\n| 1 | 2 |\n"},
	{"table_alignment", "| L | C | R |\n|:--|:-:|--:|\n| 1 | 2 | 3 |\n"},
	{"table_inline_cells", "| a | b |\n|---|---|\n| **x** | `y` |\n"},

	// §3 Precedence / mixed document
	{"mixed_document", "# T\n\np\n\n- a\n- b\n\n> q\n\n```\nc\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n"},
}

// TestMarkdownGrammarCommonMarkParity checks that MarkdownGrammar gives the
// trees of the shipped Markdown language.
func TestMarkdownGrammarCommonMarkParity(t *testing.T) {
	p, lang := markdownParser(t, MarkdownGrammar())
	shippedLang := grammars.MarkdownLanguage()
	shipped := gotreesitter.NewParser(shippedLang)
	for _, tc := range commonMarkCases {
		t.Run(tc.name, func(t *testing.T) {
			got, want := markdownTree(t, p, lang, tc.src), markdownTree(t, shipped, shippedLang, tc.src)
			if got != want {
				t.Errorf("%q:\n got %s\nwant %s", tc.src, got, want)
			}
		})
	}
}

// TestMarkdownGrammarExtension adds a $$ ... $$ block, written the way the
// upstream grammar writes its fenced code block. Lines that look like
// Markdown blocks must stay text inside it, and ordinary Markdown must keep
// its trees.
func TestMarkdownGrammarExtension(t *testing.T) {
	g := ExtendGrammar("markdown", MarkdownGrammar(), func(g *Grammar) {
		g.Define("block_math", Seq(
			Alias(Str("$$"), "block_math_delimiter", true),
			Sym("_newline"),
			Choice(Alias(Repeat1(Choice(Sym("_line"), Sym("_newline"))), "math_content", true), Blank()),
			Alias(Str("$$"), "block_math_delimiter", true),
			Choice(Sym("_newline"), Sym("_eof"))))
		blocks := g.Rules["_block_not_section"]
		blocks.Children = append(blocks.Children, Sym("block_math"))
	})
	p, lang := markdownParser(t, g)

	const math = "(block_math (block_math_delimiter) (math_content) (block_math_delimiter))"
	for src, want := range map[string]string{
		"$$\nx\n$$\n":         "(document (section " + math + "))",
		"$$\nx\n\ny\n$$\n":    "(document (section " + math + "))",
		"$$\n- x\n$$\n":       "(document (section " + math + "))",
		"$$\n> x\n$$\n":       "(document (section " + math + "))",
		"$$\n---\n$$\n":       "(document (section " + math + "))",
		"p\n\n$$\n1. x\n$$\n": "(document (section (paragraph (inline)) " + math + "))",
	} {
		if got := markdownTree(t, p, lang, src); got != want {
			t.Errorf("%q:\n got %s\nwant %s", src, got, want)
		}
	}

	shippedLang := grammars.MarkdownLanguage()
	shipped := gotreesitter.NewParser(shippedLang)
	for _, tc := range commonMarkCases {
		if got, want := markdownTree(t, p, lang, tc.src), markdownTree(t, shipped, shippedLang, tc.src); got != want {
			t.Errorf("%s changed under the extension:\n got %s\nwant %s", tc.name, got, want)
		}
	}
}
