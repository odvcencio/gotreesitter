package ccore_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/ccoretest"
)

// loadGoldensFromDir loads the complete required golden inventory from dir
// (tables from tablesDir): every canonical fixture must exist, its encoded
// Name and source must match the canonical list, and it must carry a
// positive record count. Fixtures are read back in lexical filename order,
// the order the previous Glob loader returned, so loadGoldens(t)[0] is the
// same fixture callers saw before.
func loadGoldensFromDir(dir, tablesDir string) ([]*ccoretest.Golden, error) {
	inputs := ccoretest.GoldenInputs()
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].Name+".json" < inputs[j].Name+".json" })
	out := make([]*ccoretest.Golden, 0, len(inputs))
	for _, in := range inputs {
		file := in.Name + ".json"
		g, err := ccoretest.Read(dir, tablesDir, file)
		if err != nil {
			return nil, err
		}
		if g.Name != in.Name {
			return nil, fmt.Errorf("%s: encoded Name %q, want %q", file, g.Name, in.Name)
		}
		if !bytes.Equal(g.Src, in.Src) {
			return nil, fmt.Errorf("%s: source %q, want %q", file, g.Src, in.Src)
		}
		if g.RecordCount == 0 {
			return nil, fmt.Errorf("%s: no record count", file)
		}
		out = append(out, g)
	}
	return out, nil
}

func loadGoldens(t *testing.T) []*ccoretest.Golden {
	t.Helper()
	out, err := loadGoldensFromDir(filepath.Join("testdata", "golden"), filepath.Join("testdata", "tables"))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestRequiredGoldenInventory proves the standalone loader requires the
// complete canonical fixture inventory: removing any one required file (or
// corrupting its encoded name, source or JSON) must fail, where the old
// wildcard loader only failed when no file at all remained.
func TestRequiredGoldenInventory(t *testing.T) {
	tablesDir := filepath.Join("testdata", "tables")
	copyFixtures := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		for _, in := range ccoretest.GoldenInputs() {
			raw, err := os.ReadFile(filepath.Join("testdata", "golden", in.Name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, in.Name+".json"), raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	rewrite := func(t *testing.T, dir, file string, mutate func(*ccoretest.Golden)) {
		t.Helper()
		path := filepath.Join(dir, file)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		g := &ccoretest.Golden{}
		if err := json.Unmarshal(raw, g); err != nil {
			t.Fatal(err)
		}
		mutate(g)
		raw, err = json.Marshal(g)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("complete", func(t *testing.T) {
		got, err := loadGoldensFromDir(copyFixtures(t), tablesDir)
		if err != nil {
			t.Fatalf("complete inventory: %v", err)
		}
		if len(got) != 9 {
			t.Fatalf("complete inventory loaded %d fixtures, want 9", len(got))
		}
		// The loader preserves the lexical filename order the old Glob
		// loader gave, so callers using loadGoldens(t)[0] see the same
		// first fixture as before.
		if got[0].Name != "json-at-sign" {
			t.Fatalf("first fixture %q, want json-at-sign (preserved Glob order)", got[0].Name)
		}
		for _, g := range got {
			if g.RecordCount == 0 {
				t.Errorf("%s: zero record count in complete inventory", g.Name)
			}
		}
	})
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, dir string)
	}{
		{"missing_invalid_byte_end", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "json-invalid-byte-end.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing_object", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "json-object.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"invalid_json", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "json-object.json"), []byte("{"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"name_points_elsewhere", func(t *testing.T, dir string) {
			rewrite(t, dir, "json-broken.json", func(g *ccoretest.Golden) { g.Name = "json-object" })
		}},
		{"source_mismatch", func(t *testing.T, dir string) {
			rewrite(t, dir, "json-object.json", func(g *ccoretest.Golden) {
				g.Src = append(append([]byte(nil), g.Src...), ' ')
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyFixtures(t)
			tc.mutate(t, dir)
			if _, err := loadGoldensFromDir(dir, tablesDir); err == nil {
				t.Fatalf("perturbed inventory loaded without error, want failure")
			}
		})
	}
	t.Run("empty_directory", func(t *testing.T) {
		if _, err := loadGoldensFromDir(t.TempDir(), tablesDir); err == nil {
			t.Fatalf("empty directory loaded without error, want failure")
		}
	})
}

// TestGoldenTrace replays each golden and compares the trace with the one
// pinned C's logger gave, line by line, the digest, and the hash and count of
// the subtree records (which hold the lookahead bytes of every leaf, so a lost
// lookahead end fails here). The tables carry the ASCII fast-path tables, so
// the run loop of the walk is part of the replay.
func TestGoldenTrace(t *testing.T) {
	for _, g := range loadGoldens(t) {
		trace, digest, stop, p, tr := ccoretest.Replay(g)
		if g.RecordCount == 0 {
			t.Errorf("%s: the golden has no record count", g.Name)
		}
		if tr == nil {
			t.Errorf("%s: replay returned no tree", g.Name)
		} else {
			if hash, lines := p.Records(tr, nil); hash != g.RecordHash || lines != g.RecordCount {
				t.Errorf("%s: records hash %016x over %d lines, want %016x over %d", g.Name, hash, lines, g.RecordHash, g.RecordCount)
			}
			tr.Release()
		}
		if stop != g.Stop {
			t.Errorf("%s: stop %q, want %q", g.Name, stop, g.Stop)
		}
		if digest != g.Digest {
			t.Errorf("%s: digest %s, want %s", g.Name, digest, g.Digest)
		}
		if len(trace) != len(g.Trace) {
			t.Errorf("%s: %d trace lines, want %d", g.Name, len(trace), len(g.Trace))
			continue
		}
		for i := range trace {
			if trace[i] != g.Trace[i] {
				t.Errorf("%s: line %d is %q, want %q", g.Name, i+1, trace[i], g.Trace[i])
				break
			}
		}
	}
}

// TestAsciiTable replays each golden with and without the ASCII fast-path
// tables: the trace, the digest, the records and the arenas must be equal.
func TestAsciiTable(t *testing.T) {
	for _, g := range loadGoldens(t) {
		with, digestWith, _, pWith, tWith := ccoretest.Replay(g)
		plain := *g
		tables := *g.Tables
		tables.LexAscii, tables.KeywordLexAscii = nil, nil
		tables.LexAscii16, tables.KeywordLexAscii16 = nil, nil
		plain.Tables = &tables
		without, digestWithout, _, pWithout, tWithout := ccoretest.Replay(&plain)
		if digestWith != digestWithout || strings.Join(with, "\n") != strings.Join(without, "\n") {
			t.Errorf("%s: the ASCII table changes the trace or the digest", g.Name)
		}
		if tWith != nil && tWithout != nil {
			if pWith.ArenaDigest(tWith) != pWithout.ArenaDigest(tWithout) {
				t.Errorf("%s: the ASCII table changes the arena", g.Name)
			}
			h1, n1 := pWith.Records(tWith, nil)
			h2, n2 := pWithout.Records(tWithout, nil)
			if h1 != h2 || n1 != n2 {
				t.Errorf("%s: the ASCII table changes the records", g.Name)
			}
		}
		for _, x := range []*ccore.Tree{tWith, tWithout} {
			if x != nil {
				x.Release()
			}
		}
	}
}

// TestDeterminism parses each golden twice with one parser and once with a
// fresh one: the arenas must be equal.
func TestDeterminism(t *testing.T) {
	for _, g := range loadGoldens(t) {
		_, _, _, p1, t1 := ccoretest.Replay(g)
		_, _, _, p2, t2 := ccoretest.Replay(g)
		if p1.ArenaDigest(t1) != p2.ArenaDigest(t2) {
			t.Errorf("%s: two parsers give different arenas", g.Name)
		}
		before := p1.ArenaDigest(t1)
		t3, stop := p1.Parse(g.Src)
		if stop != g.Stop {
			t.Errorf("%s: second parse stop %q, want %q", g.Name, stop, g.Stop)
		}
		if p1.ArenaDigest(t3) != before {
			t.Errorf("%s: a second parse on one parser changes the arena", g.Name)
		}
		for _, x := range []*ccore.Tree{t1, t2, t3} {
			if x != nil {
				x.Release()
			}
		}
	}
}

// TestEditSelf edits each byte before the final newline to itself and
// reparses with the old tree: the incremental parse must stop with no reason
// and give the digest of the fresh parse. The text is unchanged, so no new
// lexer answer is needed. At least one node must be reused over all goldens.
func TestEditSelf(t *testing.T) {
	totalReused := 0
	for _, g := range loadGoldens(t) {
		p, err := ccore.NewParser(ccore.Config{Tables: g.Tables})
		if err != nil {
			t.Fatalf("%s: %v", g.Name, err)
		}
		tr, stop := p.Parse(g.Src)
		if stop != "" {
			t.Errorf("%s: fresh parse stop %q", g.Name, stop)
			continue
		}
		fresh := p.Digest(tr)
		defer tr.Release()
		reused := 0
		end := len(g.Src)
		if end > 0 && g.Src[end-1] == '\n' {
			end--
		}
		row, col := uint32(0), uint32(0)
		for i := 0; i < end; i++ {
			e := ccore.Edit{StartByte: uint32(i), OldEndByte: uint32(i + 1), NewEndByte: uint32(i + 1), StartRow: row, StartCol: col}
			if g.Src[i] == '\n' {
				e.OldEndRow, e.OldEndCol, e.NewEndRow, e.NewEndCol = row+1, 0, row+1, 0
				row, col = row+1, 0
			} else {
				e.OldEndRow, e.OldEndCol, e.NewEndRow, e.NewEndCol = row, col+1, row, col+1
				col++
			}
			edited := tr.Copy()
			edited.Edit(e)
			nt, stop := p.ParseWith(g.Src, edited)
			edited.Release()
			if stop != "" {
				t.Errorf("%s: edit at byte %d: stop %q", g.Name, i, stop)
				break
			}
			d := p.Digest(nt)
			nt.Release()
			if d != fresh {
				t.Errorf("%s: edit at byte %d: digest %s, want %s", g.Name, i, d, fresh)
				break
			}
			n, _, _ := p.ReuseStats()
			reused += n
		}
		totalReused += reused
	}
	if totalReused == 0 {
		t.Error("no node was reused in any self edit")
	}
}
