package bench_test

import (
	"bytes"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

// editLatencyLanguages are the top 50 of docs/v1-design.md.
var editLatencyLanguages = strings.Fields(`
	typescript tsx javascript python java c_sharp php bash cpp go
	html css sql c rust json ruby swift kotlin dart
	lua yaml xml toml markdown svelte scss powershell r scala
	hcl graphql perl elixir haskell julia clojure erlang ocaml nix
	objc zig make cmake dockerfile proto groovy vue solidity matlab`)

const editLatencyBytes = 137 << 10

// editLatencyFrames are functions to repeat for the languages without a generated source: what
// comes first in the file, and the text to repeat, with %[1]d for the number of the function.
var editLatencyFrames = map[string][2]string{
	"bash": {"", `add%[1]d() {
  local total=$(($1 + $2))
  if [ "$total" -gt 10 ]; then
    echo "total: $total" | tee -a log.txt
  fi
}
`},
	"clojure": {"", `(defn add%[1]d [a b]
  (let [total (+ a b)]
    (when (> total 10)
      (println "total:" total))
    total))
`},
	"dart": {"", `int add%[1]d(int a, int b) {
  final total = a + b;
  if (total > 10) {
    print('total: $total');
  }
  return total;
}
`},
	"erlang": {"-module(main).\n", `add%[1]d(A, B) ->
    Total = A + B,
    case Total > 10 of
        true -> io:format("total: ~p~n", [Total]);
        false -> ok
    end,
    Total.
`},
	"haskell": {"module Main where\n\n", `add%[1]d a b = do
  let total = a + b
  putStrLn ("total: " ++ show total)
  return (total * 2)

`},
	"julia": {"", `function add%[1]d(a, b)
    total = a + b
    if total > 10
        println("total: ", total)
    end
    return total
end
`},
	"markdown": {"# Title\n\n", `## Section %[1]d

Some *text* with a [link](https://example.com) and ` + "`code`" + `.

- first item
- second item

`},
	"matlab": {"", `function total = add%[1]d(a, b)
    total = a + b;
    if total > 10
        disp(total);
    end
end
`},
	"ocaml": {"", `let add%[1]d a b =
  let total = a + b in
  if total > 10 then print_endline (string_of_int total);
  total

`},
	"powershell": {"", `function Add-Number%[1]d($a, $b) {
  $total = $a + $b
  if ($total -gt 10) {
    Write-Output "total: $total"
  }
  return $total
}
`},
	"solidity": {"pragma solidity ^0.8.0;\n", `contract Counter%[1]d {
    uint256 public total;

    function add(uint256 a) public returns (uint256) {
        total = total + a;
        return total;
    }
}
`},
}

func editLatencySource(b *testing.B, name string) []byte {
	frame, ok := editLatencyFrames[name]
	if !ok {
		src, _, err := benchfixtures.GeneratedSource(name, editLatencyBytes)
		if err != nil {
			b.Fatal(err)
		}
		return src
	}
	src := []byte(frame[0])
	for i := 0; len(src) < editLatencyBytes; i++ {
		src = fmt.Appendf(src, frame[1], i)
	}
	return src
}

// latencyEdit is one keystroke and the text after it.
type latencyEdit struct {
	input gotreesitter.InputEdit
	text  []byte
}

// editLatencyEdits makes 100 edits at 25 random places. At each place it types a character,
// takes it out again, types it over the character there, and puts that one back.
func editLatencyEdits(src []byte) []latencyEdit {
	rng := rand.New(rand.NewSource(1))
	var edits []latencyEdit
	replace := func(at int, old, text string) {
		next := slices.Concat(src[:at], []byte(text), src[at+len(old):])
		edits = append(edits, latencyEdit{gotreesitter.InputEdit{
			StartByte: uint32(at), OldEndByte: uint32(at + len(old)), NewEndByte: uint32(at + len(text)),
			StartPoint: editLatencyPoint(src[:at]), OldEndPoint: editLatencyPoint(src[:at+len(old)]), NewEndPoint: editLatencyPoint(next[:at+len(text)]),
		}, next})
		src = next
	}
	for i := 0; i < 25; i++ {
		at := rng.Intn(len(src) - 1)
		for src[at] >= 0x80 || src[at+1] >= 0x80 {
			at = rng.Intn(len(src) - 1)
		}
		typed, old := string("x7\"({\n ')};a"[i%12]), string(src[at])
		replace(at, "", typed)
		replace(at, typed, "")
		replace(at, old, typed)
		replace(at, typed, old)
	}
	return edits
}

func editLatencyPoint(before []byte) gotreesitter.Point {
	return gotreesitter.Point{Row: uint32(bytes.Count(before, []byte("\n"))), Column: uint32(len(before) - 1 - bytes.LastIndexByte(before, '\n'))}
}

// BenchmarkEditLatency measures a keystroke in a file of 137 KiB: Tree.Edit, the reparse and
// the release of the old tree. For v1.0 the 99th percentile has to be at most 20 ms in each of
// these languages (docs/v1-design.md).
//
// An operation is 100 edits. The metrics take the fastest time of each edit over all
// operations. They tell edits of valid code, where neither the old nor the new text has a
// syntax error, from the others: C and gotreesitter look for the cheapest way around an error,
// and that can take many times as long as the rest of the file. "no-tree" counts the edits
// after which the parser returned no tree. The edit after such a one has no time either.
func BenchmarkEditLatency(b *testing.B) {
	for _, name := range editLatencyLanguages {
		b.Run(name, func(b *testing.B) {
			src := editLatencySource(b, name)
			edits := editLatencyEdits(src)
			parser := gotreesitter.NewParser(grammars.DetectLanguageByName(name).Language())
			best := make([]time.Duration, len(edits))
			var valid, broken []time.Duration
			lost := 0
			b.ReportAllocs()
			b.ResetTimer()
			for n := 0; n < b.N; n++ {
				valid, broken, lost = valid[:0], broken[:0], 0
				b.StopTimer()
				tree, err := parser.Parse(src)
				if err != nil {
					b.Fatal(err)
				}
				if tree.RootNode().HasError() {
					b.Fatal("the text has a syntax error before the first edit")
				}
				b.StartTimer()
				for i, e := range edits {
					if tree == nil { // there is no tree to edit
						b.StopTimer()
						tree, _ = parser.Parse(e.text)
						b.StartTimer()
						continue
					}
					hadError := tree.RootNode().HasError()
					start := time.Now()
					tree.Edit(e.input)
					next, err := parser.ParseIncremental(e.text, tree)
					tree.Release()
					took := time.Since(start)
					tree = next
					if err != nil {
						tree = nil
						lost++
						continue
					}
					if n == 0 || took < best[i] {
						best[i] = took
					}
					if hadError || tree.RootNode().HasError() {
						broken = append(broken, best[i])
					} else {
						valid = append(valid, best[i])
					}
				}
				if tree != nil {
					tree.Release()
				}
			}
			for _, kind := range []struct {
				name  string
				times []time.Duration
			}{{"valid", valid}, {"broken", broken}} {
				if len(kind.times) == 0 {
					continue
				}
				slices.Sort(kind.times)
				for _, p := range []int{50, 99} {
					at := kind.times[(len(kind.times)*p+99)/100-1]
					b.ReportMetric(float64(at.Microseconds())/1e3, fmt.Sprintf("%s-p%d-ms", kind.name, p))
				}
			}
			if lost > 0 {
				b.ReportMetric(float64(lost), "no-tree")
			}
		})
	}
}
