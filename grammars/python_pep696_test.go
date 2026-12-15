package grammars

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func TestPythonPEP696TypeParameterDefaults(t *testing.T) {
	lang := PythonLanguage()
	parser := gotreesitter.NewParser(lang)

	validCases := []struct {
		name         string
		src          string
		wantDefaults int
	}{
		{
			name:         "function_default",
			src:          "def f[T = int](x: T) -> T:\n    return x\n",
			wantDefaults: 1,
		},
		{
			name:         "function_bound_and_default",
			src:          "def f[T: Hashable = str, U = int](x: T) -> U:\n    return 0\n",
			wantDefaults: 2,
		},
		{
			name:         "class_mixed_params_and_defaults",
			src:          "class Box[T, U: Base = Sub, *Ts = *tuple[int, str], **P = [int, bool]]:\n    pass\n",
			wantDefaults: 3,
		},
		{
			name:         "type_alias_default",
			src:          "type Alias[T = int] = list[T]\n",
			wantDefaults: 1,
		},
		{
			name:         "type_alias_tuple_bound_and_trailing_comma",
			src:          "type MappingAlias[K: (str, bytes) = str,] = dict[K, int]\n",
			wantDefaults: 1,
		},
		{
			name:         "type_alias_non_generic_preserved",
			src:          "type Plain = int | str\n",
			wantDefaults: 0,
		},
		{
			name:         "async_function_paramspec_default",
			src:          "async def run[**P = ...]() -> None:\n    pass\n",
			wantDefaults: 1,
		},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := parser.ParseStrict([]byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root.HasErrorOrMissing() || tree.ParseStoppedEarly() || int(root.EndByte()) != len(tc.src) {
				t.Fatalf("expected clean full-span parse for %q, got %s", tc.src, root.SExpr(lang))
			}
			gotDefaults := countNodesOfType(root, lang, "default_type_parameter")
			if gotDefaults != tc.wantDefaults {
				t.Fatalf("default_type_parameter count = %d, want %d; tree=%s", gotDefaults, tc.wantDefaults, root.SExpr(lang))
			}
		})
	}

	t.Run("subscript_assignment_still_rejected", func(t *testing.T) {
		src := []byte("x[T = 1]\n")
		tree, err := parser.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if !tree.RootNode().HasError() {
			t.Fatalf("expected syntax error for %q, got %s", src, tree.RootNode().SExpr(lang))
		}
	})
}

func countNodesOfType(n *gotreesitter.Node, lang *gotreesitter.Language, want string) int {
	if n == nil {
		return 0
	}
	total := 0
	if n.Type(lang) == want {
		total++
	}
	for i := 0; i < n.ChildCount(); i++ {
		total += countNodesOfType(n.Child(i), lang, want)
	}
	return total
}
