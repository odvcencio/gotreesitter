package query_test

import (
	"slices"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestTagsOfCalls lists all tags of a short source with calls: g(1) is a function, h(2)
// and k(3) are called on something else.
func TestTagsOfCalls(t *testing.T) {
	const lua = "function f() g(1) o.h(2) o:k(3) end\nfunction o:m() end\nfunction o.n() end\n"
	const luaTags = "function f, call g, call h, call k, method m, method n"
	for name, tc := range map[string]struct{ source, want string }{
		"bash":       {"f() { g 1 | h; }\n$(k); ./l.sh\n", "function f, call g, call h, call k, call ./l.sh"},
		"cmake":      {"function(f)\n  g(1)\nendfunction()\n", "function f, call g"},
		"crystal":    {"class A; def m; g(1); o.h(2); A.new; k 3; end; end\n", "class A, method m, call g, call h, call new, call k"},
		"d":          {"int f() { g(1); o.h(2); return k!int(3); }\n", "function f, call g, call h, call k"},
		"dart":       {"class A { A(); A.b(); const A.c(); factory A.d() => x; void m() { g(1); o.h(2); o?.k(3); o..l(4); super.n(5); new B(); } set y(int v) {} }\n", "class A, constructor A, constructor b, constructor c, constructor d, function m, call g, call h, call k, call l, call n, reference.class B, method y"},
		"elixir":     {"defmodule A do\n  def f(x), do: g(x)\n  defp m(y), do: O.h(y)\nend\n", "module A, function f, call f, call g, function m, call m, call h"},
		"erlang":     {"f(X) -> g(1), o:h(2).\n", "function f, call g, call h"},
		"fish":       {"function f; g 1 | h; end\n", "function f, call g, call h"},
		"fsharp":     {"let f x = g x 1\nlet y = O.h 2\n", "function f, call g, call h"},
		"groovy":     {"def f() { g(1); o.h(2); k 3 }\n", "function f, call g, call h, call k"},
		"kotlin":     {"class A\nclass B(val x: Int)\nclass C<T> : I()\nenum class E { V }\nclass D { fun m() { g(1); o.h(2); o?.k(3) } }\n", "class A, class B, class C, enum E, enum_member V, class D, function m, call g, call h, call k"},
		"lua":        {lua, luaTags},
		"luau":       {lua, luaTags},
		"move":       {"module a::m { fun f() { g(1); o::h(2); x.k(3); } }\n", "function f, call g, call h, call k"},
		"ocaml":      {"let f x = g x; O.h 1; o#k 2\n", "function f, call g, call h, call k"},
		"php":        {"<?php namespace N\\M; function f() { g(1); A\\h(2); $o->k(3); $o?->l(4); T::m(5); new B(); new \\X\\C(); $v(6); }\n", "module N\\M, function f, call g, call h, call k, call l, call m, reference.class B, reference.class C"},
		"powershell": {"function f { g 1; $o.h(2); [T]::k(3) }\n", "function f, call g, call h, call k"},
		"ruby":       {"class A::B; def m; g(1); o.h; o&.k 2; end; def ==(o); end; def w=(v); end; def self.n; end; end\nmodule A::C; end\n", "class B, method m, call g, call h, call k, method ==, method w=, method n, module C"},
		"scala":      {"type T = Int\ndef f() = { g(1); o.h(2); k[Int](3); o.l[Int](4); new B(5) }\n", "type T, function f, call g, call h, call k, call l, reference.class B"},
		"solidity":   {"contract A { function f() public only(1) { g(1); o.h(2); new B(3); } }\n", "class A, function f, call only, call g, call h, reference.class B"},
		"sql":        {"SELECT g(1), o.h(2) FROM t;\n", "call g, call h"},
		"swift":      {"typealias T = Int\nclass A {\n  init() {}\n  func m() { g(1); o.h(2); o?.k(3) }\n}\n", "type T, class A, constructor init, function m, call g, call h, call k"},
		"teal":       {"local function f() g(1) o.h(2) o:k(3) end\nfunction o:m() end\nfunction o.n() end\nlocal record R end\nlocal type T = string\n", "function f, call g, call h, call k, method m, function n, type R, type T"},
		"v":          {"fn f() { g(1) o.h(2) }\n", "function f, call g, call h"},
		"wgsl":       {"fn f() -> f32 { let x = g(1) + vec2<f32>(1.0); return x; }\n", "function f, call g"},
		"zig":        {"fn f() void { g(1); o.h(2); @import(\"x\"); }\n", "function f, call g, call h"},
	} {
		entry := grammars.DetectLanguageByName(name)
		tagger, err := gts.NewTagger(entry.Language(), grammars.ResolveTagsQuery(*entry))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tags := tagger.Tag([]byte(tc.source))
		slices.SortStableFunc(tags, func(a, b gts.Tag) int { return int(a.NameRange.StartByte) - int(b.NameRange.StartByte) })
		var got []string
		for _, tag := range tags {
			got = append(got, strings.TrimPrefix(strings.Replace(tag.Kind, "reference.call", "call", 1), "definition.")+" "+tag.Name)
		}
		if g := strings.Join(got, ", "); g != tc.want {
			t.Errorf("%s: tags of\n%s\n got %s\nwant %s", name, tc.source, g, tc.want)
		}
	}
}
