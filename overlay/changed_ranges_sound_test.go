package overlay

import (
	"bytes"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// crsAssertRangesWellFormed checks that ranges are sorted,
// non-overlapping, inside newSource, and carry points matching
// their bytes.
func crsAssertRangesWellFormed(t *testing.T, ranges []gotreesitter.Range, newSource []byte) {
	t.Helper()
	for i, r := range ranges {
		if r.StartByte > r.EndByte || int(r.EndByte) > len(newSource) {
			t.Fatalf("range %d %v is outside the new source (%d bytes)", i, r, len(newSource))
		}
		if want := pointAt(newSource[:r.StartByte]); r.StartPoint != want {
			t.Fatalf("range %d %v has StartPoint %v, want %v for byte %d", i, r, r.StartPoint, want, r.StartByte)
		}
		if want := pointAt(newSource[:r.EndByte]); r.EndPoint != want {
			t.Fatalf("range %d %v has EndPoint %v, want %v for byte %d", i, r, r.EndPoint, want, r.EndByte)
		}
		if i > 0 && r.StartByte < ranges[i-1].EndByte {
			t.Fatalf("ranges not sorted/non-overlapping at %d: %v", i, ranges)
		}
	}
}

// crsAssertHunksCovered checks that every new byte in the given
// hunks lies inside a range, and that a pure deletion hunk's point
// lies in or at a range (a zero-width range there counts).
func crsAssertHunksCovered(t *testing.T, ranges []gotreesitter.Range, hunks []hunk) {
	t.Helper()
	coversByte := func(pos int) bool {
		for _, r := range ranges {
			if int(r.StartByte) <= pos && pos < int(r.EndByte) {
				return true
			}
		}
		return false
	}
	coversPoint := func(pos int) bool {
		for _, r := range ranges {
			if int(r.StartByte) <= pos && pos <= int(r.EndByte) {
				return true
			}
		}
		return false
	}
	for _, h := range hunks {
		if h.newStart == h.newEnd {
			if !coversPoint(h.newStart) {
				t.Fatalf("pure deletion at %d is in no range: %v", h.newStart, ranges)
			}
			continue
		}
		for pos := h.newStart; pos < h.newEnd; pos++ {
			if !coversByte(pos) {
				t.Fatalf("changed byte %d is in no range: ranges %v", pos, ranges)
			}
		}
	}
}

// crsChangedSpan returns the span of new text between the common
// prefix and suffix with old (the reviewer's changed span for a
// hidden-token edit).
func crsChangedSpan(oldSource, newSource []byte) (int, int) {
	p := 0
	for p < len(oldSource) && p < len(newSource) && oldSource[p] == newSource[p] {
		p++
	}
	s := 0
	for s < len(oldSource)-p && s < len(newSource)-p &&
		oldSource[len(oldSource)-1-s] == newSource[len(newSource)-1-s] {
		s++
	}
	return p, len(newSource) - s
}

func crsRanges(t *testing.T, lang *gotreesitter.Language, oldSource, newSource []byte) []gotreesitter.Range {
	t.Helper()
	base := New()
	defer base.Close()
	if err := base.Put("f", Document{Language: lang, Source: oldSource}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := child.Put("f", Document{Language: lang, Source: newSource}); err != nil {
		t.Fatalf("child Put: %v", err)
	}
	ranges, err := child.ChangedRanges("f")
	if err != nil {
		t.Fatalf("ChangedRanges: %v", err)
	}
	return ranges
}

// TestChangedRangesSoundReviewerInputs covers the reviewer's ten
// inputs: seven edits inside hidden tokens (finding 1: Rust line
// and block comments, a Python string with an escape, a Python
// docstring, a YAML block scalar, a TOML multi-line string and
// Markdown text) and three edits whose changed visible token lies
// just past the hunk window (finding 3: a C #error argument, an
// Elixir heredoc interpolation and a JavaScript template literal).
// For the hidden-token cases the token is the changed span in the
// new text; for the window cases it is the named new token's text
// searched from the given offset. Every changed byte and the token
// must lie inside a returned range. All cases returned nil or too
// little before the widening fix.
func TestChangedRangesSoundReviewerInputs(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	cases := []struct {
		name      string
		lang      *gotreesitter.Language
		oldSource string
		newSource string
		tokenText string // text of the named new token; empty = changed span
		tokenFrom int    // search start for tokenText in the new text
	}{
		{"rust line comment", grammars.RustLanguage(), "// hello world\nfn f() {}\n", "// hellx world\nfn f() {}\n", "", 0},
		{"rust block comment", grammars.RustLanguage(), "/* hello */\nfn f() {}\n", "/* hellx */\nfn f() {}\n", "", 0},
		{"python string with escape", grammars.PythonLanguage(), "x = 'a\\nbc'\n", "x = 'a\\nbz'\n", "", 0},
		{"python docstring", grammars.PythonLanguage(), "def f():\n    \"\"\"Line one.\\n\n    Returns the value.\"\"\"\n", "def f():\n    \"\"\"Line one.\\n\n    Returns a value.\"\"\"\n", "", 0},
		{"yaml block scalar", grammars.YamlLanguage(), "a: |\n  one\n  two\n", "a: |\n  one\n  twx\n", "", 0},
		{"toml multiline string", grammars.TomlLanguage(), "a = \"\"\"x\ny\"\"\"\n", "a = \"\"\"x\nz\"\"\"\n", "", 0},
		{"markdown text", grammars.MarkdownLanguage(), "# T\n\nSome *emphasis* and `code`.\n", "# T\n\nSxme *emphasis* and `code`.\n", "", 0},
		{"c preproc_arg", grammars.CLanguage(), "#if X\n#  error \"no\"\n#endif\n", "#if X\n#  erroro\"\n#endif\n", "\"", 9},
		{"elixir heredoc interpolation", grammars.ElixirLanguage(), "defmodule M do\n  @doc \"\"\"\n  heredocx}\n  \"\"\"\n  def f, do: 1\nend\n", "defmodule M do\n  @doc \"\"\"\n  heredoc #{x}\n  \"\"\"\n  def f, do: 1\nend\n", "\n  ", 40},
		{"javascript template literal", grammars.JavascriptLanguage(), "const a = `x$`{b + 1}`;\n", "const a = `x${b + 1}`;\n", "x", 10},
	}
	for _, c := range cases {
		if time.Now().After(deadline) {
			t.Fatalf("deadline exceeded before case %q", c.name)
		}
		c := c
		t.Run(c.name, func(t *testing.T) {
			if c.lang == nil {
				t.Fatalf("%s grammar is not available", c.name)
			}
			oldSource := []byte(c.oldSource)
			newSource := []byte(c.newSource)
			if bytes.Equal(oldSource, newSource) {
				t.Fatalf("test setup: old and new are equal")
			}
			ranges := crsRanges(t, c.lang, oldSource, newSource)
			crsAssertRangesWellFormed(t, ranges, newSource)
			hunks, gaveUp := spanEditsChecked(oldSource, newSource)
			if gaveUp || len(hunks) == 0 {
				t.Fatalf("test setup: spanEdits gave up (%v) or no hunks (%v)", gaveUp, hunks)
			}
			crsAssertHunksCovered(t, ranges, hunks)

			var lo, hi int
			if c.tokenText != "" {
				idx := bytes.Index(newSource[c.tokenFrom:], []byte(c.tokenText))
				if idx < 0 {
					t.Fatalf("test setup: token %q not found in new source from %d: %q", c.tokenText, c.tokenFrom, newSource)
				}
				lo = c.tokenFrom + idx
				hi = lo + len(c.tokenText)
			} else {
				lo, hi = crsChangedSpan(oldSource, newSource)
			}
			covered := false
			for _, r := range ranges {
				if int(r.StartByte) <= lo && hi <= int(r.EndByte) {
					covered = true
					break
				}
			}
			if !covered {
				t.Fatalf("%s: token span [%d,%d) %q not covered by ChangedRanges %v", c.name, lo, hi, newSource[lo:hi], ranges)
			}
		})
	}
}

// crsMutateOneLine returns src with one random line mutated by one
// small edit (replace, insert or delete within that line).
func crsMutateOneLine(rng *rand.Rand, src string) []byte {
	lines := strings.Split(strings.TrimSuffix(src, "\n"), "\n")
	idx := rng.Intn(len(lines))
	line := []byte(lines[idx])
	letters := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_"
	pick := func() byte { return letters[rng.Intn(len(letters))] }
	switch rng.Intn(6) {
	case 0: // replace a byte
		if len(line) > 0 {
			pos := rng.Intn(len(line))
			repl := pick()
			if repl == line[pos] {
				repl = 'x'
				if line[pos] == 'x' {
					repl = 'y'
				}
			}
			line[pos] = repl
		}
	case 1: // insert a letter
		pos := rng.Intn(len(line) + 1)
		line = append(line, 0)
		copy(line[pos+1:], line[pos:])
		line[pos] = pick()
	case 2: // delete a byte
		if len(line) > 1 {
			pos := rng.Intn(len(line))
			line = append(line[:pos], line[pos+1:]...)
		}
	case 3: // replace a short span
		if len(line) > 0 {
			pos := rng.Intn(len(line))
			end := pos + 1 + rng.Intn(3)
			if end > len(line) {
				end = len(line)
			}
			var repl []byte
			for i := 0; i < 1+rng.Intn(3); i++ {
				repl = append(repl, pick())
			}
			out := make([]byte, 0, len(line)-(end-pos)+len(repl))
			out = append(out, line[:pos]...)
			out = append(out, repl...)
			out = append(out, line[end:]...)
			line = out
		}
	case 4: // insert a space
		pos := rng.Intn(len(line) + 1)
		line = append(line, 0)
		copy(line[pos+1:], line[pos:])
		line[pos] = ' '
	default: // replace a byte with a space or insert a letter at the ends
		if len(line) == 0 {
			line = []byte{pick()}
		} else if rng.Intn(2) == 0 {
			line[rng.Intn(len(line))] = ' '
		} else {
			line = append([]byte{pick()}, line...)
		}
	}
	lines[idx] = string(line)
	return []byte(strings.Join(lines, "\n") + "\n")
}

// TestChangedRangesSoundRandomSingleLineEdits is a property test
// over seven languages: for a few hundred deterministic random
// single-line edits per language, every byte position where the
// new text differs from the old (by the package's own hunks) lies
// inside a returned range or at a zero-width range, and the ranges
// are sorted, non-overlapping, inside the text and carry matching
// points. Nil is only acceptable for equal bytes.
func TestChangedRangesSoundRandomSingleLineEdits(t *testing.T) {
	deadline := time.Now().Add(120 * time.Second)
	cases := []struct {
		name string
		lang *gotreesitter.Language
		src  string
	}{
		{"go", grammars.GoLanguage(), "package p\n\n// greeting\nfunc hello(name string) string {\n\tif name == \"\" {\n\t\treturn \"hello\"\n\t}\n\treturn \"hello \" + name\n}\n\nvar answer = 42\n"},
		{"python", grammars.PythonLanguage(), "# greeting\n\ndef hello(name):\n    \"\"\"Say hello.\"\"\"\n    if name == \"\":\n        return 'hello'\n    return \"hello \" + name + '\\n!'\n\nx = 'a\\nbc'\n"},
		{"javascript", grammars.JavascriptLanguage(), "// greeting\nfunction hello(name) {\n  if (name === '') {\n    return `hello`;\n  }\n  return \"hello \" + name + '!';\n}\n\nconst value = 42;\n"},
		{"rust", grammars.RustLanguage(), "// greeting\nfn hello(name: &str) -> String {\n    if name.is_empty() {\n        return \"hello\".to_string();\n    }\n    format!(\"hello {name}\")\n}\n"},
		{"yaml", grammars.YamlLanguage(), "# greeting\nname: world\nitems:\n  - one\n  - two\nblock: |\n  hello\n  world\nquoted: \"hi there\"\n"},
		{"toml", grammars.TomlLanguage(), "# greeting\nname = \"world\"\ncount = 42\ntext = \"\"\"hello\nworld\"\"\"\n[owner]\nname = \"toml\"\n"},
		{"markdown", grammars.MarkdownLanguage(), "# Title\n\nSome *emphasis* and `code` here.\n\n- one\n- two\n\nParagraph with a [link](https://example.com) inside.\n"},
	}
	const editsPerLanguage = 300
	for ci, c := range cases {
		if c.lang == nil {
			t.Fatalf("%s grammar is not available", c.name)
		}
		oldSource := []byte(c.src)
		rng := rand.New(rand.NewSource(int64(20261213 + ci)))
		base := New()
		if err := base.Put("f", Document{Language: c.lang, Source: oldSource}); err != nil {
			t.Fatalf("%s: base Put: %v", c.name, err)
		}
		completed := 0
		for iter := 0; completed < editsPerLanguage && iter < 10*editsPerLanguage; iter++ {
			if time.Now().After(deadline) {
				base.Close()
				t.Fatalf("%s: deadline exceeded after %d edits", c.name, completed)
			}
			newSource := crsMutateOneLine(rng, c.src)
			if bytes.Equal(oldSource, newSource) {
				continue
			}
			child, err := base.Fork()
			if err != nil {
				base.Close()
				t.Fatalf("%s iter %d: Fork: %v", c.name, iter, err)
			}
			if err := child.Put("f", Document{Language: c.lang, Source: newSource}); err != nil {
				child.Close()
				base.Close()
				t.Fatalf("%s iter %d: Put: %v", c.name, iter, err)
			}
			ranges, err := child.ChangedRanges("f")
			child.Close()
			if err != nil {
				base.Close()
				t.Fatalf("%s iter %d: ChangedRanges: %v (new source:\n%s)", c.name, iter, err, newSource)
			}
			if ranges == nil {
				base.Close()
				t.Fatalf("%s iter %d: ChangedRanges is nil for changed bytes (new source:\n%s)", c.name, iter, newSource)
			}
			crsAssertRangesWellFormed(t, ranges, newSource)
			hunks, gaveUp := spanEditsChecked(oldSource, newSource)
			if gaveUp {
				if len(ranges) != 1 || ranges[0].StartByte != 0 || ranges[0].EndByte != uint32(len(newSource)) {
					base.Close()
					t.Fatalf("%s iter %d: line diff gave up, want whole document, got %v", c.name, iter, ranges)
				}
			} else {
				crsAssertHunksCovered(t, ranges, hunks)
			}
			completed++
		}
		base.Close()
		if completed < editsPerLanguage {
			t.Fatalf("%s: only %d random edits completed, want %d", c.name, completed, editsPerLanguage)
		}
		t.Logf("%s: %d random single-line edits covered", c.name, completed)
	}
}

// TestChangedRangesSoundErrorViewNotWholeDocument checks that a
// view whose tree has a syntax error gets real ranges, not the
// whole document, when one line changed in a 200-line file.
func TestChangedRangesSoundErrorViewNotWholeDocument(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	lang := grammars.GoLanguage()
	if lang == nil {
		t.Fatal("Go grammar is not available")
	}
	var b strings.Builder
	b.WriteString("package p\n")
	for i := 0; i < 198; i++ {
		fmt.Fprintf(&b, "var v%d = %d\n", i, i)
	}
	b.WriteString("var last = 1\n") // 200 lines in all
	oldSource := []byte(b.String())
	newSource := bytes.Replace(oldSource, []byte("var v99 = 99\n"), []byte("var v99 = = 99\n"), 1)
	if bytes.Equal(oldSource, newSource) {
		t.Fatalf("test setup: error edit did not change the source")
	}
	if lines := strings.Count(string(newSource), "\n"); lines != 200 {
		t.Fatalf("test setup: want a 200-line file, got %d lines", lines)
	}

	base := New()
	defer base.Close()
	if err := base.Put("f.go", Document{Language: lang, Source: oldSource}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := child.Put("f.go", Document{Language: lang, Source: newSource}); err != nil {
		t.Fatalf("child Put: %v", err)
	}
	if time.Now().After(deadline) {
		t.Fatalf("deadline exceeded before Tree")
	}
	tree, err := child.Tree("f.go")
	if err != nil {
		t.Fatalf("child Tree: %v", err)
	}
	if tree == nil || tree.RootNode() == nil || !tree.RootNode().HasError() {
		t.Fatalf("test setup: view tree has no syntax error")
	}
	if time.Now().After(deadline) {
		t.Fatalf("deadline exceeded before ChangedRanges")
	}
	ranges, err := child.ChangedRanges("f.go")
	if err != nil {
		t.Fatalf("ChangedRanges: %v", err)
	}
	crsAssertRangesWellFormed(t, ranges, newSource)
	if len(ranges) == 0 {
		t.Fatalf("error view ChangedRanges is empty, want real ranges")
	}
	if len(ranges) == 1 && ranges[0].StartByte == 0 && ranges[0].EndByte == uint32(len(newSource)) {
		t.Fatalf("error view ChangedRanges = whole document %v, want real ranges for one changed line", ranges)
	}
	covered := uint32(0)
	for _, r := range ranges {
		covered += r.EndByte - r.StartByte
	}
	if covered >= uint32(len(newSource)) {
		t.Fatalf("error view ChangedRanges = %v covers the whole document, want ranges for one changed line in %d bytes", ranges, len(newSource))
	}
	hunks, gaveUp := spanEditsChecked(oldSource, newSource)
	if gaveUp {
		t.Fatalf("test setup: line diff gave up for a one-line edit")
	}
	crsAssertHunksCovered(t, ranges, hunks)
}

// TestChangedRangesSoundLineDiffGaveUpWholeDocument checks the one
// case where a comparable ancestor still yields the whole document:
// every line changed, so the line diff exceeds its distance cap
// and gives up.
func TestChangedRangesSoundLineDiffGaveUpWholeDocument(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	lang := grammars.GoLanguage()
	if lang == nil {
		t.Fatal("Go grammar is not available")
	}
	var oldB, newB strings.Builder
	oldB.WriteString("package p\n")
	newB.WriteString("package p\n")
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&oldB, "var v%d = %d\n", i, i)
		fmt.Fprintf(&newB, "var v%d = %d\n", i, i+1000)
	}
	oldSource := []byte(oldB.String())
	newSource := []byte(newB.String())
	if _, gaveUp := spanEditsChecked(oldSource, newSource); !gaveUp {
		t.Fatalf("test setup: line diff did not give up for a 300-line rewrite")
	}
	if time.Now().After(deadline) {
		t.Fatalf("deadline exceeded before ChangedRanges")
	}
	ranges := crsRanges(t, lang, oldSource, newSource)
	crsAssertRangesWellFormed(t, ranges, newSource)
	if len(ranges) != 1 || ranges[0].StartByte != 0 || ranges[0].EndByte != uint32(len(newSource)) {
		t.Fatalf("gave-up ChangedRanges = %v, want the whole document [0,%d)", ranges, len(newSource))
	}
}
