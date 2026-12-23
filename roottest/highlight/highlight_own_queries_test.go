package highlight_test

import (
	"strings"
	"testing"
)

// TestHighlightQueriesWrittenHere covers the highlight queries that this repository wrote
// itself, for languages without a usable query elsewhere.
func TestHighlightQueriesWrittenHere(t *testing.T) {
	for _, tc := range []struct{ language, source, want string }{
		{"crystal", `# Counts.
class Counter(T) < Base
  LIMIT = 10
  def run(@x : Int32, *rest)
    puts "n#{@x}\n" if rest.size != nil
    @@all[:sym] ||= rest
  end
end
`, `#=comment class=keyword Counter=type LIMIT=constant 10=number run=function @x=property Int32=type rest=variable.parameter puts=function.builtin "n=string #{=punctuation.special \n=string.escape size=function.call nil=constant.builtin :sym=string.special.symbol ||=operator`},
		{"jq", `# Sums.
def total($tax): .items | select(.price > 1) | "\(add)\n" + null;
`, `#=comment def=keyword total=function $tax=variable.parameter items=property |=operator select=function.builtin 1=number "=string \(=punctuation.special \n=string.escape null=constant.builtin`},
		{"prolog", `% Facts.
:- module(family, []).
parent(ann, "b").
old(X) :- known(X, _), Y is 2, !.
`, `%=comment :-=keyword module=keyword.directive family=constant parent=function "b"=string old=function X=variable known=function.call is=keyword.operator 2=number !=keyword`},
		{"verilog", `// Counts.
module counter #(parameter W = 8) (input wire clk, output reg q);
  always @(posedge clk) if (q) q <= 1'b0; else $display("%d", q);
endmodule
`, `//=comment module=keyword counter=type W=constant 8=number input=keyword wire=type.builtin clk=variable.parameter always=keyword posedge=keyword 1'b0=number $display=function.builtin "%d"=string`},
		{"wat", `(module ;; adds
  (func $add (export "add") (param $x i32) (result i32)
    (i32.add (local.get $x) (i32.const 0x1F))))
`, `module=keyword ;;=comment func=keyword $add=function "add"=string $x=variable.parameter i32=type.builtin i32.add=function.builtin 0x1F=number`},
		{"wolfram", `(* Newton *)
step[f_, x_] := x - f[x]/2.5;
If[step[Sin, 1] > 0 && True, "yes", Null]
`, `(*=comment step=function.call x=variable -=operator 2.5=number If=keyword &&=operator True=constant.builtin "yes"=string Null=constant.builtin`},
	} {
		checkCaptures(t, tc.language, tc.source, tc.want)
	}
}

// TestHighlightQueriesFromNeovim covers the languages that take their query from
// nvim-treesitter because the one of the grammar leaves much of the text plain.
func TestHighlightQueriesFromNeovim(t *testing.T) {
	for _, tc := range []struct{ language, source, want string }{
		{"clojure", "(defn total [x]\n  (if (pos? x) x nil))\n", `defn=keyword.function total=function if=keyword.conditional pos?=function.builtin`},
		{"devicetree", "/ {\n\tmodel = \"Demo\";\n\treg = <0x40>;\n};\n", `model=property "Demo"=string reg=property 0x40=number`},
		{"dot", "digraph G {\n  a -> b [shape=box];\n}\n", `G=type b=type box=constant`},
		{"glsl", "uniform mat4 m;\nvoid main() { float f = max(1.0, 2.0); }\n", `uniform=keyword.modifier main=function max=function`},
		{"gomod", "module example.com/shop\n\ntoolchain go1.24.3\n", `example.com/shop=string.special.url go1.24.3=string.special`},
		{"pkl", "class Server {\n  name: String\n}\nfunction twice(n: Int): Int = n * 2\n", `Server=type name=property String=type twice=function.method`},
		{"promql", "sum(rate(http_requests_total[5m])) > 0.05 # Share\n", `sum=function.call rate=function.call >=operator 0.05=number.float #=comment`},
		{"wgsl", "struct Light { power: f32 }\n@fragment\nfn main() { if (true) { return; } }\n", `Light=type fragment=attribute main=function if=keyword.conditional`},
	} {
		checkCaptures(t, tc.language, tc.source, tc.want)
	}
}

// checkCaptures checks pairs "text=capture": the first place of text in source has
// the capture.
func checkCaptures(t *testing.T, language, source, pairs string) {
	t.Helper()
	h, _ := highlighterForEntry(t, language)
	ranges := h.Highlight([]byte(source))
	for _, pair := range strings.Fields(pairs) {
		text, want, _ := strings.Cut(pair, "=")
		if got := captureAt(ranges, uint32(strings.Index(source, text))); got != want {
			t.Errorf("%s: %q has capture %q, want %q", language, text, got, want)
		}
	}
}
