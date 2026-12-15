package query_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

type heritageCase struct {
	src      string
	hasError bool
	want     []gotreesitter.HeritageRef
}

func heritageRef(lang, nodeType, name string, start, end uint32, kind, parent, parentNodeType string, parentStart uint32) gotreesitter.HeritageRef {
	return gotreesitter.HeritageRef{Lang: lang, Kind: kind, Name: name, Parent: parent, NodeType: nodeType,
		StartByte: start, EndByte: end, ParentStartByte: parentStart, ParentEndByte: parentStart + uint32(len(parent)),
		ParentNodeType: parentNodeType}
}

// checkHeritageCases parses each source (syntax errors allowed) and checks
// that ExtractHeritage and FactProgram.ExtractInto both return exactly want.
func checkHeritageCases(t *testing.T, lang *gotreesitter.Language, cases []heritageCase) {
	t.Helper()
	program, err := gotreesitter.NewFactProgram(lang, gotreesitter.FactHeritage)
	if err != nil {
		t.Fatalf("NewFactProgram: %v", err)
	}
	var facts gotreesitter.FactSet
	for _, tc := range cases {
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(tc.src))
		if err != nil || tree == nil || tree.RootNode() == nil {
			t.Fatalf("%q: parse failed: %v", tc.src, err)
		}
		if got := tree.RootNode().HasError(); got != tc.hasError {
			t.Errorf("%q: HasError = %v, want %v", tc.src, got, tc.hasError)
		}
		direct := gotreesitter.ExtractHeritage(tree)
		program.ExtractInto(tree, &facts)
		if !slices.Equal(direct, tc.want) {
			t.Errorf("%q: ExtractHeritage =\n%+v\nwant\n%+v", tc.src, direct, tc.want)
		}
		if !slices.Equal(facts.Heritage, tc.want) {
			t.Errorf("%q: FactProgram heritage =\n%+v\nwant\n%+v", tc.src, facts.Heritage, tc.want)
		}
		for _, r := range direct {
			if r.ParentStartByte > r.ParentEndByte || r.ParentEndByte > uint32(len(tc.src)) || tc.src[r.ParentStartByte:r.ParentEndByte] != r.Parent {
				t.Errorf("%q: parent %q does not match its range %d-%d", tc.src, r.Parent, r.ParentStartByte, r.ParentEndByte)
			}
		}
		tree.Release()
	}
}

// TestJavaHeritageReadsClauseNodes pins that Java parents come from the
// superclass, super_interfaces and extends_interfaces nodes (issue #2102).
func TestJavaHeritageReadsClauseNodes(t *testing.T) {
	java := func(nodeType, name string, start, end uint32, kind, parent string, parentStart uint32) gotreesitter.HeritageRef {
		return heritageRef("java", nodeType, name, start, end, kind, parent, "", parentStart)
	}
	class := "class_declaration"
	type R = []gotreesitter.HeritageRef
	checkHeritageCases(t, grammars.JavaLanguage(), []heritageCase{
		{src: "class BoundsOnly<T extends Bound> {}"},
		{src: "class Both<T extends Bound> extends Real<T> implements Pair<One, Two>, pkg.B {}", want: R{java(class, "Both", 0, 79, "extends", "Real<T>", 36), java(class, "Both", 0, 79, "implements", "Pair<One, Two>", 55), java(class, "Both", 0, 79, "implements", "pkg.B", 71)}},
		{src: "class Comments extends /* note */ pkg.Base {}", want: R{java(class, "Comments", 0, 45, "extends", "pkg.Base", 34)}},
		{src: `@A("extends Fake") class Annotation {}`},
		{src: "class C extends // line note\n    Base {}", want: R{java(class, "C", 0, 40, "extends", "Base", 33)}},
		{src: "class C implements A /* , B */, D {}", want: R{java(class, "C", 0, 36, "implements", "A", 19), java(class, "C", 0, 36, "implements", "D", 32)}},
		{src: "class C extends Base /* implements Fake */ {}", want: R{java(class, "C", 0, 45, "extends", "Base", 16)}},
		{src: "class C /* extends X */ extends Base {}", want: R{java(class, "C", 0, 39, "extends", "Base", 32)}},
		{src: "class C extends Base // don't\n    implements I {}", want: R{java(class, "C", 0, 49, "extends", "Base", 16), java(class, "C", 0, 49, "implements", "I", 45)}},
		{src: "class C extends /* a, b */ Base implements /* c */ I, J {}", want: R{java(class, "C", 0, 58, "extends", "Base", 27), java(class, "C", 0, 58, "implements", "I", 51), java(class, "C", 0, 58, "implements", "J", 54)}},
		{src: "sealed interface S<T> extends Comparable<S<T>>, /* c */ java.io.Serializable permits X {}", want: R{java("interface_declaration", "S", 0, 89, "extends", "Comparable<S<T>>", 30), java("interface_declaration", "S", 0, 89, "extends", "java.io.Serializable", 56)}},
		{src: `@SuppressWarnings({"unchecked", "rawtypes"}) class C extends Base implements I {}`, want: R{java(class, "C", 0, 81, "extends", "Base", 61), java(class, "C", 0, 81, "implements", "I", 77)}},
		{src: `@A("a:b") class C extends Base {}`, want: R{java(class, "C", 0, 33, "extends", "Base", 26)}},
		{src: `@A('{') class C extends Base {}`, want: R{java(class, "C", 0, 31, "extends", "Base", 24)}},
		{src: "class C<T extends Comparable<T>> extends Base<Map<K, V>> implements I<? super T>, J {}", want: R{java(class, "C", 0, 86, "extends", "Base<Map<K, V>>", 41), java(class, "C", 0, 86, "implements", "I<? super T>", 68), java(class, "C", 0, 86, "implements", "J", 82)}},
		{src: "class C extends pkg.Outer<A>.Inner<B> implements java.util.Map.Entry<K, V> {}", want: R{java(class, "C", 0, 77, "extends", "pkg.Outer<A>.Inner<B>", 16), java(class, "C", 0, 77, "implements", "java.util.Map.Entry<K, V>", 49)}},
		{src: "class C extends pkg . Base implements a . b . I {}", want: R{java(class, "C", 0, 50, "extends", "pkg . Base", 16), java(class, "C", 0, 50, "implements", "a . b . I", 38)}},
		{src: `class C extends @Ann("x") Base implements @B I {}`, want: R{java(class, "C", 0, 49, "extends", `@Ann("x") Base`, 16), java(class, "C", 0, 49, "implements", "@B I", 42)}},
		{src: `record R(String s, @A("implements Z") int x) implements Comparable<R>, I {}`, want: R{java("record_declaration", "R", 0, 75, "implements", "Comparable<R>", 56), java("record_declaration", "R", 0, 75, "implements", "I", 71)}},
		{src: "class Outer { class Inner extends Base {} interface J extends K {} }", want: R{java(class, "Inner", 14, 41, "extends", "Base", 34), java("interface_declaration", "J", 42, 66, "extends", "K", 62)}},
		// Empty input; syntax errors: ERROR nodes are skipped, other parents kept.
		{src: ""},
		{src: "class C extends Base implements , I {}", hasError: true, want: R{java(class, "C", 0, 38, "extends", "Base", 16), java(class, "C", 0, 38, "implements", "I", 34)}},
		{src: "class C extends Base<A, implements I {}", hasError: true},
		// A tree with a syntax error: the rows follow the recovered tree, where
		// the grammar reads the keyword as a type name.
		{src: "class C extends implements I {}", hasError: true, want: R{java(class, "C", 0, 31, "extends", "implements", 16)}},
	})
}

// TestJavaHeritagePartialSource pins that a tree wrapped with a shorter
// source neither panics nor reports a parent past the end of that source.
func TestJavaHeritagePartialSource(t *testing.T) {
	lang := grammars.JavaLanguage()
	full := "class Child extends Base implements I, J {}"
	tree, err := gotreesitter.NewParser(lang).Parse([]byte(full))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	program, err := gotreesitter.NewFactProgram(lang, gotreesitter.FactHeritage)
	if err != nil {
		t.Fatal(err)
	}
	cut := strings.Index(full, "implements") + len("implements I")
	want := []gotreesitter.HeritageRef{
		heritageRef("java", "class_declaration", "Child", 0, 43, "extends", "Base", "", 20),
		heritageRef("java", "class_declaration", "Child", 0, 43, "implements", "I", "", 36),
	}
	for _, partial := range [][]byte{[]byte(full)[:cut], []byte(full)[:cut:cut]} {
		//lint:ignore SA1019 the test needs the deprecated wrapper to give a tree a source shorter than its root
		wrapped := gotreesitter.NewTree(tree.RootNode(), partial, lang)
		if got := gotreesitter.ExtractHeritage(wrapped); !slices.Equal(got, want) {
			t.Errorf("ExtractHeritage = %+v, want %+v", got, want)
		}
		if got := program.Extract(wrapped).Heritage; !slices.Equal(got, want) {
			t.Errorf("FactProgram heritage = %+v, want %+v", got, want)
		}
		wrapped.Release()
	}
}

// TestJavaEnumHeritage pins that an enum's implements list is reported
// (issue #2103).
func TestJavaEnumHeritage(t *testing.T) {
	enum := func(name string, start, end uint32, parent string, at uint32) gotreesitter.HeritageRef {
		return heritageRef("java", "enum_declaration", name, start, end, "implements", parent, "", at)
	}
	checkHeritageCases(t, grammars.JavaLanguage(), []heritageCase{
		{src: "enum Mode implements I, api.Tag<String, Integer> { ON }", want: []gotreesitter.HeritageRef{enum("Mode", 0, 55, "I", 21), enum("Mode", 0, 55, "api.Tag<String, Integer>", 24)}},
		{src: "enum Plain { A }"},
		{src: "enum E implements /* c */ I { A; class Inner extends Base {} }", want: []gotreesitter.HeritageRef{enum("E", 0, 62, "I", 26), heritageRef("java", "class_declaration", "Inner", 33, 60, "extends", "Base", "", 53)}},
	})
}

// TestJavaHeritageManyInterfaces pins a list longer than the 16-node child
// buffers of the direct-core route.
func TestJavaHeritageManyInterfaces(t *testing.T) {
	var names []string
	for i := 1; i <= 17; i++ {
		names = append(names, fmt.Sprintf("I%d", i))
	}
	src := "class C implements " + strings.Join(names, ", ") + " {}"
	var want []gotreesitter.HeritageRef
	at := uint32(len("class C implements "))
	for _, n := range names {
		want = append(want, heritageRef("java", "class_declaration", "C", 0, uint32(len(src)), "implements", n, "", at))
		at += uint32(len(n) + len(", "))
	}
	checkHeritageCases(t, grammars.JavaLanguage(), []heritageCase{{src: src, want: want}})
}
