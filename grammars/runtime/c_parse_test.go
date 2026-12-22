//go:build !grammar_subset || (grammar_subset_c && grammar_subset_cpp)

package grammarruntime

import (
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// Texts that the hand-written lexer for C and C++, now removed, once got wrong: most
// of them are preprocessor lines. want lists nodes of the tree as "type" or "type text",
// each as often as the tree has it; not lists nodes that it must not have.
func TestCAndCppParseShapes(t *testing.T) {
	const both, onlyC, onlyCpp = "c cpp", "c", "cpp"
	for _, tc := range []struct {
		name, langs, src string
		want, not        []string
	}{
		{"main", onlyC, "int main(void) { return 0; }\n", []string{"function_definition"}, nil},
		{"defines", onlyC, "#define FOO 42\n#define BAR 100\n", []string{"preproc_def", "preproc_def"}, nil},
		{"define and function", onlyC, "#define MAX 255\nint main(void) { return 0; }\n", []string{"preproc_def", "function_definition"}, nil},
		{"define with an expression", onlyC, "#define FOO (1 + 2)\n", []string{"preproc_def"}, nil},
		{"includes", onlyC, "#include \"runtime/parser.h\"\n#include <assert.h>\n#include <stdio.h>\n",
			[]string{"preproc_include", "preproc_include", "preproc_include", "system_lib_string <assert.h>", "system_lib_string <stdio.h>"}, nil},
		{"include and pragma", onlyC, "#include <assert.h>\n#pragma GCC diagnostic push\n", []string{"preproc_include", "preproc_call"}, nil},
		{"macro with parameters", onlyC, "#define LOG(...) fprintf(stderr, __VA_ARGS__)\n", []string{"preproc_function_def"}, nil},
		{"macro on two lines", onlyC, "#define LOG(...) \\\n  fprintf(stderr, __VA_ARGS__)\n", []string{"preproc_function_def"}, nil},
		{"header guard", onlyC, "#ifndef FOO_H\n#define FOO_H\n\nint x;\n\n#endif\n", []string{"preproc_ifdef"}, nil},
		{"pragmas in branches", onlyC, "#ifdef _MSC_VER\n#pragma warning(push)\n#pragma warning(disable : 4101)\n#elif defined(__GNUC__) || defined(__clang__)\n#pragma GCC diagnostic push\n#pragma GCC diagnostic ignored \"-Wunused-variable\"\n#endif\n",
			[]string{"preproc_elif", "preproc_call", "preproc_call", "preproc_call", "preproc_call"}, nil},
		{"fixed-width integers", onlyC, "typedef struct {\n  uint32_t count;\n  int32_t delta;\n} Sample;\n",
			[]string{"primitive_type uint32_t", "primitive_type int32_t"}, []string{"type_identifier uint32_t", "type_identifier int32_t"}},
		{"signed numbers", onlyC, "int f(int a) {\n  switch (a) {\n    case -1:\n      return +2;\n    default:\n      return 0;\n  }\n}\n",
			[]string{"number_literal -1", "number_literal +2"}, []string{"unary_expression"}},
		{"subtraction", onlyC, "int f(int a) {\n  return a - 1;\n}\n", []string{"binary_expression"}, []string{"number_literal -1"}},

		{"embed", both, "#embed \"payload.bin\" limit(4) prefix(0x) suffix(,) if_empty(0)\n", []string{"preproc_call"}, nil},
		{"embed, angle brackets", both, "#embed <payload.bin> limit(16) suffix(,)\n", []string{"preproc_call"}, nil},
		{"embed, other spellings", both, "#embed \"payload.bin\" __limit__(4) __prefix__(0x,) __suffix__(,) __if_empty__(0)\n", []string{"preproc_call"}, nil},
		{"embed, vendor parameters", both, "#embed \"payload.bin\" vendor::x vendor::y(1, 2)\n", []string{"preproc_call"}, nil},
		{"line", both, "#line 42 \"generated.c\"\nint x;\n", []string{"preproc_call"}, nil},

		{"qualified constructors and destructor", onlyCpp, "namespace rules {\nstruct Blank {};\nstruct Rule {\n  Blank blank_;\n  Rule(const Rule &other) : blank_(Blank{}) {}\n  Rule(Rule &&other) noexcept : blank_(Blank{}) {}\n};\nstatic void destroy_value(Rule *rule) {\n  rule->blank_.~Blank();\n}\n}\n",
			[]string{"destructor_name ~Blank"}, nil},
		{"template specialization", onlyCpp, "struct Rule {\n  template <typename T>\n  bool is() const;\n};\ntemplate <>\nbool Rule::is<Blank>() const { return type == BlankType; }\n",
			[]string{"template_function is<Blank>"}, nil},
	} {
		for _, name := range strings.Fields(tc.langs) {
			t.Run(name+"/"+tc.name, func(t *testing.T) { checkCShape(t, name, tc.src, tc.want, tc.not) })
		}
	}
}

// The scope field of a qualified name belongs to the name before "::", not to "::".
func TestCppScopeFieldKeepsOffTheSeparator(t *testing.T) {
	lang := Language("cpp")
	tree, err := gotreesitter.NewParser(lang).Parse([]byte("namespace rules {\nusing std::move;\n}\n"))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	var name *gotreesitter.Node
	gotreesitter.Walk(tree.RootNode(), func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if n.Type(lang) == "qualified_identifier" {
			name = n
			return gotreesitter.WalkStop
		}
		return gotreesitter.WalkContinue
	})
	if name == nil || tree.RootNode().HasError() {
		t.Fatalf("no qualified name, or an error: %s", tree.RootNode().SExpr(lang))
	}
	for i, want := range []string{"scope", "", "name"} {
		if got := name.FieldNameForChild(i, lang); got != want {
			t.Errorf("child %d has the field %q, want %q", i, got, want)
		}
	}
}

func checkCShape(t *testing.T, name, src string, want, not []string) {
	t.Helper()
	lang := Language(name)
	tree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	root := tree.RootNode()
	if root.HasError() {
		t.Fatalf("the tree has an error: %s", root.SExpr(lang))
	}
	var nodes []string
	gotreesitter.Walk(root, func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		nodes = append(nodes, n.Type(lang), n.Type(lang)+" "+n.Text([]byte(src)))
		return gotreesitter.WalkContinue
	})
	count := func(list []string, s string) (n int) {
		for _, x := range list {
			if x == s {
				n++
			}
		}
		return n
	}
	for _, w := range want {
		if got := count(nodes, w); got != count(want, w) {
			t.Errorf("%d nodes %q, want %d: %s", got, w, count(want, w), root.SExpr(lang))
		}
	}
	for _, w := range not {
		if slices.Contains(nodes, w) {
			t.Errorf("a node %q: %s", w, root.SExpr(lang))
		}
	}
}
