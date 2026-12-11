//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func eofStepCSExpr(n *sitter.Node, src []byte, b *strings.Builder, depth int, field string) {
	b.WriteString(strings.Repeat("  ", depth))
	if field != "" {
		b.WriteString(field)
		b.WriteString(": ")
	}
	fmt.Fprintf(b, "%s [%d:%d] named=%v missing=%v extra=%v",
		n.Kind(), n.StartByte(), n.EndByte(), n.IsNamed(), n.IsMissing(), n.IsExtra())
	if n.ChildCount() == 0 {
		fmt.Fprintf(b, " %q", string(src[n.StartByte():n.EndByte()]))
	}
	b.WriteByte('\n')
	for i := 0; i < int(n.ChildCount()); i++ {
		fn := n.FieldNameForChild(uint32(i))
		eofStepCSExpr(n.Child(uint(i)), src, b, depth+1, fn)
	}
}

func eofStepGoSExpr(n *gts.Node, lang *gts.Language, src []byte, b *strings.Builder, depth int, field string) {
	b.WriteString(strings.Repeat("  ", depth))
	if field != "" {
		b.WriteString(field)
		b.WriteString(": ")
	}
	typ := n.Type(lang)
	if typ == "\\0" || typ == "\x00" {
		typ = ""
	}
	fmt.Fprintf(b, "%s [%d:%d] named=%v missing=%v extra=%v",
		typ, n.StartByte(), n.EndByte(), n.IsNamed(), n.IsMissing(), n.IsExtra())
	if n.ChildCount() == 0 {
		fmt.Fprintf(b, " %q", string(src[n.StartByte():n.EndByte()]))
	}
	b.WriteByte('\n')
	for i := 0; i < n.ChildCount(); i++ {
		fn := n.FieldNameForChild(i, lang)
		eofStepGoSExpr(n.Child(i), lang, src, b, depth+1, fn)
	}
}

// TestGoHTTPEOFStepLockedC locks C's end-of-input step for go and http: the
// faithful builder now always writes the exact EOF edge (including
// ADVANCE_MAP(0, ...) transitions), so the shipped blobs must parse these
// probes exactly as pinned C does on the default route.
func TestGoHTTPEOFStepLockedC(t *testing.T) {
	cases := []struct {
		name   string
		cName  string
		source string
		goLang func() *gts.Language
	}{
		{
			name:   "go",
			cName:  "go",
			source: "package p\nimport \"fmt\"\nvar _ = fmt.P",
			goLang: grammars.GoLanguage,
		},
		{
			name:   "http",
			cName:  "http",
			source: "HTTP/1 ",
			goLang: grammars.HttpLanguage,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cLang, err := COracleLanguage(tc.cName)
			if err != nil {
				t.Fatal(err)
			}
			goLang := tc.goLang()
			src := []byte(tc.source)

			cParser := sitter.NewParser()
			defer cParser.Close()
			if err := cParser.SetLanguage(cLang); err != nil {
				t.Fatalf("set C language: %v", err)
			}
			cTree := cParser.Parse(src, nil)
			if cTree == nil || cTree.RootNode() == nil {
				t.Fatal("C parse returned no root")
			}
			defer cTree.Close()
			var cb strings.Builder
			eofStepCSExpr(cTree.RootNode(), src, &cb, 0, "")

			goTree, err := gts.NewParser(goLang).Parse(src)
			if err != nil {
				t.Fatalf("go parse: %v", err)
			}
			defer goTree.Release()
			var gb strings.Builder
			eofStepGoSExpr(goTree.RootNode(), goLang, src, &gb, 0, "")

			if cb.String() != gb.String() {
				t.Fatalf("PARITY MISMATCH for %s\n=== C ORACLE ===\n%s\n=== GOTREESITTER ===\n%s", tc.name, cb.String(), gb.String())
			}
		})
	}
}
