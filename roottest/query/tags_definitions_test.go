package query_test

import (
	"slices"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestTagsOfDefinitionsAndCalls lists all tags of a source: what defines a name, what
// calls it, and nothing for the receiver of a call or the mere use of a type.
func TestTagsOfDefinitionsAndCalls(t *testing.T) {
	const fn, method, class, typ, module, call, newOf = "definition.function", "definition.method", "definition.class", "definition.type", "definition.module", "reference.call", "reference.class"
	cFunctions := []string{fn + " f", fn + " g", call + " b", call + " c"}
	const cSource = "struct used *p;\nchar *f(void) { return 0; }\nint g(struct used *q) { a->b(1); return c(); }\n"
	cxx := []string{
		module + " n", typ + " E", class + " V", fn + " V", method + " k", method + " ~V", method + " at", fn + " operator==",
		typ + " I", method + " m", method + " A", method + " ~A", method + " z", newOf + " Q", method + " ptr", method + " operator=",
		fn + " h", call + " t1", call + " t2", call + " t3", call + " t4", call + " t5", call + " t6", call + " t7",
	}
	const cxxSource = "class Used;\nnamespace n {\nenum class E { X };\n" +
		"template<class T> class V { V() {} int k() { return 1; } ~V() {} T& at(int i) { return x; } bool operator==(V o) { return true; } };\n}\n" +
		"using I = int;\nvoid A::m() {}\nA::A() {}\nA::~A() {}\nint n::A::z() { return new Q(); }\nint* A::ptr() { return 0; }\nA& A::operator=(A o) { return *this; }\n" +
		"int& h(class Used u) { return t1<int>(1) + s::t2(2) + s::t3<int>(3) + a.t4<int>(4) + a.t5() + s::r::t6(5) + t7(); }\n"
	javaClass := []string{class + " A", "definition.constructor A", method + " make", call + " run", newOf + " Foo", newOf + " List", "definition.interface I", method + " q", typ + " E"}
	const javaSource = "class A { A() {} Foo make() { obj.run(); return new Foo(new List<String>()); } } interface I { void q(); } enum E { X }\n"
	scripts := []string{
		fn + " f1", fn + " f2", fn + " f3", fn + " f4", fn + " f5", fn + " f6", class + " A", method + " b", method + " c", method + " #d",
		class + " D", newOf + " A", newOf + " N", call + " r", call + " s", call + " #d",
	}
	const scriptSource = "function f1() {}\nconst f2 = () => 1;\nlet f3 = function() {};\nfunction* f4() {}\nx.f5 = function() {};\nconst o = { f6: () => 1, v: 2 };\n" +
		"class A { b() {} c = () => 1; #d() {} v = 3; }\nconst D = class {};\nnew A();\nnew m.N();\nr(1);\nq.s();\nthis.#d();\n"
	const typeSource = "abstract class C { abstract q(): void }\ninterface I { im(): void; p: string }\ntype T = string;\nenum E { X }\nfunction o(a: string): void;\nnamespace N {}\ndeclare module \"mm\" {}\n"
	types := []string{class + " C", method + " q", "definition.interface I", method + " im", typ + " T", typ + " E", fn + " o", module + " N", module + " mm"}

	for _, tc := range []struct {
		languages []string
		source    string
		want      []string
	}{
		{[]string{"python"}, "type V = int\nclass A:\n    def m(self): obj.run(x)\ndef f(): g()\n", []string{typ + " V", class + " A", fn + " m", call + " run", fn + " f", call + " g"}},
		{[]string{"starlark"}, "def f():\n  obj.run(1)\n  g()\n", []string{fn + " f", call + " run", call + " g"}},
		{[]string{"mojo"}, "struct A:\n    fn m(self): pass\ntrait B: pass\ntype C = Int\ndef f(): obj.run(1)\n", []string{"definition.struct A", fn + " m", "definition.interface B", "definition.type C", fn + " f", call + " run"}},
		{[]string{"javascript", "typescript", "tsx"}, scriptSource, scripts},
		{[]string{"typescript", "tsx"}, typeSource, types},
		{[]string{"java", "apex"}, javaSource, javaClass},
		{[]string{"java"}, "@interface N { int v(); } record R(int x) { R {} }\n", []string{"definition.interface N", method + " v", class + " R", "definition.constructor R"}},
		{[]string{"rust"}, "mod q;\ntype T = u8;\nunion U { a: u8 }\nmacro_rules! mm { () => {} }\nstruct S;\ntrait R { fn g(); }\nfn f() { m::a(); x.b(); c::<u8>(); x.d::<u8>(); V::<u8>::e(); std::p!(); k!(); }\n", []string{
			module + " q", typ + " T", typ + " U", "definition.macro mm", typ + " S", typ + " R", fn + " g", fn + " f", call + " a", call + " b", call + " c", call + " d", call + " e", call + " p", call + " k",
		}},
		{[]string{"c_sharp"}, "namespace N.M { record R(int x); struct S {} delegate void Dg(); class A : B { Foo Make() { return new Foo(); } A() {} void V() { a.b(); c<int>(); d?.e(); int L() { return 1; } new List<int>(); } } }\n", []string{
			module + " N.M", class + " R", "definition.struct S", typ + " Dg", class + " A", method + " Make", newOf + " Foo", "definition.constructor A", method + " V", call + " b", call + " c", call + " e", fn + " L", newOf + " List",
		}},
		{[]string{"c", "cpp", "arduino", "cuda", "hlsl", "objc"}, cSource, cFunctions},
		{[]string{"c", "cpp", "objc"}, "char **f(void) { return 0; }\nstruct s { int x; };\nunion u { int y; };\nenum e { X };\ntypedef int (*cb)(int);\ntypedef struct s *sp;\ntypedef foo t;\ntypedef char buf[4];\n#define M(x) x\n", []string{
			fn + " f", typ + " s", typ + " u", typ + " e", typ + " cb", typ + " sp", typ + " t", typ + " buf", "definition.macro M",
		}},
		{[]string{"cpp", "arduino", "cuda", "hlsl"}, cxxSource, cxx},
		{[]string{"glsl"}, "struct S { int a; };\nfloat f(S s) { return g(1.0); }\n", []string{typ + " S", fn + " f", call + " g"}},
		{[]string{"objc"}, "@class Used;\n@interface A : B\n- (int)set:(int)x with:(int)y;\n@end\n@implementation A\n- (void)run { [self set:1 with:2]; }\n@end\n@protocol P\n@end\n", []string{
			class + " A", method + " set", class + " A", method + " run", call + " set", "definition.interface P",
		}},
	} {
		for _, name := range tc.languages {
			entry := grammars.DetectLanguageByName(name)
			tagger, err := gts.NewTagger(entry.Language(), grammars.ResolveTagsQuery(*entry))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			tags := tagger.Tag([]byte(tc.source))
			slices.SortStableFunc(tags, func(a, b gts.Tag) int { return int(a.NameRange.StartByte) - int(b.NameRange.StartByte) })
			var got []string
			for _, tag := range tags {
				got = append(got, tag.Kind+" "+tag.Name)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("%s: tags of\n%s\n got %q\nwant %q", name, tc.source, got, tc.want)
			}
		}
	}
}
