package highlight_test

import (
	"strings"
	"testing"
)

// colored is a piece of text and the capture that must color its first byte, "" for none.
type colored struct{ text, capture string }

func requireColors(t *testing.T, language, source string, want []colored) {
	t.Helper()
	h, _ := highlighterForEntry(t, language)
	ranges := h.Highlight([]byte(source))
	for _, w := range want {
		at := strings.Index(source, w.text)
		if at < 0 || strings.Count(source, w.text) != 1 {
			t.Fatalf("%s: %q must be in the source once", language, w.text)
		}
		if got := captureAt(ranges, uint32(at)); got != w.capture {
			t.Errorf("%s: %q has capture %q, want %q", language, w.text, got, w.capture)
		}
	}
}

// TestHighlightHTMLScriptsAndStyles covers the code inside HTML and the grammars that
// extend it.
func TestHighlightHTMLScriptsAndStyles(t *testing.T) {
	const page = `<style media="screen">a { margin: 1px }</style>
<script>let two = f(2)</script>
<script type=module>const three = 3</script>
<script type="application/ld+json">{"four": true}</script>
<script type="text/x-template"><b>var five = 5</b></script>
<script src="six.js"></script>
`
	pageColors := []colored{
		{"margin", "property"}, {"1px", "number"},
		{"let two", "keyword"}, {"2)", "number"},
		{"const three", "keyword"},
		{`"four"`, "string.special.key"}, {"true", "constant.builtin"},
		{"var five", ""},
	}
	for _, language := range []string{"html", "angular", "blade"} {
		requireColors(t, language, page, pageColors)
	}

	requireColors(t, "vue", `<template><p :a="b + 1">{{ c + 2 }}</p></template>
<script lang="ts" setup>
const three: number = 3
</script>
<style scoped lang="scss">
a { b { width: $four } }
</style>
`, []colored{
		{"1\"", "number"}, {"2 }}", "number"},
		{"const three", "keyword"}, {"number", "type.builtin"},
		{"$four", "variable"},
	})

	requireColors(t, "svelte", `<script type="module" lang="ts">
let one: number = 1
</script>
<p>{one + 2}</p>
{#if one > 3}four{/if}
<style>p { margin: 5px }</style>
`, []colored{
		{"let one", "keyword"}, {"number", "type.builtin"},
		{"2}", "number"}, {"3}", "number"}, {"four", ""},
		{"margin", "property"},
	})

	requireColors(t, "astro", `---
const one: number = 1
---
<p class={one + 2}>{one + 3}</p>
{one && <i>four</i>}
<style lang="scss">p { width: $width }</style>
<script>let five: string = "5"</script>
`, []colored{
		{"const one", "keyword"}, {"number", "type.builtin"},
		{"2}", "number"}, {"3}", "number"},
		{"one &&", "variable"}, {"i>four", "tag"}, {"four", "markup.italic"},
		{"$width", "variable"},
		{"let five", "keyword"}, {"string", "type.builtin"},
	})
}

// TestHighlightFenceNamedByExtension covers code fences whose language is given as a
// file extension.
func TestHighlightFenceNamedByExtension(t *testing.T) {
	for name, code := range map[string]colored{
		"kt": {"val one = 1", "keyword"}, "cs": {"return one;", "keyword"}, "jsx": {"let one = 1", "keyword"},
		"hs": {"import One", "keyword.import"}, "tf": {"one = true", "variable.member"}, "fs": {"let one = 1", "keyword.function"},
		"go": {"func one() {}", "keyword"}, "txt": {"let one = 1", ""}, "output": {"let one = 1", ""},
	} {
		t.Run(name, func(t *testing.T) {
			requireColors(t, "markdown", "# Title\n\n```"+name+"\n"+code.text+"\n```\n", []colored{code})
		})
	}
}
