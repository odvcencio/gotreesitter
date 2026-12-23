package grammargen

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestZeekLocalDeclarationKeepsInitializerNode(t *testing.T) {
	// Models Zeek's local declaration vs local assignment expression (#1984):
	// init_class uses prec.right(choice("=", "+=", "-=")) (prec 0, right assoc),
	// while expr's local assignment uses prec.right(-1, seq("local", id, "=", expr)).
	g := NewGrammar("zeek_local_initializer")
	g.Define("source_file", Repeat(Sym("stmt")))
	g.Define("stmt", Choice(
		Seq(Str("local"), Sym("id"), Optional(Seq(Str(":"), Sym("type"))), Optional(Sym("initializer")), Str(";")),
		Seq(Sym("expr"), Str(";")),
	))
	g.Define("type", Str("int"))
	g.Define("initializer", Seq(Optional(Sym("init_class")), Sym("expr")))
	g.Define("init_class", PrecRight(0, Choice(Str("="), Str("+="), Str("-="))))
	g.Define("expr", Choice(
		Sym("id"),
		Sym("constant"),
		PrecLeft(19, Seq(Sym("expr"), Str("+"), Sym("expr"))),
		PrecRight(17, Seq(Str("-"), Sym("expr"))),
		Seq(Str("("), Sym("expr"), Str(")")),
		PrecRight(-1, Seq(Str("local"), Sym("id"), Str("="), Sym("expr"))),
	))
	g.Define("constant", Choice(Sym("integer"), Sym("string")))
	g.Define("id", Pat(`[A-Za-z_][A-Za-z_0-9]*`))
	g.Define("integer", Pat(`[0-9]+`))
	g.Define("string", Pat(`"[^"\r\n]*"`))
	g.SetExtras(Pat(`[ \t\r\n]+`))

	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage: %v", err)
	}
	parser := gotreesitter.NewParser(lang)

	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "local_eq_integer",
			src:  "local a = 5;\n",
			want: "(source_file (stmt (id) (initializer (init_class) (expr (constant (integer))))))",
		},
		{
			name: "local_eq_neg_integer",
			src:  "local a = -5;\n",
			want: "(source_file (stmt (id) (initializer (init_class) (expr (expr (constant (integer)))))))",
		},
		{
			name: "local_eq_string",
			src:  "local a = \"hi\";\n",
			want: "(source_file (stmt (id) (initializer (init_class) (expr (constant (string))))))",
		},
		{
			name: "local_typed_eq_integer",
			src:  "local a: int = 5;\n",
			want: "(source_file (stmt (id) (type) (initializer (init_class) (expr (constant (integer))))))",
		},
		{
			name: "local_plus_eq_integer",
			src:  "local a += 5;\n",
			want: "(source_file (stmt (id) (initializer (init_class) (expr (constant (integer))))))",
		},
		{
			name: "local_eq_id",
			src:  "local a = b;\n",
			want: "(source_file (stmt (id) (initializer (init_class) (expr (id)))))",
		},
		{
			name: "parenthesized_local_expr",
			src:  "(local a = 5);\n",
			want: "(source_file (stmt (expr (expr (id) (expr (constant (integer)))))))",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := parser.Parse([]byte(tc.src))
			if err != nil {
				t.Fatalf("Parse(%q): %v", tc.src, err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root.HasError() {
				t.Fatalf("Parse(%q) returned error tree: %s", tc.src, root.SExpr(lang))
			}
			if got := root.SExpr(lang); got != tc.want {
				t.Fatalf("Parse(%q) = %s, want %s", tc.src, got, tc.want)
			}
		})
	}
}
