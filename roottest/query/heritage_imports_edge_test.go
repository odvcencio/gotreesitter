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
