package grammars_test

import (
	"bytes"
	"fmt"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestIssue454IncrementalMatchesFresh replaces, inserts and deletes one byte near the
// top of a larger file: the reparse must give the tree of a fresh parse. The C and C++
// sources have a string with an escape sequence in every function, the shape that once
// went wrong (issue #454).
func TestIssue454IncrementalMatchesFresh(t *testing.T) {
	for name, source := range map[string]func(int) []byte{
		"c": genIssue454SourceC, "cpp": genIssue454SourceCpp, "java": genIssue454SourceJava, "authzed": genIssue454SourceAuthzed,
	} {
		entry := grammars.DetectLanguageByName(name)
		if entry == nil || entry.Language() == nil {
			continue // not in this build
		}
		src := source(24 * 1024)
		at := bytes.Index(src, []byte("x0"))
		for kind, edited := range map[string][]byte{
			"replace": bytes.Join([][]byte{src[:at], {src[at] + 1}, src[at+1:]}, nil),
			"insert":  bytes.Join([][]byte{src[:at], {src[at]}, src[at:]}, nil),
			"delete":  bytes.Join([][]byte{src[:at], src[at+1:]}, nil),
		} {
			t.Run(name+"/"+kind, func(t *testing.T) { requireIncrementalMatchesFresh(t, entry.Language(), src, edited) })
		}
	}
}

// requireIncrementalMatchesFresh parses the first text, moves its tree through every next
// one with one edit per text, reparses and compares with a fresh parse of the last text.
func requireIncrementalMatchesFresh(t *testing.T, lang *gotreesitter.Language, first []byte, next ...[]byte) {
	t.Helper()
	tree, err := gotreesitter.NewParser(lang).Parse(first)
	if err != nil {
		t.Fatal(err)
	}
	last := first
	for _, text := range next {
		tree.Edit(spliceTestEdit(last, text))
		last = text
	}
	incremental, err := gotreesitter.NewParser(lang).ParseIncremental(last, tree)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := gotreesitter.NewParser(lang).Parse(last)
	if err != nil {
		t.Fatal(err)
	}
	if diff := spliceTreeDiff(incremental.RootNode(), fresh.RootNode(), lang, ""); diff != "" {
		t.Fatalf("the reparse differs from a fresh parse at %s\nincremental: %.2000s\nfresh:       %.2000s",
			diff, incremental.RootNode().SExpr(lang), fresh.RootNode().SExpr(lang))
	}
}

func genIssue454SourceC(n int) []byte {
	var b bytes.Buffer
	b.WriteString("#include <stdio.h>\n\n")
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "int f%d(int a, int b) {\n    int x0 = a + b;\n    printf(\"f%d %%d\\n\", x0);\n    return x0;\n}\n\n", i, i)
	}
	return b.Bytes()
}

func genIssue454SourceCpp(n int) []byte {
	var b bytes.Buffer
	b.WriteString("#include <cstdio>\n\n")
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "int f%d(int a, int b) {\n    int x0 = a + b;\n    printf(\"f%d %%d\\n\", x0);\n    return x0;\n}\n\n", i, i)
	}
	return b.Bytes()
}

func genIssue454SourceJava(n int) []byte {
	var b bytes.Buffer
	b.WriteString("public class Sample {\n")
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "    static int f%d(int a, int b) {\n        int x0 = a + b;\n        System.out.printf(\"f%d %%d\\n\", x0);\n        return x0;\n    }\n\n", i, i)
	}
	b.WriteString("}\n")
	return b.Bytes()
}

func genIssue454SourceAuthzed(n int) []byte {
	var b bytes.Buffer
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "definition f%d {\n\trelation x0: person\n\tpermission x0s = x0\n}\n\n", i)
	}
	return b.Bytes()
}
