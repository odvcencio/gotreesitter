package ccore

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestTinyGoSchedulerNoneNoGoroutines proves that no file compiled under the
// tinygo build tag starts a goroutine or arms a stdlib timer/ticker (which
// spawns a goroutine under TinyGo), so downstream consumers building with
// -scheduler=none compile cleanly.
func TestTinyGoSchedulerNoneNoGoroutines(t *testing.T) {
	ctx := build.Default
	ctx.BuildTags = append([]string(nil), ctx.BuildTags...)
	ctx.BuildTags = append(ctx.BuildTags, "tinygo")

	pkg, err := ctx.ImportDir(".", 0)
	if err != nil {
		t.Fatalf("import internal/ccore under tinygo tag: %v", err)
	}
	if len(pkg.GoFiles) == 0 {
		t.Fatal("expected non-empty GoFiles under tinygo build tag")
	}

	fset := token.NewFileSet()
	checked := 0
	for _, name := range pkg.GoFiles {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		checked++
		ast.Inspect(f, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.GoStmt:
				pos := fset.Position(node.Pos())
				t.Errorf("%s:%d: goroutine start forbidden under tinygo build tag (-scheduler=none)", pos.Filename, pos.Line)
			case *ast.SelectorExpr:
				if id, ok := node.X.(*ast.Ident); ok && id.Name == "time" {
					switch node.Sel.Name {
					case "AfterFunc", "NewTicker", "NewTimer", "After", "Tick":
						pos := fset.Position(node.Pos())
						t.Errorf("%s:%d: time.%s forbidden under tinygo build tag (-scheduler=none)", pos.Filename, pos.Line, node.Sel.Name)
					}
				}
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("checked 0 files")
	}
}
