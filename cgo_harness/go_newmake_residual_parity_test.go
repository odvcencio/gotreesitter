//go:build cgo && treesitter_c_parity

package cgoharness

// Targeted C-oracle parity check for the Go new()/make() leading-argument
// residual (qualified_type and pointer_type forms). Each fixture is parsed by
// the pinned C reference and by gotreesitter; the full trees (kind, byte span,
// named flag, missing/extra, field name) must match node for node. The fixtures
// also include the Go 1.26 expression forms such as `new(42)` and
// `new(a.b.C)` and the error-recovery form `new(x +)`.
//
// Run from the repository root (the parity image has the pinned generator):
//
//	bash cgo_harness/docker/run_parity_in_docker.sh -- "cd /workspace/cgo_harness && go test . -tags 'cgo treesitter_c_parity' -run '^TestGoNewMakeResidualParity$' -count=1 -v"
//
// A host run goes from cgo_harness/ with GTS_PARITY_ALLOW_HOST=1 (see
// TestMain in testmain_cgo_test.go). It needs tree-sitter 0.27.1 at
// /opt/tree-sitter-cli/0.27.1/bin or on PATH, because the Go oracle's
// parser is regenerated from the patched grammar.js, and it clones the
// pinned tree-sitter-go unless GTS_PARITY_REPO_ROOT names a local copy.

import (
	"fmt"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func nmCSExpr(n *sitter.Node, src []byte, b *strings.Builder, depth int, field string) {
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
		nmCSExpr(n.Child(uint(i)), src, b, depth+1, fn)
	}
}

func nmGoSExpr(n *gts.Node, lang *gts.Language, src []byte, b *strings.Builder, depth int, field string) {
	b.WriteString(strings.Repeat("  ", depth))
	if field != "" {
		b.WriteString(field)
		b.WriteString(": ")
	}
	fmt.Fprintf(b, "%s [%d:%d] named=%v missing=%v extra=%v",
		n.Type(lang), n.StartByte(), n.EndByte(), n.IsNamed(), n.IsMissing(), n.IsExtra())
	if n.ChildCount() == 0 {
		fmt.Fprintf(b, " %q", string(src[n.StartByte():n.EndByte()]))
	}
	b.WriteByte('\n')
	for i := 0; i < n.ChildCount(); i++ {
		fn := n.FieldNameForChild(i, lang)
		nmGoSExpr(n.Child(i), lang, src, b, depth+1, fn)
	}
}

func TestGoNewMakeResidualParity(t *testing.T) {
	cLang := loadCanonicalGoCLanguage(t)
	goLang := grammars.GoLanguage()

	forms := []string{
		// Newly fixed residual forms.
		"new(pkg.Type)",
		"new(*T)",
		"new(*pkg.Type)",
		"new(**T)",
		"new(a.b)",
		"new((T))",
		"new((pkg.Type))",
		"new((*T))",
		"make(pkg.Type, 0)",
		"make(*T, 0)",
		// Already-correct forms (regression controls).
		"new(T)",
		"new([]T)",
		"new(*[]T)",
		"new([]*T)",
		"new(*map[K]V)",
		"make([]pkg.Type, 0)",
		"new(map[K]V)",
		"new(chan T)",
		"new(*chan T)",
		"new(struct{})",
		"new(pkg.Type[int])",
		// Go 1.26 expressions and a missing operand for error recovery.
		"new(a.b.C)",
		"new(&T)",
		"new(42)",
		"new(x + 1)",
		"new(f())",
		"new(S{X: 1})",
		"new(x +)",
		// Composite-literal disambiguation guards.
		"Pattern{}",
		"&Pattern{}",
		"[]T{{X: 1}}",
		"map[K]V{k: v}",
	}

	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatalf("set C language: %v", err)
	}
	goParser := gts.NewParser(goLang)
	for _, form := range forms {
		t.Run(form, func(t *testing.T) {
			src := []byte("package p\n\nfunc f() {\n\t_ = " + form + "\n}\n")

			cTree := cParser.Parse(src, nil)
			defer cTree.Close()
			var cb strings.Builder
			nmCSExpr(cTree.RootNode(), src, &cb, 0, "")

			goTree, err := goParser.Parse(src)
			if err != nil {
				t.Fatalf("go parse: %v", err)
			}
			defer goTree.Release()
			var gb strings.Builder
			nmGoSExpr(goTree.RootNode(), goLang, src, &gb, 0, "")

			if cb.String() != gb.String() {
				t.Fatalf("PARITY MISMATCH for %q\n=== C ORACLE ===\n%s\n=== GOTREESITTER ===\n%s", form, cb.String(), gb.String())
			}
		})
	}
}
