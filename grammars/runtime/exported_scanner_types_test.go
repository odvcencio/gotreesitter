package grammarruntime

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

// TestOnlyNeededScannerTypesAreExported keeps new scanner types out of the
// public API, which v1 promises to keep. A caller gets a scanner from
// LookupExternalScanner or from the language.
func TestOnlyNeededScannerTypesAreExported(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var exported []string
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f.Name(), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				if name := spec.(*ast.TypeSpec).Name.Name; ast.IsExported(name) && strings.HasSuffix(name, "ExternalScanner") {
					exported = append(exported, name)
				}
			}
		}
	}
	slices.Sort(exported)
	// Code outside this module uses the first, third and fourth. A Go grammar
	// from grammargen.GoGrammar needs the second.
	want := []string{"CppExternalScanner", "GoExternalScanner", "MarkdownExternalScanner", "PythonExternalScanner"}
	if !slices.Equal(exported, want) {
		t.Fatalf("exported scanner types: %d, want %d\n got %v\nwant %v", len(exported), len(want), exported, want)
	}
}
