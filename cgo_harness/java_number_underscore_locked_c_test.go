//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func jnuCNode(n *sitter.Node, src []byte, b *strings.Builder, depth int) {
	b.WriteString(strings.Repeat("  ", depth))
	fmt.Fprintf(b, "%s [%d:%d] named=%v", n.Kind(), n.StartByte(), n.EndByte(), n.IsNamed())
	if n.ChildCount() == 0 {
		fmt.Fprintf(b, " %q", string(src[n.StartByte():n.EndByte()]))
	}
	b.WriteByte('\n')
	for i := 0; i < int(n.ChildCount()); i++ {
		jnuCNode(n.Child(uint(i)), src, b, depth+1)
	}
}

func jnuGoNode(n *gotreesitter.Node, lang *gotreesitter.Language, src []byte, b *strings.Builder, depth int) {
	b.WriteString(strings.Repeat("  ", depth))
	fmt.Fprintf(b, "%s [%d:%d] named=%v", n.Type(lang), n.StartByte(), n.EndByte(), n.IsNamed())
	if n.ChildCount() == 0 {
		fmt.Fprintf(b, " %q", string(src[n.StartByte():n.EndByte()]))
	}
	b.WriteByte('\n')
	for i := 0; i < n.ChildCount(); i++ {
		jnuGoNode(n.Child(i), lang, src, b, depth+1)
	}
}

// The Java token source is on the default entry parse path:
// grammars/runtime/support_java.go registers NewJavaTokenSourceOrEOF as the
// "java" builtin token-source factory, and entry_parse uses it when present.
// The raw DFA route (NewParser(lang).Parse) is compared too.
func TestJavaNumberUnderscoreLockedC(t *testing.T) {
	lang := grammars.JavaLanguage()
	cLang, err := COracleLanguage("java")
	if err != nil {
		t.Fatal(err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	literals := []string{"0x1_", "0x_1", "0b_1", "0b1_", "0x1_2", "0b1_0", "0_7", "1_", "0x1__2", "0b1__0", "0x1___2", "1__2", "0_1__2"}
	for _, lit := range literals {
		src := []byte("class A { void f() { long x = " + lit + "; } }")
		cTree := cParser.Parse(src, nil)
		if cTree == nil {
			t.Fatalf("%s: C returned no tree", lit)
		}
		var cb strings.Builder
		jnuCNode(cTree.RootNode(), src, &cb, 0)
		t.Logf("lit=%s\nC:\n%s", lit, cb.String())

		// Raw DFA route.
		dfaTree, err := gotreesitter.NewParser(lang).Parse(src)
		if err != nil {
			t.Fatalf("%s: Go DFA parse: %v", lit, err)
		}
		if dfaTree != nil {
			defer dfaTree.Release()
			var gb strings.Builder
			jnuGoNode(dfaTree.RootNode(), lang, src, &gb, 0)
			t.Logf("lit=%s\nGoDFA:\n%s", lit, gb.String())
			if diff := FirstDivergenceDumpV1(dfaTree.RootNode(), lang, cTree.RootNode()); diff != nil {
				t.Errorf("lit=%s Go DFA differs from C: %+v", lit, diff)
			}
		}

		// JavaTokenSource route (the registered default entry route).
		tsTree, err := gotreesitter.NewParser(lang).ParseWithTokenSource(src, grammars.NewJavaTokenSourceOrEOF(src, lang))
		if err != nil {
			t.Fatalf("%s: Go token-source parse: %v", lit, err)
		}
		if tsTree != nil {
			defer tsTree.Release()
			var gb strings.Builder
			jnuGoNode(tsTree.RootNode(), lang, src, &gb, 0)
			t.Logf("lit=%s\nGoTokenSource:\n%s", lit, gb.String())
			if diff := FirstDivergenceDumpV1(tsTree.RootNode(), lang, cTree.RootNode()); diff != nil {
				t.Errorf("lit=%s Go JavaTokenSource differs from C: %+v", lit, diff)
			}
		}
		cTree.Close()
	}
}
