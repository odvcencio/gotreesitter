package ccore_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

const elixirUnit = "defmodule M do\n  def f(a, b), do: a + b\nend\n\n"

// openQuote returns n definitions behind one with an open quote.
func openQuote(n int) string {
	return strings.Replace(elixirUnit, "M", "M'", 1) + strings.Repeat(elixirUnit, n)
}

func elixirParser(t *testing.T) *ccore.Parser {
	p, err := bind.New(grammars.DetectLanguageByName("elixir").Language())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestReductionsSkipDeadVersions: an open quote lets one version run ahead to the end of the text.
// The others catch up in one round, and those that merge on the way stay in the list of versions,
// halted, until the round ends. A reduction has to compare its result with every version that can
// still merge, in the order of the list, and not with hundreds that cannot: C does that
// (C/parser.c:1043), and its time grows with the square of the text.
func TestReductionsSkipDeadVersions(t *testing.T) {
	text := strings.Repeat(elixirUnit, 20) + openQuote(240)
	p := elixirParser(t)
	steps, most, mostLooked, bad := 0, 0, 0, 0
	parse := func(src string, old *ccore.Tree) (*ccore.Tree, string) {
		steps, most, mostLooked = 0, 0, 0
		p.SetAmbiguityObserver(&ccore.AmbiguityObserver{OnAction: func(_ uint16, _ ccore.Symbol, _ []ccore.Action, versions int) {
			steps++
			looked, can, halted, all := p.MergeCandidates()
			most, mostLooked = max(most, versions), max(mostLooked, len(looked))
			rest := can
			for _, v := range looked {
				if len(rest) > 0 && rest[0] == v {
					rest = rest[1:]
				}
			}
			if (len(rest) > 0 || !slices.IsSorted(looked) || halted != all) && bad < 5 {
				bad++
				t.Errorf("step %d, %d versions: a reduction looks at %v, but %v can merge; %d are halted, not %d", steps, versions, looked, can, all, halted)
			}
		}})
		return p.ParseWith([]byte(src), old)
	}
	dead := func(what string) {
		t.Helper()
		if most < 200 || mostLooked > 24 {
			t.Errorf("%s: up to %d versions, and a reduction looks at up to %d; want at least 200 and at most 24", what, most, mostLooked)
		}
	}

	tree, stop := parse(text, nil)
	if stop != "" {
		t.Fatal(stop)
	}
	dead("parse")
	want := p.DigestOf(tree, false)

	// An edit far behind the quote, so that the parser reads the open string again.
	at := uint32(strings.LastIndex(text, "a + b"))
	row := uint32(strings.Count(text[:at], "\n"))
	col := at - uint32(strings.LastIndexByte(text[:at], '\n')) - 1
	tree.Edit(ccore.Edit{StartByte: at, OldEndByte: at + 1, NewEndByte: at + 1, StartRow: row, StartCol: col, OldEndRow: row, OldEndCol: col + 1, NewEndRow: row, NewEndCol: col + 1})
	next, stop := parse(text[:at]+"c"+text[at+1:], tree)
	if stop != "" {
		t.Fatal(stop)
	}
	tree.Release()
	next.Release()
	dead("edit")

	// A parse that is stopped in the middle of the round leaves nothing to the next one.
	p.SetWorkLimits(ccore.WorkLimits{IterationLimit: steps / 2})
	if tree, stop := parse(text, nil); stop != ccore.StopIterationLimit {
		t.Fatalf("stop %q, tree %v", stop, tree != nil)
	}
	if _, _, halted, _ := p.MergeCandidates(); halted != 0 {
		t.Errorf("a stopped parse leaves %d halted versions to the next one", halted)
	}
	p.SetWorkLimits(ccore.WorkLimits{})
	again, stop := parse(text, nil)
	if stop != "" {
		t.Fatal(stop)
	}
	defer again.Release()
	if got := p.DigestOf(again, false); got != want {
		t.Errorf("the parse after a stopped one has the digest %s, want %s", got, want)
	}
}

// TestDeadVersionsTakeLinearTime: eight times the text behind the quote takes about eight times as
// long. It took thirty times as long when a reduction went through all versions.
func TestDeadVersionsTakeLinearTime(t *testing.T) {
	p := elixirParser(t)
	least := func(n int) time.Duration {
		text, d := []byte(openQuote(n)), time.Hour
		for i := 0; i < 4; i++ {
			start := time.Now()
			tree, stop := p.Parse(text)
			if stop != "" {
				t.Fatal(stop)
			}
			d = min(d, time.Since(start))
			tree.Release()
		}
		return d
	}
	if short, long := least(500), least(4000); long > 20*short {
		t.Errorf("500 definitions take %v, 4000 take %v", short, long)
	}
}
