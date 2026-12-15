//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestPythonPEP696LockedC verifies that Python PEP 696 type parameter defaults
// parse identically between gotreesitter's owned Python grammar and pinned C
// tree-sitter 0.27.1 patched with tree-sitter-python-pep696-type-parameters.patch.
func TestPythonPEP696LockedC(t *testing.T) {
	cLang, err := COracleLanguage("python")
	if err != nil {
		t.Fatal(err)
	}
	goLang := grammars.PythonLanguage()

	cases := []struct {
		name        string
		source      string
		expectClean bool
	}{
		{
			name:        "function_default",
			source:      "def f[T = int](x: T) -> T:\n    return x\n",
			expectClean: true,
		},
		{
			name:        "async_function_paramspec_default",
			source:      "async def g[T: Hashable = str, **P = [int, str]](x: T) -> None:\n    pass\n",
			expectClean: true,
		},
		{
			name:        "class_all_forms",
			source:      "class Box[T, U: Base = Sub, *Ts = *tuple[int, str], **P = ...](Generic[T]):\n    pass\n",
			expectClean: true,
		},
		{
			name:        "type_alias_default",
			source:      "type Alias[T = int, K: (str, bytes) = str,] = dict[K, T]\n",
			expectClean: true,
		},
		{
			name:        "type_alias_non_generic",
			source:      "type Plain = int | str\n",
			expectClean: true,
		},
		{
			name:        "subscript_not_default_type_param",
			source:      "x[T = 1]\n",
			expectClean: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := []byte(tc.source)

			cParser := sitter.NewParser()
			defer cParser.Close()
			if err := cParser.SetLanguage(cLang); err != nil {
				t.Fatal(err)
			}
			cTree := cParser.Parse(source, nil)
			if cTree == nil || cTree.RootNode() == nil {
				t.Fatal("locked C parse returned no root")
			}
			defer cTree.Close()
			cRoot := cTree.RootNode()

			goTree, err := gotreesitter.NewParser(goLang).Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			defer goTree.Release()
			goRoot := goTree.RootNode()
			if goRoot == nil {
				t.Fatal("Go parse returned no root")
			}

			if tc.expectClean {
				if cRoot.HasError() || cRoot.EndByte() != uint(len(source)) {
					t.Fatalf("locked C parse has error: %s", dumpCTree(cRoot, 0))
				}
				if goRoot.HasError() || goRoot.EndByte() != uint32(len(source)) {
					t.Fatalf("Go parse has error: %s", goRoot.SExpr(goLang))
				}
			} else if !cRoot.HasError() || !goRoot.HasError() {
				t.Fatalf("expected error on invalid input %q: cHasError=%v goHasError=%v", tc.source, cRoot.HasError(), goRoot.HasError())
			}

			var mismatches []string
			compareNodes(goRoot, goLang, cRoot, "root", &mismatches)
			if len(mismatches) != 0 {
				t.Fatalf("Go and locked C trees differ:\n%s", strings.Join(mismatches, "\n"))
			}
		})
	}
}
