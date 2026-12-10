package query_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestJavaHeritageSpans(t *testing.T) {
	src := "class FooImpl extends Foo {}\n" +
		"class M implements Map<K, V>, Comparable<M>, java.io.Serializable {}\n" +
		"class G<T extends Bar> extends Base<T> implements A, B {}\n"
	tree := parseUnderstandingTree(t, "A.java", []byte(src))
	defer tree.Release()
	refs := gotreesitter.ExtractHeritage(tree)

	type want struct{ name, kind, parent string }
	wants := []want{
		{"FooImpl", "extends", "Foo"},
		{"M", "implements", "Map<K, V>"},
		{"M", "implements", "Comparable<M>"},
		{"M", "implements", "java.io.Serializable"},
		{"G", "extends", "Base<T>"},
		{"G", "implements", "A"},
		{"G", "implements", "B"},
	}
	var got []want
	for _, r := range refs {
		got = append(got, want{r.Name, r.Kind, r.Parent})
		if s := src[r.ParentStartByte:r.ParentEndByte]; s != r.Parent {
			t.Errorf("%s %s: span text %q != parent %q (%d-%d)", r.Name, r.Kind, s, r.Parent, r.ParentStartByte, r.ParentEndByte)
		}
	}
	if !slices.Equal(got, wants) {
		t.Fatalf("heritage = %#v\nwant %#v", got, wants)
	}

	if at := strings.Index(src, "extends Foo") + len("extends "); refs[0].ParentStartByte != uint32(at) {
		t.Errorf("FooImpl parent starts at %d, want %d", refs[0].ParentStartByte, at)
	}

	program, err := gotreesitter.NewFactProgram(tree.Language(), gotreesitter.FactHeritage)
	if err != nil {
		t.Fatal(err)
	}
	if facts := program.Extract(tree); !slices.Equal(facts.Heritage, refs) {
		t.Fatalf("FactProgram heritage differs:\n%#v\n%#v", facts.Heritage, refs)
	}
}

func TestJavaImportWhitespaceForms(t *testing.T) {
	lang := parseUnderstandingTree(t, "A.java", []byte("class A {}")).Language()
	for _, tc := range []struct {
		src      string
		path     string
		static   bool
		wildcard bool
	}{
		{"import a.b.* ;\n", "a.b", false, true},
		{"import static\tx.Y.z;\n", "x.Y.z", true, false},
		{"import static\nx.Y.*;\n", "x.Y", true, true},
	} {
		res := gotreesitter.ExtractImportsFromSourceWithReport(lang, []byte(tc.src))
		if len(res.Imports) != 1 {
			t.Fatalf("%q: imports = %#v", tc.src, res.Imports)
		}
		r := res.Imports[0]
		if r.Path != tc.path || r.Static != tc.static || r.Wildcard != tc.wildcard {
			t.Errorf("%q: got Path=%q Static=%v Wildcard=%v", tc.src, r.Path, r.Static, r.Wildcard)
		}
	}
}

func TestPythonFromImportCompactForms(t *testing.T) {
	for _, tc := range []struct {
		src, from, name string
		relative        int
	}{
		{"from .import x\n", "", "x", 1},
		{"from pkg import(x)\n", "pkg", "x", 0},
		{"from ..pkg import (x as y)\n", "pkg", "x", 2},
	} {
		tree := parseUnderstandingTree(t, "a.py", []byte(tc.src))
		refs := gotreesitter.ExtractImports(tree)
		tree.Release()
		if len(refs) != 1 || refs[0].From != tc.from || refs[0].Name != tc.name || refs[0].Relative != tc.relative {
			t.Errorf("%q: refs = %#v", tc.src, refs)
		}
	}
}
