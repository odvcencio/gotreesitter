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
		h, _ := highlighterForEntry(t, tc.language)
		ranges := h.Highlight([]byte(tc.source))
		for _, pair := range strings.Fields(tc.want) {
			text, want, _ := strings.Cut(pair, "=")
			if got := captureAt(ranges, uint32(strings.Index(tc.source, text))); got != want {
				t.Errorf("%s: %q has capture %q, want %q", tc.language, text, got, want)
			}
		}
	}
}
