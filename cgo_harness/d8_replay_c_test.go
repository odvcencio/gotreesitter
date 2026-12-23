//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/d8replay"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestD8ReplayMatchesPinnedC(t *testing.T) {
	if os.Getenv("GTS_D8_REPLAY") == "1" {
		input, err := io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		var request d8replay.Request
		if err := json.Unmarshal(input, &request); err != nil {
			t.Fatalf("decode D8 request: %v", err)
		}
		if err := replayD8Request(request); err != nil {
			t.Fatal(err)
		}
		fmt.Println(d8replay.Proof(input))
		return
	}

	prepareFuzzGrammars(t)
	// The standalone witness exercises an edit from a valid exponent to
	// an incomplete one, even when the two Go routes agree.
	initial, edited := []byte("const n = 1e1;\n"), []byte("const n = 1e+;\n")
	edit := g.InputEdit{
		StartByte: 12, OldEndByte: 13, NewEndByte: 13,
		StartPoint: g.Point{Column: 12}, OldEndPoint: g.Point{Column: 13}, NewEndPoint: g.Point{Column: 13},
	}
	lang := grammars.TypescriptLanguage()
	parser := g.NewParser(lang)
	old, err := parser.Parse(initial)
	if err != nil || old == nil || old.RootNode().HasError() {
		t.Fatalf("initial TypeScript witness must parse cleanly: %v", err)
	}
	defer old.Release()
	old.Edit(edit)
	incr, err := parser.ParseIncremental(edited, old)
	if err != nil || incr == nil {
		t.Fatalf("incremental parse: %v", err)
	}
	if incr != old {
		defer incr.Release()
	}
	fresh, err := g.NewParser(lang).Parse(edited)
	if err != nil || fresh == nil {
		t.Fatalf("fresh parse: %v", err)
	}
	defer fresh.Release()
	snapshot := func(tree *g.Tree) d8replay.Tree {
		t.Helper()
		if !tree.RootNode().HasError() {
			t.Fatal("incomplete exponent did not produce an error")
		}
		digest, err := benchfixtures.InspectGoTree(tree.RootNode(), lang)
		if err != nil {
			t.Fatal(err)
		}
		return d8replay.GoTree(tree, digest.SHA256)
	}
	request := d8replay.Request{
		Language: "typescript", Initial: initial,
		Steps:  []benchfixtures.EditStep{{Source: edited, Edit: edit}},
		Checks: []d8replay.Check{{Step: 1, Fresh: snapshot(fresh), Incremental: snapshot(incr)}},
	}
	if err := replayD8Request(request); err != nil {
		t.Fatal(err)
	}
	request.Checks[0].Fresh.Digest = "wrong"
	if err := replayD8Request(request); err == nil {
		t.Fatal("accepted a different fresh tree")
	}
	request.Checks[0].Fresh = snapshot(fresh)
	if request.Checks[0].Incremental.Local {
		t.Fatal("an edit that breaks the code went by a local reparse")
	}
	request.Checks[0].Incremental.Hash++
	if err := replayD8Request(request); err == nil {
		t.Fatal("accepted different incremental records")
	}
	request.Checks[0].Incremental.Local = true
	if err := replayD8Request(request); err != nil {
		t.Fatalf("compared the records of a local reparse: %v", err)
	}
	request.Checks[0].Incremental.Digest = "wrong"
	if err := replayD8Request(request); err == nil {
		t.Fatal("accepted a different visible tree after a local reparse")
	}
}

func replayD8Request(request d8replay.Request) error {
	if err := request.Validate(); err != nil {
		return err
	}
	cLang, err := COracleLanguage(request.Language)
	if err != nil {
		return err
	}
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cLang); err != nil {
		return err
	}
	freshCP := sitter.NewParser()
	defer freshCP.Close()
	if err := freshCP.SetLanguage(cLang); err != nil {
		return err
	}
	tree := cp.Parse(request.Initial, nil)
	if tree == nil {
		return fmt.Errorf("pinned C returned no initial tree")
	}
	defer func() { tree.Close() }()
	checked := 0
	for i, step := range request.Steps {
		oldError := tree.RootNode().HasError()
		tree.Edit(gradSitterEdit(step.Edit))
		next := cp.Parse(step.Source, tree)
		if next == nil {
			return fmt.Errorf("pinned C returned no incremental tree at step %d", i+1)
		}
		tree.Close()
		tree = next

		check := request.Checks[checked]
		if check.Step != i+1 {
			continue
		}
		fresh := freshCP.Parse(step.Source, nil)
		if fresh == nil {
			return fmt.Errorf("pinned C returned no fresh tree at step %d", check.Step)
		}
		err := compareD8Trees(check, oldError, tree, fresh)
		fresh.Close()
		if err != nil {
			return err
		}
		checked++
		if checked == len(request.Checks) {
			return nil
		}
	}
	return fmt.Errorf("checked only %d of %d comparisons", checked, len(request.Checks))
}

func compareD8Trees(check d8replay.Check, oldError bool, incremental, fresh *sitter.Tree) error {
	if !oldError && !incremental.RootNode().HasError() && !fresh.RootNode().HasError() {
		return fmt.Errorf("step %d has no error in the old, incremental or fresh C tree", check.Step)
	}
	for _, comparison := range []struct {
		label string
		tree  *sitter.Tree
		want  d8replay.Tree
	}{
		{"fresh", fresh, check.Fresh},
		{"incremental", incremental, check.Incremental},
	} {
		got, err := pinnedD8Tree(comparison.tree)
		if err != nil {
			return fmt.Errorf("step %d %s: %w", check.Step, comparison.label, err)
		}
		if !got.Matches(comparison.want) {
			return fmt.Errorf("step %d %s differs from pinned C: C=%+v Go=%+v", check.Step, comparison.label, got, comparison.want)
		}
	}
	return nil
}

func pinnedD8Tree(tree *sitter.Tree) (d8replay.Tree, error) {
	digest, err := COracleDeepDigest(tree)
	if err != nil {
		return d8replay.Tree{}, err
	}
	hash, rows, rc := corecords.Hash(tree, "")
	if rc != 0 || rows == 0 {
		return d8replay.Tree{}, fmt.Errorf("C records status=%d rows=%d", rc, rows)
	}
	return d8replay.Tree{Digest: digest, Hash: hash, Rows: rows}, nil
}
