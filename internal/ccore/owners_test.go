package ccore_test

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// TestOwnersAreExact changes a text at random, keeps some of the older trees, and counts
// the owners of every record again after each parse. An incremental parse takes the owners
// that its tree adds from a walk before the balance step (publishRoot), so the count is
// wrong if that step, or a local reparse, changes how many slots hold a record.
func TestOwnersAreExact(t *testing.T) {
	for _, name := range []string{"go", "python", "javascript", "json", "ruby"} {
		for _, local := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "", true: "/local"}[local], func(t *testing.T) {
				t.Parallel()
				ownersAreExact(t, name, local)
			})
		}
	}
}

func ownersAreExact(t *testing.T, name string, local bool) {
	sample, err := os.ReadFile(filepath.Join("..", "benchfixtures", "testdata", "real", name))
	if err != nil {
		t.Fatal(err)
	}
	p, err := bind.New(grammars.DetectLanguageByName(name).Language())
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocal(local)
	parse := func(src []byte, old *ccore.Tree) *ccore.Tree {
		tree, stop := p.ParseWith(src, old)
		if tree == nil {
			t.Fatalf("the parse stopped: %s", stop)
		}
		return tree
	}
	src := bytes.Repeat(sample, 3)
	text := src
	alive := []*ccore.Tree{parse(text, nil)}
	leaked := ccore.Leaked(alive[0]) // what the first parse made and did not use
	rng := rand.New(rand.NewSource(1))
	inserts := []string{"a", "x1", " ", "\n", "\n\n", "(", ")", "{", "}", "\"", "'", "# ", "0", ",", "if x "}
	reused, locals := 0, 0
	for step := 0; step < 150; step++ {
		at := rng.Intn(len(text))
		end, add := at, []byte(inserts[rng.Intn(len(inserts))])
		switch rng.Intn(6) {
		case 0: // delete a little
			end, add = min(len(text), at+1+rng.Intn(30)), nil
		case 1: // put a part of the text in another place
			from := rng.Intn(len(text))
			add = slices.Clone(text[from:min(len(text), from+rng.Intn(400))])
		case 2, 3: // go back to the first text
			at, end = 0, len(text)
			for at < min(len(text), len(src)) && text[at] == src[at] {
				at++
			}
			tail := 0
			for tail < min(len(text), len(src))-at && text[len(text)-1-tail] == src[len(src)-1-tail] {
				tail++
			}
			end, add = len(text)-tail, src[at:len(src)-tail]
		}
		next := slices.Concat(text[:at], add, text[end:])
		old := alive[len(alive)-1]
		edited := old
		if keep := rng.Intn(3) == 0; keep {
			edited = old.Copy()
		} else {
			alive = alive[:len(alive)-1]
		}
		edited.Edit(replaced(text, next, at, end, at+len(add)))
		tree := parse(next, edited)
		if n, _, _ := p.ReuseStats(); n > 0 {
			reused++
		}
		if done, _ := p.LocalReparse(); done {
			locals++
		}
		if rng.Intn(4) == 0 {
			alive = append(alive, edited)
		} else {
			edited.Release()
		}
		alive, text = append(alive, tree), next
		for len(alive) > 1 && (len(alive) > 5 || rng.Intn(4) == 0) {
			i := rng.Intn(len(alive) - 1)
			alive[i].Release()
			alive = slices.Delete(alive, i, i+1)
		}
		if wrong := ccore.WrongOwners(alive...); wrong != "" {
			t.Fatalf("step %d, %d trees: %s", step, len(alive), wrong)
		}
	}
	for ; len(alive) > 1; alive = alive[1:] {
		alive[0].Release()
	}
	if wrong := ccore.WrongOwners(alive...); wrong != "" {
		t.Fatalf("last tree: %s", wrong)
	}
	if n := ccore.Leaked(alive[0]); n != leaked {
		t.Errorf("%d records are neither free nor in the last tree, %d after the first parse", n, leaked)
	}
	if reused == 0 || local && locals == 0 {
		t.Errorf("%d parses reused a node and %d were local: the test does not reach what it is for", reused, locals)
	}
	t.Logf("%d of 150 parses reused a node, %d were local", reused, locals)
}

// replaced is the edit that turns text into next: the bytes from start to oldEnd become those
// from start to newEnd.
func replaced(text, next []byte, start, oldEnd, newEnd int) ccore.Edit {
	point := func(s []byte, at int) (row, col uint32) {
		return uint32(bytes.Count(s[:at], []byte("\n"))), uint32(at - 1 - bytes.LastIndexByte(s[:at], '\n'))
	}
	e := ccore.Edit{StartByte: uint32(start), OldEndByte: uint32(oldEnd), NewEndByte: uint32(newEnd)}
	e.StartRow, e.StartCol = point(text, start)
	e.OldEndRow, e.OldEndCol = point(text, oldEnd)
	e.NewEndRow, e.NewEndCol = point(next, newEnd)
	return e
}
