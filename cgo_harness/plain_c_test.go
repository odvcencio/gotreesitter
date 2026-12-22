//go:build linux && cgo && treesitter_c_parity

package cgoharness

import (
	"bufio"
	"crypto/sha256"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// plainC runs pure_c/plain_c.c, the plain C baseline, in a process of its own.
// C inside this test process is not a fair stand-in for a C program: there the
// runtime is position-independent code on a second thread, and fresh parses of
// six files took 3 to 24% longer.
type plainC struct {
	tb  testing.TB
	in  io.Writer
	out *bufio.Reader
}

// startPlainC starts the baseline with a grammar and the two texts of its edit
// session. The process ends with the test.
func startPlainC(tb testing.TB, grammar string, texts [2][]byte) *plainC {
	tb.Helper()
	library, function, err := cOracleGrammarLibrary(grammar)
	if err != nil {
		tb.Fatal(err)
	}
	command := exec.CommandContext(tb.Context(), buildPlainC(tb), library, function)
	command.Stderr = os.Stderr
	in, err := command.StdinPipe()
	if err != nil {
		tb.Fatal(err)
	}
	out, err := command.StdoutPipe()
	if err != nil {
		tb.Fatal(err)
	}
	if err := command.Start(); err != nil {
		tb.Fatal(err)
	}
	// The test's context has stopped the process by now, so Wait reports that.
	tb.Cleanup(func() { _ = command.Wait() })
	p := &plainC{tb: tb, in: in, out: bufio.NewReader(out)}
	p.must(fmt.Sprintf("texts %d %d", len(texts[0]), len(texts[1])), texts[0], texts[1])
	return p
}

// buildPlainC compiles the baseline and returns its path. It keeps the program
// beside the cached grammar libraries and compiles it again when the sources, the
// compiler or the flags change.
func buildPlainC(tb testing.TB) string {
	tb.Helper()
	driver := filepath.Join("pure_c", "plain_c.c")
	source, err := os.ReadFile(driver)
	if err != nil {
		tb.Fatal(err)
	}
	runtimeDir := filepath.Join("internal", "coracle")
	arguments := []string{
		"-std=c11", "-O3", "-DNDEBUG", "-D_POSIX_C_SOURCE=200112L", "-D_DEFAULT_SOURCE",
		"-I" + filepath.Join(runtimeDir, "include"), "-I" + filepath.Join(runtimeDir, "src"),
		driver, filepath.Join(runtimeDir, "src", "lib.c"), "-ldl",
	}
	compiler, version := cOracleCompilerIdentity()
	// The manifest holds the digest of every runtime source.
	key := sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s\n%q\n%s", source, compiler, version, arguments, sitter.SourceManifest()))
	directory := parityCRefState.buildCacheDir
	if directory == "" {
		directory = tb.TempDir()
	}
	path := filepath.Join(directory, fmt.Sprintf("plain_c-%x", key[:8]))
	if _, err := os.Stat(path); err == nil {
		return path
	}
	// Another process can build the same program, so publish it with a rename.
	built := fmt.Sprintf("%s.%d", path, os.Getpid())
	if err := runCommand("", "cc", append(arguments, "-o", built)...); err != nil {
		tb.Fatal(err)
	}
	if err := os.Rename(built, path); err != nil {
		tb.Fatal(err)
	}
	return path
}

// run sends one command with its data and returns the numbers in the answer.
func (p *plainC) run(command string, data ...[]byte) ([]int64, error) {
	if _, err := fmt.Fprintln(p.in, command); err != nil {
		return nil, fmt.Errorf("plain C %q: %w", command, err)
	}
	for _, bytes := range data {
		if _, err := p.in.Write(bytes); err != nil {
			return nil, fmt.Errorf("plain C %q: %w", command, err)
		}
	}
	line, err := p.out.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("plain C stopped during %q: %w", command, err)
	}
	answer := strings.Fields(line)
	if len(answer) == 0 || answer[0] != "ok" {
		return nil, fmt.Errorf("plain C %q: %s", command, strings.TrimSpace(line))
	}
	numbers := make([]int64, len(answer)-1)
	for i, text := range answer[1:] {
		if numbers[i], err = strconv.ParseInt(text, 10, 64); err != nil {
			return nil, fmt.Errorf("plain C %q: %w", command, err)
		}
	}
	return numbers, nil
}

func (p *plainC) must(command string, data ...[]byte) []int64 {
	p.tb.Helper()
	numbers, err := p.run(command, data...)
	if err != nil {
		p.tb.Fatal(err)
	}
	return numbers
}

// parse parses the first text and deletes the tree, count times.
func (p *plainC) parse(count int) time.Duration {
	p.tb.Helper()
	return time.Duration(p.must(fmt.Sprintf("parse %d", count))[0])
}

// open starts an edit session with a tree of the first text.
func (p *plainC) open() {
	p.tb.Helper()
	p.must("open")
}

// query compiles the query that a keystroke runs.
func (p *plainC) query(source string) error {
	_, err := p.run(fmt.Sprintf("query %d", len(source)), []byte(source))
	return err
}

// keystrokes switches the session's tree to the other text and runs the query on
// the new tree, count times. The edit turns the first text into the second. It
// returns the total times of both halves and what the last query found.
func (p *plainC) keystrokes(count int, edit gts.InputEdit) (edits, queries time.Duration, matches, captures int) {
	p.tb.Helper()
	answer := p.must(fmt.Sprintf("keystrokes %d %d %d %d %d %d %d %d %d %d", count,
		edit.StartByte, edit.OldEndByte, edit.NewEndByte,
		edit.StartPoint.Row, edit.StartPoint.Column,
		edit.OldEndPoint.Row, edit.OldEndPoint.Column,
		edit.NewEndPoint.Row, edit.NewEndPoint.Column))
	return time.Duration(answer[0]), time.Duration(answer[1]), int(answer[2]), int(answer[3])
}

// tree returns the digest of bindingNodes for the session's tree.
func (p *plainC) tree() int64 {
	p.tb.Helper()
	return p.must("tree")[0]
}

// matches returns the digest of bindingMatches for the session's tree.
func (p *plainC) matches() int64 {
	p.tb.Helper()
	return p.must("matches")[0]
}

// digest hashes a listing as plain_c.c does.
func digest(listing string) int64 {
	hash := fnv.New64a()
	_, _ = io.WriteString(hash, listing)
	return int64(hash.Sum64())
}

// TestPlainCAgreesWithTheBinding checks that both C baselines do the same work:
// the same trees after a parse and after edits, and the same query matches.
func TestPlainCAgreesWithTheBinding(t *testing.T) {
	// The edit adds an array element, so the texts have different trees and lengths.
	texts := [2][]byte{[]byte(`{"a": [1, 2, {"b": null}]}`), []byte(`{"a": [1, 3, 2, {"b": null}]}`)}
	edit := gts.InputEdit{
		StartByte: 10, OldEndByte: 10, NewEndByte: 13,
		StartPoint: gts.Point{Column: 10}, OldEndPoint: gts.Point{Column: 10}, NewEndPoint: gts.Point{Column: 13},
	}
	language, err := COracleLanguage("json")
	if err != nil {
		t.Fatal(err)
	}
	const text = "(pair key: (_) @key) (number) @number (null) @constant"
	query, queryErr := sitter.NewQuery(language, text)
	if queryErr != nil {
		t.Fatal(queryErr)
	}
	defer query.Close()
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(language); err != nil {
		t.Fatal(err)
	}
	var nodes, matches [2]string
	for i, text := range texts {
		tree := parser.Parse(text, nil)
		nodes[i], matches[i] = bindingNodes(tree), bindingMatches(query, tree, text)
		tree.Close()
	}
	if nodes[0] == nodes[1] || matches[0] == matches[1] {
		t.Fatal("the edit changes no node or no match, so this test cannot see a missed edit")
	}

	plain := startPlainC(t, "json", texts)
	if elapsed := plain.parse(3); elapsed <= 0 {
		t.Errorf("three parses took %v", elapsed)
	}
	if err := plain.query(text); err != nil {
		t.Fatal(err)
	}
	plain.open()
	agree := func(when string, text int) {
		t.Helper()
		if plain.tree() != digest(nodes[text]) {
			t.Errorf("%s, plain C has another tree than the binding:\n%s", when, nodes[text])
		}
		if plain.matches() != digest(matches[text]) {
			t.Errorf("%s, plain C has other matches than the binding:\n%s", when, matches[text])
		}
	}
	agree("after a parse", 0)
	// Each keystroke switches to the other text, so an odd count ends on the second one.
	for _, tc := range []struct{ count, text int }{{1, 1}, {1, 0}, {5, 1}} {
		edits, queries, found, _ := plain.keystrokes(tc.count, edit)
		if edits <= 0 || queries <= 0 {
			t.Errorf("%d keystrokes took %v and %v", tc.count, edits, queries)
		}
		if want := strings.Count(matches[tc.text], "\n"); found != want {
			t.Errorf("after %d keystrokes, plain C counted %d matches, want %d", tc.count, found, want)
		}
		agree(fmt.Sprintf("after %d keystrokes", tc.count), tc.text)
	}

	if err := startPlainC(t, "json", texts).query("(no_such_node) @x"); err == nil {
		t.Error("plain C accepted a query with an unknown node type")
	}

	// Reusing one plain C session for repeated texts, open, and query commands
	// must free prior allocations cleanly and keep answers matching.
	plain.must(fmt.Sprintf("texts %d %d", len(texts[0]), len(texts[1])), texts[0], texts[1])
	if err := plain.query(text); err != nil {
		t.Fatal(err)
	}
	plain.open()
	agree("after repeated texts/query/open", 0)
}
