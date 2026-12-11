package query_test

import (
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestJavaHeritageNestedGenericParents(t *testing.T) {
	src := "class C implements Fn<Map<K,V>>, Other {}\n"
	tree := parseUnderstandingTree(t, "C.java", []byte(src))
	defer tree.Release()

	var parents []string
	for _, r := range gotreesitter.ExtractHeritage(tree) {
		parents = append(parents, r.Parent)
		if s := src[r.ParentStartByte:r.ParentEndByte]; s != r.Parent {
			t.Errorf("parent %q: span text %q != parent (%d-%d)", r.Parent, s, r.ParentStartByte, r.ParentEndByte)
		}
	}
	want := []string{"Fn<Map<K,V>>", "Other"}
	if !slices.Equal(parents, want) {
		t.Fatalf("parents = %#v, want %#v", parents, want)
	}
}

func TestJavaHeritageAnnotationComparisonNotSplit(t *testing.T) {
	src := "interface I extends @A(x = a >= b, y = c) Base, Other {}\n"
	tree := parseUnderstandingTree(t, "I.java", []byte(src))
	defer tree.Release()

	var parents []string
	for _, r := range gotreesitter.ExtractHeritage(tree) {
		parents = append(parents, r.Parent)
		if s := src[r.ParentStartByte:r.ParentEndByte]; s != r.Parent {
			t.Errorf("parent %q: span text %q != parent (%d-%d)", r.Parent, s, r.ParentStartByte, r.ParentEndByte)
		}
	}
	want := []string{"@A(x = a >= b, y = c) Base", "Other"}
	if !slices.Equal(parents, want) {
		t.Fatalf("parents = %#v, want %#v", parents, want)
	}
}

func TestJavaHeritageFormFeedBeforeParent(t *testing.T) {
	src := "class C implements Fn,\fOther {}\n"
	tree := parseUnderstandingTree(t, "C.java", []byte(src))
	defer tree.Release()

	refs := gotreesitter.ExtractHeritage(tree)
	if len(refs) != 2 {
		t.Fatalf("heritage refs = %#v, want 2", refs)
	}
	for _, r := range refs {
		if s := src[r.ParentStartByte:r.ParentEndByte]; s != r.Parent {
			t.Errorf("parent %q: span text %q != parent (%d-%d)", r.Parent, s, r.ParentStartByte, r.ParentEndByte)
		}
	}
	if refs[1].Parent != "Other" {
		t.Fatalf("second parent = %q, want %q", refs[1].Parent, "Other")
	}
}

func TestPythonFromImportWildcardWithoutSpace(t *testing.T) {
	entry := grammars.DetectLanguage("a.py")
	if entry == nil {
		t.Fatal("DetectLanguage(a.py) returned nil")
	}
	lang := entry.Language()
	res := gotreesitter.ExtractImportsFromSourceWithReport(lang, []byte("from pkg import*\n"))
	if len(res.Imports) != 1 {
		t.Fatalf("imports = %#v, want one wildcard ref", res.Imports)
	}
	r := res.Imports[0]
	if !r.Wildcard || r.Path != "pkg" || r.From != "pkg" {
		t.Errorf("got %+v, want wildcard ref for pkg", r)
	}
}

func TestJavaImportWildcardWithSpaceBeforeStar(t *testing.T) {
	lang := parseUnderstandingTree(t, "A.java", []byte("class A {}")).Language()
	for _, src := range []string{"import java.util. *;\n", "import java.util .*;\n"} {
		res := gotreesitter.ExtractImportsFromSourceWithReport(lang, []byte(src))
		if len(res.Imports) != 1 {
			t.Fatalf("%q: imports = %#v, want one", src, res.Imports)
		}
		r := res.Imports[0]
		if r.Path != "java.util" || !r.Wildcard {
			t.Errorf("%q: got Path=%q Wildcard=%v, want java.util true", src, r.Path, r.Wildcard)
		}
	}
}

// TestJavaHeritageAnnotationLessThanNotGeneric pins that a '<' inside an
// annotation argument is an operator, not the start of generic arguments, so
// the comma after the annotated parent still splits the list.
func TestJavaHeritageAnnotationLessThanNotGeneric(t *testing.T) {
	src := "interface I extends @A(x = a < b) Base, Other {}\n"
	tree := parseUnderstandingTree(t, "I.java", []byte(src))
	defer tree.Release()

	var parents []string
	for _, r := range gotreesitter.ExtractHeritage(tree) {
		parents = append(parents, r.Parent)
	}
	want := []string{"@A(x = a < b) Base", "Other"}
	if !slices.Equal(parents, want) {
		t.Fatalf("parents = %#v, want %#v", parents, want)
	}
}

// TestJavaHeritageLiteralsAndAnnotationOperators pins that keyword detection,
// list splitting and parent trimming skip literals and ignore '<' and '>'
// inside annotation arguments, and that FactProgram agrees with
// ExtractHeritage.
func TestJavaHeritageLiteralsAndAnnotationOperators(t *testing.T) {
	type parent struct{ kind, parent string }
	for _, tc := range []struct {
		src  string
		want []parent
	}{
		{
			src:  "class C extends @A(1 < 2) Base implements One, Two {}\n",
			want: []parent{{"extends", "@A(1 < 2) Base"}, {"implements", "One"}, {"implements", "Two"}},
		},
		{
			src:  "interface I extends @A(\"[>\") Base, Other {}\n",
			want: []parent{{"extends", "@A(\"[>\") Base"}, {"extends", "Other"}},
		},
		{
			src:  "interface I extends @A('[') Base, Other {}\n",
			want: []parent{{"extends", "@A('[') Base"}, {"extends", "Other"}},
		},
	} {
		tree := parseUnderstandingTree(t, "C.java", []byte(tc.src))
		refs := gotreesitter.ExtractHeritage(tree)
		var got []parent
		for _, r := range refs {
			got = append(got, parent{r.Kind, r.Parent})
			if s := tc.src[r.ParentStartByte:r.ParentEndByte]; s != r.Parent {
				t.Errorf("%q: parent %q: span text %q != parent", tc.src, r.Parent, s)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q: parents = %#v, want %#v", tc.src, got, tc.want)
		}
		program, err := gotreesitter.NewFactProgram(tree.Language(), gotreesitter.FactHeritage)
		if err != nil {
			t.Fatalf("NewFactProgram failed: %v", err)
		}
		if facts := program.Extract(tree); !slices.Equal(facts.Heritage, refs) {
			t.Errorf("%q: FactProgram heritage = %#v, want %#v", tc.src, facts.Heritage, refs)
		}
		tree.Release()
	}
}

// TestJavaImportWildcardSpacingAllRoutes pins that the tree routes and the
// source route agree on wildcard imports with spaces around ".*".
func TestJavaImportWildcardSpacingAllRoutes(t *testing.T) {
	for _, src := range []string{"import java.util. *;\n", "import java.util .*;\n", "import java.util.*;\n"} {
		tree := parseUnderstandingTree(t, "A.java", []byte(src))
		program, err := gotreesitter.NewFactProgram(tree.Language(), gotreesitter.FactImports)
		if err != nil {
			t.Fatalf("NewFactProgram failed: %v", err)
		}
		routes := map[string][]gotreesitter.ImportRef{
			"ExtractImports": gotreesitter.ExtractImports(tree),
			"FactProgram":    program.Extract(tree).Imports,
			"source":         gotreesitter.ExtractImportsFromSourceWithReport(tree.Language(), []byte(src)).Imports,
		}
		for name, refs := range routes {
			if len(refs) != 1 {
				t.Errorf("%q %s: imports = %#v, want one", src, name, refs)
				continue
			}
			if r := refs[0]; r.Path != "java.util" || !r.Wildcard {
				t.Errorf("%q %s: got Path=%q Wildcard=%v, want java.util true", src, name, r.Path, r.Wildcard)
			}
		}
		tree.Release()
	}
}
