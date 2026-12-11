package tablebuild

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/tablebuild/ref"
)

// Census is a parity census of this package against tree-sitter generate
// 0.27.1: for every grammar in a reference set (TABLEBUILD_REF, written by
// cgo_harness/docker/tablebuild_reference.sh), does the faithful table
// builder build exactly the tables the pinned generator writes to parser.c,
// sections L4 and L5, and, when they match, the same lex functions? It is a
// measurement tool: it changes no builder.
//
// One row per grammar is appended, tab-separated, to the file named by
// TABLEBUILD_CENSUS_OUT (only logged when that is empty):
//
//	<name>\t<result>\t<port records>\t<reference records>\t<detail>
//
// The result is equal, differs (the first differing record is in the
// detail), lex-differs (the tables match but checkLexAgainstC fails),
// build-error (the build or a helper failed before a result was reached) or,
// from the driver script, reference-error or census-crashed. A grammar that
// differs or fails to build is a census result, not a failure of this test
// beyond the failure the helper that stopped it already reported; the test
// itself fails only on an empty grammar list or a missing reference file.
//
// TABLEBUILD_CENSUS_GRAMMARS names the grammars, comma-separated; empty
// means every subfolder of TABLEBUILD_REF that holds src/grammar.json.
const (
	censusGrammarsEnv = "TABLEBUILD_CENSUS_GRAMMARS"
	censusOutEnv      = "TABLEBUILD_CENSUS_OUT"
)

func isL4OrL5(section string) bool { return isL4(section) || isL5(section) }

// censusDetail sanitizes a row detail: tabs and newlines become spaces and
// the result is cut to 400 bytes.
func censusDetail(detail string) string {
	detail = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(detail)
	if len(detail) > 400 {
		detail = detail[:400]
	}
	return detail
}

// censusRow formats one census row.
func censusRow(name, result string, portRecords, refRecords int, detail string) string {
	return fmt.Sprintf("%s\t%s\t%d\t%d\t%s", name, result, portRecords, refRecords, censusDetail(detail))
}

func censusFirstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// censusABI reads the ABI from the "abi <N>" line of a MANIFEST.
func censusABI(manifest []byte) (int, error) {
	for _, line := range strings.Split(string(manifest), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "abi" {
			n, err := strconv.Atoi(f[1])
			if err != nil {
				return 0, fmt.Errorf("MANIFEST abi %q: %v", f[1], err)
			}
			return n, nil
		}
	}
	return 0, fmt.Errorf("MANIFEST has no abi line")
}

// censusGrammarNames returns TABLEBUILD_CENSUS_GRAMMARS, or every subfolder
// of root that holds src/grammar.json, sorted.
func censusGrammarNames(root string) ([]string, error) {
	if env := os.Getenv(censusGrammarsEnv); env != "" {
		var names []string
		for _, name := range strings.Split(env, ",") {
			if name = strings.TrimSpace(name); name != "" {
				names = append(names, name)
			}
		}
		return names, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, e.Name(), "src", "grammar.json")); err == nil {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

func TestCensus(t *testing.T) {
	root := os.Getenv(l2RefEnv)
	if root == "" {
		t.Skip("TABLEBUILD_REF is not set: no reference set to census against")
	}
	names, err := censusGrammarNames(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) == 0 {
		t.Fatalf("no grammars to census: TABLEBUILD_CENSUS_GRAMMARS is empty and no subfolder of %s holds src/grammar.json", root)
	}
	out := os.Getenv(censusOutEnv)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			result := "build-error"
			detail := ""
			portCount, refCount := 0, 0
			// One row per grammar, also when a helper stops the subtest
			// with t.Fatal (the deferred function still runs) or panics.
			defer func() {
				if r := recover(); r != nil {
					t.Logf("census %s: panic: %v", name, r)
					detail = censusFirstLine(fmt.Sprint(r))
					if result == "" {
						result = "build-error"
					}
				}
				if result == "" {
					result = "build-error"
				}
				row := censusRow(name, result, portCount, refCount, detail)
				if out == "" {
					t.Logf("%s", row)
					return
				}
				f, err := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
				if err != nil {
					t.Logf("census %s: %v", name, err)
					return
				}
				fmt.Fprintln(f, row)
				f.Close()
			}()

			grammarJSON, err := os.ReadFile(filepath.Join(root, name, "src", "grammar.json"))
			if err != nil {
				detail = censusFirstLine(err.Error())
				t.Fatal(err)
			}
			manifest, err := os.ReadFile(filepath.Join(root, name, "MANIFEST"))
			if err != nil {
				detail = censusFirstLine(err.Error())
				t.Fatal(err)
			}
			abi, err := censusABI(manifest)
			if err != nil {
				detail = censusFirstLine(err.Error())
				t.Fatal(err)
			}

			b := newL5Build(t, name, grammarJSON, abi)
			symbolMap := make([]int, len(b.layout.SymbolMap))
			for i, s := range b.layout.SymbolMap {
				symbolMap[i] = int(s)
			}
			// parser.c steps at the end of input through "if (eof)" and also
			// through an ADVANCE_MAP entry for 0; cmd/ts2go reads both into
			// LexState.EOF. LanguageExactEOF writes the same, so the census
			// compares it. plainGaps counts the lex states where the plain
			// Language (BuildLanguage) leaves EOF unset or different.
			exact, err := b.layout.LanguageExactEOF(name)
			if err != nil {
				detail = censusFirstLine(err.Error())
				t.Fatalf("exact EOF language: %v", err)
			}
			plainGaps := 0
			for i := range exact.LexStates {
				if i >= len(b.lang.LexStates) || b.lang.LexStates[i].EOF != exact.LexStates[i].EOF {
					plainGaps++
				}
			}
			exact.LexModes = b.lang.LexModes
			lines, err := ref.LanguageRecords(exact, ref.Extra{SymbolMap: symbolMap, MaxAliasSequenceLength: -1}, "L4")
			if err != nil {
				detail = censusFirstLine(err.Error())
				t.Fatalf("records: %v", err)
			}
			port := ref.Without(lines, func(s string) bool { return !isL4OrL5(s) })
			portCount = len(port)

			refLines := ref.Without(layerReference(t, root, name, grammarJSON, "parser.c", "L4"), func(s string) bool { return !isL4OrL5(s) })
			refCount = len(refLines)

			d := ref.Compare(port, refLines)
			if d != nil {
				result = "differs"
				detail = fmt.Sprintf("differing records %d | plain-eof-gaps=%d | %s | %d | %d | %s | %s", censusDifferingRecords(port, refLines), plainGaps, d.Section, d.Index, d.Field, d.PortField, d.RefField)
				return
			}

			result = "lex-differs"
			detail = "checkLexAgainstC failed"
			checkLexAgainstC(t, b.layout, filepath.Join(root, name))
			if t.Failed() {
				return
			}
			result = "equal"
			detail = fmt.Sprintf("plain-eof-gaps=%d", plainGaps)
		})
	}
}

// censusDifferingRecords counts the records that differ between port and
// reference, section by section and position by position; a record that one
// side lacks counts as differing.
func censusDifferingRecords(port, refLines []string) int {
	p, r := ref.Sections(port), ref.Sections(refLines)
	n := 0
	for sec, pl := range p {
		rl := r[sec]
		for i := range pl {
			if i >= len(rl) || pl[i] != rl[i] {
				n++
			}
		}
		if len(rl) > len(pl) {
			n += len(rl) - len(pl)
		}
	}
	for sec, rl := range r {
		if _, ok := p[sec]; !ok {
			n += len(rl)
		}
	}
	return n
}

func TestCensusRowFormat(t *testing.T) {
	cases := []struct {
		name, result, detail string
		port, ref            int
		want                 []string
	}{
		{"go", "equal", "", 12, 12, []string{"go", "equal", "12", "12", ""}},
		{"json", "differs", "L4 symbol | 3 | 1 | a | b", 5, 6, []string{"json", "differs", "5", "6", "L4 symbol | 3 | 1 | a | b"}},
		{"x", "build-error", "a\tb\nc\rd", 0, 0, []string{"x", "build-error", "0", "0", "a b c d"}},
	}
	for _, c := range cases {
		fields := strings.Split(censusRow(c.name, c.result, c.port, c.ref, c.detail), "\t")
		if len(fields) != len(c.want) {
			t.Errorf("row for %s: got %d fields %q, want %d", c.name, len(fields), fields, len(c.want))
			continue
		}
		for i := range c.want {
			if fields[i] != c.want[i] {
				t.Errorf("row for %s field %d: got %q, want %q", c.name, i, fields[i], c.want[i])
			}
		}
	}

	// Tabs and newlines are replaced, then the detail is cut to 400 bytes.
	detail := "a\tb\nc" + strings.Repeat("x", 500)
	fields := strings.Split(censusRow("go", "differs", 1, 2, detail), "\t")
	if len(fields) != 5 {
		t.Fatalf("long detail: got %d fields, want 5", len(fields))
	}
	if len(fields[4]) != 400 {
		t.Errorf("long detail: got %d bytes, want 400", len(fields[4]))
	}
	if want := "a b c" + strings.Repeat("x", 395); fields[4] != want {
		t.Errorf("long detail: got %q..., want %q...", fields[4][:20], want[:20])
	}
	if strings.ContainsAny(fields[4], "\t\n\r") {
		t.Errorf("long detail: still holds a tab or newline: %q", fields[4][:20])
	}
}
