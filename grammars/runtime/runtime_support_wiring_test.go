package grammarruntime

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRuntimeSupportWiring enforces two invariants on grammars/runtime:
//  1. No per-grammar func init() exists in non-test files (only package-level
//     configuration in embedded_loader.go and language_compact.go is allowed).
//  2. Every unexported per-grammar func register<Name><Table>() defined in
//     grammars/runtime is called from a support_<name>.go file, so cmd/ts2go
//     sidecars can never be silently left unwired.
func TestRuntimeSupportWiring(t *testing.T) {
	allowedInitFiles := map[string]bool{
		"embedded_loader.go":  true,
		"language_compact.go": true,
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}

	fset := token.NewFileSet()
	definedHelpers := map[string]string{} // func name -> defining file
	calledInSupport := map[string]bool{}  // func name -> called from support_*.go

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		isSupport := strings.HasPrefix(name, "support_")
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			fnName := fn.Name.Name
			if fnName == "init" && !allowedInitFiles[name] {
				t.Errorf("%s defines func init(); per-grammar runtime support must register via Register<Name>Support()", name)
			}
			if !isSupport && isPerGrammarRegisterHelper(fnName) {
				definedHelpers[fnName] = name
			}
			if isSupport && fn.Body != nil {
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					if id, ok := call.Fun.(*ast.Ident); ok {
						calledInSupport[id.Name] = true
					}
					return true
				})
			}
		}
	}

	if len(definedHelpers) == 0 {
		t.Fatal("found no per-grammar register<Name><Table> helpers; test filter may be stale")
	}
	for fnName, defFile := range definedHelpers {
		if !calledInSupport[fnName] {
			t.Errorf("%s defines %s(), which is not called from any support_*.go file", filepath.Clean(defFile), fnName)
		}
	}
}

func isPerGrammarRegisterHelper(name string) bool {
	if !strings.HasPrefix(name, "register") || len(name) <= len("register") {
		return false
	}
	for _, suffix := range []string{"Scanner", "ScannerSpec", "ScanMode", "LexExact", "ExternalLexStates", "ReservedWords"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}
