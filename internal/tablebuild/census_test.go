package tablebuild

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter/internal/lexexact"
	"github.com/odvcencio/gotreesitter/internal/tablebuild/ref"
)

// Census is a parity census of this package against tree-sitter generate
// 0.27.1: for every grammar in a reference set (TABLEBUILD_REF, written by
// cgo_harness/docker/tablebuild_reference.sh), does the faithful table
// builder build exactly the tables the pinned generator writes to parser.c,
// layers L1, L2, L4 and L5 (see package ref), and, when they match, the same
// lex functions? It is a
// measurement tool: it changes no builder.
//
// One row per grammar is appended, tab-separated, to the file named by
// TABLEBUILD_CENSUS_OUT (only logged when that is empty):
//
//	<name>\t<result>\t<port records>\t<reference records>\t<detail>
//
// The result is equal, differs (the first differing record is in the
// detail), lex-differs (the tables match but censusCheckLexAgainstC
// returns a difference, which does not fail this test), build-error (the
// build or a helper failed before a result was reached) or, from the
// driver script, reference-error or census-crashed. A grammar that
// differs or fails to build is a census result, not a failure of this test
// beyond the failure the helper that stopped it already reported; the test
// itself fails only on an empty grammar list or a missing reference file.
//
// TABLEBUILD_CENSUS_GRAMMARS names the grammars, comma-separated; empty
// means every subfolder of TABLEBUILD_REF that holds src/grammar.json.
//
// When tree-sitter generate itself rejects a grammar, the reference script
// keeps the pinned src/grammar.json, the ABI in MANIFEST and the
// generator's message in generator-error.txt. TestCensusPortOnly then runs
// only the port build on that grammar.json and rows both-reject (the port
// errors too; both messages are in the detail, port first) or port-accepts
// (the port builds what the generator rejects; the detail is the
// generator's message). The generator's message may instead be supplied
// with TABLEBUILD_CENSUS_GENERATOR_ERROR.
const (
	censusGrammarsEnv       = "TABLEBUILD_CENSUS_GRAMMARS"
	censusOutEnv            = "TABLEBUILD_CENSUS_OUT"
	censusGeneratorErrorEnv = "TABLEBUILD_CENSUS_GENERATOR_ERROR"
	// censusGeneratorErrorFile is the file tablebuild_reference.sh writes
	// into a reference set whose main generator run failed.
	censusGeneratorErrorFile = "generator-error.txt"
)

// inCensus reports whether the census compares a section: the symbols, alias
// sequences, field maps, alias map and supertypes (L1), their numbering (L2),
// the parse tables (L4) and the lexers (L5).
func inCensus(section string) bool {
	return strings.HasPrefix(section, "L1 ") || isL2(section) || isL4(section) || isL5(section)
}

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

// censusWriteRow appends one formatted row to out, or logs it when out is
// empty.
func censusWriteRow(t testing.TB, out, row string) {
	t.Helper()
	if out == "" {
		t.Logf("%s", row)
		return
	}
	f, err := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Logf("census row: %v", err)
		return
	}
	fmt.Fprintln(f, row)
	f.Close()
}

// censusPanicError is a panic recovered by censusPortBuild. It is a crash
// of the port, not evidence that the port rejected the grammar the way the
// generator did, so censusPortOnlyResult never rows it both-reject.
type censusPanicError struct{ value any }

func (e *censusPanicError) Error() string { return fmt.Sprintf("panic: %v", e.value) }

// censusInfrastructureError marks a failure of the census machinery around
// the port build (a missing file, a failed helper, a timeout), as opposed
// to an ordinary error from building the grammar's tables. Like a panic it
// must never be rowed both-reject.
type censusInfrastructureError struct{ err error }

func (e *censusInfrastructureError) Error() string {
	if e.err == nil {
		return "infrastructure: unknown failure"
	}
	return "infrastructure: " + e.err.Error()
}

func (e *censusInfrastructureError) Unwrap() error { return e.err }

// censusPortBuild is newL5Build with its steps returning errors instead of
// calling t.Fatalf, so a census row can carry the failure text (for example
// a size-limit error from buildRawTables or finishTables) instead of an
// empty detail. A panic from a build step is likewise turned into a
// censusPanicError, so it can be told apart from a grammar rejection.
// The port's Language writes C's end-of-input step (since #2008), which is
// what cmd/ts2go reads from parser.c.
func censusPortBuild(name string, grammarJSON []byte, abi int) (b *l5Build, err error) {
	defer func() {
		if r := recover(); r != nil {
			b = nil
			err = &censusPanicError{value: r}
		}
	}()
	start := time.Now()
	g, err := Prepare(grammarJSON)
	if err != nil {
		return nil, fmt.Errorf("prepare: %w", err)
	}
	info, err := GetVariableInfo(g.Syntax, g.Lex, g.DefaultAliases)
	if err != nil {
		return nil, fmt.Errorf("variable info: %w", err)
	}
	raw, err := buildRawTables(g, info, ascendingVariables)
	if err != nil {
		return nil, fmt.Errorf("build: %w", err)
	}
	search := time.Since(start)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	passStart := time.Now()
	tables, err := finishTables(g, raw, OptMergeStates)
	if err != nil {
		return nil, fmt.Errorf("tables: %w", err)
	}
	layout, err := RenderTables(tables, g, GetSupertypeSymbolMap(g.Syntax, g.DefaultAliases, info), abi)
	if err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	lang, err := layout.Language(name)
	if err != nil {
		return nil, fmt.Errorf("language: %w", err)
	}
	passes := time.Since(passStart)
	runtime.ReadMemStats(&after)
	return &l5Build{tables: tables, layout: layout, lang: lang, search: search, passes: passes, allocated: after.TotalAlloc - before.TotalAlloc}, nil
}

// censusPortBuildFn is censusPortBuild. Tests replace it to force a panic
// on the censusOneGrammar path.
var censusPortBuildFn = censusPortBuild

// censusLayerReference is layerReference with its steps returning errors
// instead of calling t.Fatal, for the same reason as censusPortBuild.
func censusLayerReference(root, name string, grammarJSON []byte, file, tables string) ([]string, error) {
	dir := filepath.Join(root, name)
	refJSON, err := os.ReadFile(filepath.Join(dir, "src", "grammar.json"))
	if err != nil {
		return nil, err
	}
	if string(refJSON) != string(grammarJSON) {
		return nil, fmt.Errorf("grammar.json differs from %s", filepath.Join(dir, "src", "grammar.json"))
	}
	tmpDir, err := os.MkdirTemp("", "census-layer-reference-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	out := filepath.Join(tmpDir, "records.txt")
	args := []string{"-input", filepath.Join(dir, file), "-name", name, "-tablebuild-records", out, "-tablebuild-tables", tables}
	var cmd *exec.Cmd
	if bin := os.Getenv(l2TS2GoEnv); bin != "" {
		cmd = exec.Command(bin, args...)
	} else {
		cmd = exec.Command("go", append([]string{"run", "./cmd/ts2go"}, args...)...)
		cmd.Dir = filepath.Join("..", "..")
	}
	if b, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("ts2go: %v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"), nil
}

// censusGeneratorError returns the pinned generator's rejection message for
// a grammar: its generator-error.txt, or TABLEBUILD_CENSUS_GENERATOR_ERROR
// when that file is absent or empty.
func censusGeneratorError(root, name string) string {
	if b, err := os.ReadFile(filepath.Join(root, name, censusGeneratorErrorFile)); err == nil {
		if msg := strings.TrimSpace(string(b)); msg != "" {
			return msg
		}
	}
	return strings.TrimSpace(os.Getenv(censusGeneratorErrorEnv))
}

// censusPortOnlyResult classifies a port-only run against a generator
// rejection: both-reject carries the port's message first, then the
// generator's; port-accepts carries only the generator's. Only an
// ordinary port error rows both-reject: a recovered panic rows
// census-crashed and an infrastructure failure rows build-error, because
// neither is evidence that the port rejected the grammar. A
// generator-panic marker (the "generator-panic: " prefix
// tablebuild_reference.sh writes when the generator panics, exit 101)
// rows both-reject only when the port error is a *GeneratorPanicError;
// any other port error rows census-crashed, so it fails strict.
func censusPortOnlyResult(generatorError string, portErr error) (string, string) {
	generatorError = strings.TrimSpace(generatorError)
	generatorPanicked := strings.HasPrefix(generatorError, "generator-panic:")
	if portErr != nil {
		detail := strings.TrimSpace(censusFirstLine(portErr.Error()))
		if generatorError != "" {
			detail += " | " + generatorError
		}
		var genPanicErr *GeneratorPanicError
		if generatorPanicked && errors.As(portErr, &genPanicErr) {
			return "both-reject", detail
		}
		var panicErr *censusPanicError
		if errors.As(portErr, &panicErr) || strings.HasPrefix(detail, "panic:") {
			return "census-crashed", detail
		}
		if censusIsInfrastructureError(portErr) {
			return "build-error", detail
		}
		if generatorPanicked {
			return "census-crashed", detail
		}
		return "both-reject", detail
	}
	return "port-accepts", generatorError
}

// censusIsInfrastructureError reports whether err is a failure of the
// census machinery (a missing or unreadable file, a helper process that
// failed or timed out) rather than the port rejecting a grammar.
func censusIsInfrastructureError(err error) bool {
	var infraErr *censusInfrastructureError
	if errors.As(err, &infraErr) {
		return true
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return true
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		return true
	}
	var syscallErr *os.SyscallError
	if errors.As(err, &syscallErr) {
		return true
	}
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr)
}

// censusCheckLexAgainstC compares the port's lex functions with those of
// <dir>/parser.c, as checkLexAgainstC (l5_test.go) does for the L5 test,
// but returns a genuine difference as detail instead of reporting it
// through t.Errorf. TestCensus rows that detail as lex-differs without
// failing the test, so the census driver publishes lex-differs rather
// than discarding the row and publishing census-crashed for a nonzero
// exit. A reference that cannot be read or parsed is an infrastructure
// error (err non-nil, detail empty), which the caller rows as
// build-error. The first difference found is returned.
func censusCheckLexAgainstC(layout *Layout, dir string) (string, error) {
	pc, err := os.ReadFile(filepath.Join(dir, "parser.c"))
	if err != nil {
		return "", err
	}
	ph, err := os.ReadFile(filepath.Join(dir, "tree_sitter", "parser.h"))
	if err != nil {
		return "", err
	}
	src, err := lexexact.Parse(rePragma.ReplaceAllString(string(pc), ""), string(ph))
	if err != nil {
		return "", fmt.Errorf("lexexact.Parse: %w", err)
	}
	want, err := lexexact.BuildUnchecked(src, string(pc))
	if err != nil {
		return "", fmt.Errorf("lexexact.BuildUnchecked: %w", err)
	}
	got := layout.LexExact()
	if got == nil {
		return "the port has no lex functions", nil
	}
	for _, fn := range []struct {
		name      string
		port      []LexState
		got, want *lexexact.Func
		c         *lexexact.Lexer
	}{
		{"ts_lex", layout.MainLex, &got.Main, &want.Main, src.Main},
		{"ts_lex_keywords", layout.KeywordLex, &got.Keyword, &want.Keyword, src.Keyword},
	} {
		if len(fn.got.Accept) != len(fn.want.Accept) {
			return fmt.Sprintf("%s: %d states, C %d", fn.name, len(fn.got.Accept), len(fn.want.Accept)), nil
		}
		for i := range fn.got.Accept {
			if fn.got.Accept[i] != fn.want.Accept[i] || fn.got.OnEOF[i] != fn.want.OnEOF[i] || fn.got.OnInvalid[i] != fn.want.OnInvalid[i] {
				return fmt.Sprintf("%s state %d: accept, end-of-input step, invalid-input step: port %d %d %d, C %d %d %d", fn.name, i,
					fn.got.Accept[i], fn.got.OnEOF[i], fn.got.OnInvalid[i], fn.want.Accept[i], fn.want.OnEOF[i], fn.want.OnInvalid[i]), nil
			}
		}
		if fn.c == nil {
			if len(fn.port) > 0 {
				return fmt.Sprintf("%s: the port has %d states, parser.c has no such function", fn.name, len(fn.port)), nil
			}
			continue
		}
		blob := make([][]lexexact.Transition, len(fn.port))
		for i, st := range fn.port {
			for _, r := range st.Ranges {
				blob[i] = append(blob[i], lexexact.Transition{Lo: rune(r.Lo), Hi: rune(r.Hi), Next: int(r.Target), Skip: r.Skip})
			}
		}
		if err := fn.c.CheckTransitions(blob); err != nil {
			return fmt.Sprintf("%s: the port's ranges differ from parser.c: %v", fn.name, err), nil
		}
	}
	return "", nil
}

// censusCompareRecords classifies the port and reference record lists. An
// empty list on either side is a build-error, not equal: a change that
// empties both lists (for example the prefixes inCensus filters on) must not
// row equal after comparing no records.
func censusCompareRecords(port, refLines []string) (string, string) {
	if len(port) == 0 || len(refLines) == 0 {
		return "build-error", "no records compared"
	}
	d := ref.Compare(port, refLines)
	if d != nil {
		return "differs", fmt.Sprintf("differing records %d | %s | %d | %d | %s | %s", censusDifferingRecords(port, refLines), d.Section, d.Index, d.Field, d.PortField, d.RefField)
	}
	return "equal", ""
}

// censusOneGrammar runs the per-grammar census of TestCensus and returns
// its row fields. It never calls t.Fatal: an ordinary censusPortBuild
// error (a size-limit error, a Language-fit error, a prepare error) is
// build-error with the first error line as detail, and so is an
// infrastructure failure (a missing grammar.json, MANIFEST or abi line, a
// ts2go exec failure, an unreadable parser.c or parser.h, a lexexact
// error). A censusPanicError from censusPortBuild, and any panic
// recovered here, is census-crashed with the panic text. The caller
// writes the row and returns without failing the test, so the driver
// publishes the row instead of discarding it for a nonzero go test exit.
func censusOneGrammar(root, name string) (result, detail string, portCount, refCount int) {
	result = "build-error"
	defer func() {
		if r := recover(); r != nil {
			result = "census-crashed"
			detail = censusFirstLine(fmt.Sprintf("panic: %v", r))
		}
	}()
	grammarJSON, err := os.ReadFile(filepath.Join(root, name, "src", "grammar.json"))
	if err != nil {
		detail = censusFirstLine(err.Error())
		return result, detail, portCount, refCount
	}
	manifest, err := os.ReadFile(filepath.Join(root, name, "MANIFEST"))
	if err != nil {
		detail = censusFirstLine(err.Error())
		return result, detail, portCount, refCount
	}
	abi, err := censusABI(manifest)
	if err != nil {
		detail = censusFirstLine(err.Error())
		return result, detail, portCount, refCount
	}
	b, err := censusPortBuildFn(name, grammarJSON, abi)
	if err != nil {
		detail = censusFirstLine(err.Error())
		var panicErr *censusPanicError
		if errors.As(err, &panicErr) {
			result = "census-crashed"
		}
		return result, detail, portCount, refCount
	}
	symbolMap := make([]int, len(b.layout.SymbolMap))
	for i, s := range b.layout.SymbolMap {
		symbolMap[i] = int(s)
	}
	// The port's Language writes C's end-of-input step (since #2008),
	// which is what cmd/ts2go reads from parser.c, so the census
	// compares b.lang directly.
	lines, err := ref.LanguageRecords(b.lang, ref.Extra{SymbolMap: symbolMap, MaxAliasSequenceLength: b.layout.MaxAliasSequenceLength}, "L4")
	if err != nil {
		detail = censusFirstLine(err.Error())
		return result, detail, portCount, refCount
	}
	port := ref.Without(lines, func(s string) bool { return !inCensus(s) })
	portCount = len(port)

	allRefLines, err := censusLayerReference(root, name, grammarJSON, "parser.c", "L4")
	if err != nil {
		detail = censusFirstLine(err.Error())
		return result, detail, portCount, refCount
	}
	refLines := ref.Without(allRefLines, func(s string) bool { return !inCensus(s) })
	refCount = len(refLines)

	result, detail = censusCompareRecords(port, refLines)
	if result != "equal" {
		return result, detail, portCount, refCount
	}

	lexDetail, lexErr := censusCheckLexAgainstC(b.layout, filepath.Join(root, name))
	if lexErr != nil {
		detail = censusFirstLine(lexErr.Error())
		return "build-error", detail, portCount, refCount
	}
	if lexDetail != "" {
		return "lex-differs", lexDetail, portCount, refCount
	}
	return "equal", "", portCount, refCount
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
			result, detail, portCount, refCount := "", "", 0, 0
			// One row per grammar, also when a helper panics.
			defer func() {
				if r := recover(); r != nil {
					t.Logf("census %s: panic: %v", name, r)
					result = "census-crashed"
					detail = censusFirstLine(fmt.Sprintf("panic: %v", r))
				}
				if result == "" {
					result = "build-error"
				}
				censusWriteRow(t, out, censusRow(name, result, portCount, refCount, detail))
			}()
			result, detail, portCount, refCount = censusOneGrammar(root, name)
		})
	}
}

// censusPortOnlyOne runs the per-grammar body of TestCensusPortOnly and
// returns its row result and detail. It never calls t.Fatal: a missing
// grammar.json, MANIFEST or abi line stays a build-error row, as in
// censusOneGrammar, and a panic recovered here is census-crashed.
func censusPortOnlyOne(root, name string) (result, detail string) {
	result = "build-error"
	defer func() {
		if r := recover(); r != nil {
			result = "census-crashed"
			detail = censusFirstLine(fmt.Sprintf("panic: %v", r))
		}
	}()
	grammarJSON, err := os.ReadFile(filepath.Join(root, name, "src", "grammar.json"))
	if err != nil {
		detail = censusFirstLine(err.Error())
		return result, detail
	}
	manifest, err := os.ReadFile(filepath.Join(root, name, "MANIFEST"))
	if err != nil {
		detail = censusFirstLine(err.Error())
		return result, detail
	}
	abi, err := censusABI(manifest)
	if err != nil {
		detail = censusFirstLine(err.Error())
		return result, detail
	}
	_, portErr := censusPortBuildFn(name, grammarJSON, abi)
	// censusGeneratorError returns the generator-error.txt content,
	// including its "generator-panic: " prefix when the generator
	// panicked; censusPortOnlyResult reads that prefix.
	return censusPortOnlyResult(censusGeneratorError(root, name), portErr)
}

// TestCensusPortOnly runs only the port build (the censusPortBuild path,
// as newL5Build) on the pinned grammar.json of each named grammar and rows
// both-reject or port-accepts against the generator's recorded rejection
// (generator-error.txt, see censusGeneratorError). It is the census driver's
// fallback for a grammar the pinned generator itself rejects; it needs no
// parser.c. Missing grammar.json, MANIFEST or ABI lines stay build-error
// rows, as in TestCensus.
func TestCensusPortOnly(t *testing.T) {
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
			result, detail := "", ""
			defer func() {
				if r := recover(); r != nil {
					t.Logf("census %s: panic: %v", name, r)
					result = "census-crashed"
					detail = censusFirstLine(fmt.Sprintf("panic: %v", r))
				}
				if result == "" {
					result = "build-error"
				}
				censusWriteRow(t, out, censusRow(name, result, 0, 0, detail))
			}()
			result, detail = censusPortOnlyOne(root, name)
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

func TestCensusPortOnlyResult_BothRejectPortFirst(t *testing.T) {
	result, detail := censusPortOnlyResult("generator boom", errors.New("prepare: bad grammar"))
	if result != "both-reject" {
		t.Errorf("result: got %q, want both-reject", result)
	}
	if want := "prepare: bad grammar | generator boom"; detail != want {
		t.Errorf("detail: got %q, want %q", detail, want)
	}
	result, detail = censusPortOnlyResult("", errors.New("build: too large"))
	if result != "both-reject" || detail != "build: too large" {
		t.Errorf("no generator message: got %q %q, want both-reject %q", result, detail, "build: too large")
	}
}

func TestCensusPortOnlyResult_PortAcceptsUsesGeneratorMessage(t *testing.T) {
	result, detail := censusPortOnlyResult("generator boom\nsecond line", nil)
	if result != "port-accepts" {
		t.Errorf("result: got %q, want port-accepts", result)
	}
	if detail == "" || !strings.HasPrefix(detail, "generator boom") {
		t.Errorf("detail: got %q, want the generator message", detail)
	}
}

func TestCensusPortOnlyResultRejectsPanic(t *testing.T) {
	result, detail := censusPortOnlyResult("generator boom", errors.New("panic: index out of range"))
	if result != "census-crashed" {
		t.Errorf("result: got %q, want census-crashed (a panic is not a grammar rejection)", result)
	}
	if want := "panic: index out of range | generator boom"; detail != want {
		t.Errorf("detail: got %q, want %q", detail, want)
	}
	for _, err := range []error{
		&censusPanicError{value: "index out of range"},
		fmt.Errorf("build: %w", &censusPanicError{value: "boom"}),
	} {
		result, _ := censusPortOnlyResult("generator boom", err)
		if result != "census-crashed" {
			t.Errorf("error %v: got %q, want census-crashed", err, result)
		}
	}
}

func TestCensusPortOnlyResultRejectsInfrastructure(t *testing.T) {
	cases := []error{
		fmt.Errorf("read grammar.json: %w", os.ErrNotExist),
		&os.PathError{Op: "open", Path: "grammar.json", Err: os.ErrNotExist},
		&censusInfrastructureError{err: errors.New("exec ts2go: no such file")},
		fmt.Errorf("render: %w", context.DeadlineExceeded),
	}
	for _, err := range cases {
		result, _ := censusPortOnlyResult("generator boom", err)
		if result != "build-error" {
			t.Errorf("error %v: got %q, want build-error (infrastructure is not a grammar rejection)", err, result)
		}
	}
}

// FU-029: a generator-panic marker rows both-reject only when the port
// error is a *GeneratorPanicError; an ordinary port error must not row
// both-reject (it must fail strict).
func TestCensusPortOnlyResultGeneratorPanicMarker(t *testing.T) {
	const panicMarker = "generator-panic: thread 'main' panicked at crates/generate/src/lib.rs:1:1: index out of range"
	result, _ := censusPortOnlyResult(panicMarker, errors.New("prepare: bad grammar"))
	if result == "both-reject" {
		t.Errorf("ordinary error with generator-panic marker: got both-reject, want a strict-failing result")
	}
	if result != "census-crashed" {
		t.Errorf("ordinary error with generator-panic marker: got %q, want census-crashed", result)
	}
	result, _ = censusPortOnlyResult(panicMarker, fmt.Errorf("build: %w", &GeneratorPanicError{What: "index out of range"}))
	if result != "both-reject" {
		t.Errorf("GeneratorPanicError with generator-panic marker: got %q, want both-reject", result)
	}
	result, _ = censusPortOnlyResult(panicMarker, nil)
	if result != "port-accepts" {
		t.Errorf("no port error with generator-panic marker: got %q, want port-accepts", result)
	}
}

// FU-030: doc.go must name each measured inline-budget value instead of
// listing them only by position, and its budget table must follow
// allBudgets order.
func TestDocBudgetTableNamesMeasuredValues(t *testing.T) {
	b, err := os.ReadFile("doc.go")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, want := range []string{
		"production steps built by inlining 705",
		"production steps held while inlining one step of one production 12",
		"steps of the inline work list 2,319",
		"steps compared while removing redundant default aliases 173",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("doc.go does not name measured value %q", want)
		}
	}
	for _, unwanted := range []string{"The first two equal", "values reached are 705, 12"} {
		if strings.Contains(doc, unwanted) {
			t.Errorf("doc.go still contains positional measured-values prose %q", unwanted)
		}
	}
	last := 0
	for _, budget := range allBudgets {
		i := strings.Index(doc[last:], budget.what)
		if i < 0 {
			t.Errorf("doc.go budget table missing %q in allBudgets order", budget.what)
			break
		}
		last += i + len(budget.what)
	}
}

func TestCensusPortBuild_InvalidGrammarReturnsError(t *testing.T) {
	b, err := censusPortBuild("bad", []byte("{"), 14)
	if err == nil {
		t.Fatalf("censusPortBuild on invalid grammar.json: got build %v, want an error", b)
	}
	if !strings.HasPrefix(err.Error(), "prepare:") {
		t.Errorf("error: got %q, want a prepare: failure (the text a build-error row carries)", err)
	}
	if b != nil {
		t.Errorf("build: got %v, want nil on error", b)
	}
}

func TestCensusLayerReference_MissingParserReturnsError(t *testing.T) {
	root := t.TempDir()
	srcDir := filepath.Join(root, "badgrammar", "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	grammarJSON := []byte("{}")
	if err := os.WriteFile(filepath.Join(srcDir, "grammar.json"), grammarJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	// A nonexistent ts2go fails at exec instead of doing any real work.
	t.Setenv(l2TS2GoEnv, filepath.Join(t.TempDir(), "no-ts2go"))
	lines, err := censusLayerReference(root, "badgrammar", grammarJSON, "parser.c", "L4")
	if err == nil {
		t.Fatalf("censusLayerReference without parser.c: got %d lines, want an error", len(lines))
	}
	if !strings.Contains(err.Error(), "ts2go:") {
		t.Errorf("error: got %q, want the ts2go failure text a build-error row carries", err)
	}
}

func TestCensusABI_AbiPinnedLine(t *testing.T) {
	// --min-abi rewrites the ABI a grammar is generated and built at; the
	// abi-pinned line only records the pinned parser.c's own ABI.
	abi, err := censusABI([]byte("grammar sql\nabi 14\nabi-pinned 13\n"))
	if err != nil {
		t.Fatal(err)
	}
	if abi != 14 {
		t.Errorf("abi: got %d, want 14", abi)
	}
	if _, err := censusABI([]byte("abi-pinned 13\n")); err == nil {
		t.Errorf("abi-pinned alone: got no error, want a missing abi line")
	}
}

// censusLexParserC is a minimal parser.c with a two-state ts_lex: state 0
// advances to state 1 on 'a', state 1 accepts sym_a.
const censusLexParserC = `#include "tree_sitter/parser.h"
enum ts_symbol_identifiers {
  sym_end = 0,
  sym_a = 1,
};
static bool ts_lex(TSLexer *lexer, TSStateId state) {
  START_LEXER();
  eof = lexer->eof(lexer);
  switch (state) {
    case 0:
      if (lookahead == 'a') ADVANCE(1);
      END_STATE();
    case 1:
      ACCEPT_TOKEN(sym_a);
      END_STATE();
    default:
      return false;
  }
}
`

func writeCensusLexRef(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "tree_sitter"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "parser.c"), []byte(censusLexParserC), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tree_sitter", "parser.h"), []byte(lexexact.StandardHeader), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCensusCheckLexAgainstC_GenuineMismatchReturnsDetail(t *testing.T) {
	dir := t.TempDir()
	writeCensusLexRef(t, dir)
	// One port state against the reference's two: a genuine lexer
	// difference, returned as detail without failing the census test.
	layout := &Layout{MainLex: []LexState{{}}}
	detail, err := censusCheckLexAgainstC(layout, dir)
	if err != nil {
		t.Fatalf("genuine mismatch: got infrastructure error %v, want a returned detail", err)
	}
	if detail == "" {
		t.Fatalf("genuine mismatch: got no detail, want the first difference")
	}
	if !strings.Contains(detail, "ts_lex") {
		t.Errorf("detail: got %q, want it to name ts_lex", detail)
	}
}

func TestCensusCheckLexAgainstC_MissingReferenceIsInfrastructureError(t *testing.T) {
	layout := &Layout{MainLex: []LexState{{}}}
	detail, err := censusCheckLexAgainstC(layout, t.TempDir())
	if err == nil {
		t.Fatalf("missing parser.c: got detail %q and no error, want an infrastructure error", detail)
	}
	if detail != "" {
		t.Errorf("missing parser.c: got detail %q, want none alongside the error", detail)
	}
}

func TestCensusCheckLexAgainstC_EqualAndRangeMismatch(t *testing.T) {
	dir := t.TempDir()
	writeCensusLexRef(t, dir)
	src, err := lexexact.Parse(censusLexParserC, lexexact.StandardHeader)
	if err != nil {
		t.Fatal(err)
	}
	want, err := lexexact.BuildUnchecked(src, censusLexParserC)
	if err != nil {
		t.Fatal(err)
	}
	states := make([]LexState, len(want.Main.Accept))
	for i := range states {
		states[i] = LexState{Accept: want.Main.Accept[i], OnEOF: want.Main.OnEOF[i], OnInvalid: want.Main.OnInvalid[i]}
	}
	states[0].Ranges = []lexexact.Range{{Lo: 'a', Hi: 'a', Target: 1}}
	detail, err := censusCheckLexAgainstC(&Layout{MainLex: states}, dir)
	if err != nil || detail != "" {
		t.Fatalf("equal lex functions: got detail %q, err %v, want no difference", detail, err)
	}
	states[0].Ranges = nil
	detail, err = censusCheckLexAgainstC(&Layout{MainLex: states}, dir)
	if err != nil {
		t.Fatalf("range mismatch: got infrastructure error %v, want a returned detail", err)
	}
	if !strings.Contains(detail, "ranges differ") {
		t.Errorf("range mismatch: got detail %q, want a ranges-differ detail", detail)
	}
}

func writeCensusGrammarRef(t *testing.T, root, name, grammarJSON string) {
	t.Helper()
	dir := filepath.Join(root, name, "src")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "grammar.json"), []byte(grammarJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name, "MANIFEST"), []byte("abi 14\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCensusOneGrammar_BuildErrorKeepsPortDetail(t *testing.T) {
	root := t.TempDir()
	writeCensusGrammarRef(t, root, "json", "{")
	result, detail, portCount, refCount := censusOneGrammar(root, "json")
	if result != "build-error" {
		t.Fatalf("result: got %q, want build-error", result)
	}
	if !strings.HasPrefix(detail, "prepare:") {
		t.Errorf("detail: got %q, want the port's prepare: message", detail)
	}
	if portCount != 0 || refCount != 0 {
		t.Errorf("counts: got %d/%d, want 0/0", portCount, refCount)
	}
}

func TestCensusOneGrammar_PanicIsCensusCrashed(t *testing.T) {
	cases := []struct {
		name string
		fn   func(name string, grammarJSON []byte, abi int) (*l5Build, error)
		want string
	}{
		{
			name: "panic propagates out of the build",
			fn: func(name string, grammarJSON []byte, abi int) (*l5Build, error) {
				panic("forced census panic")
			},
			want: "forced census panic",
		},
		{
			name: "panic returned as censusPanicError",
			fn: func(name string, grammarJSON []byte, abi int) (*l5Build, error) {
				return nil, &censusPanicError{value: "forced port panic"}
			},
			want: "forced port panic",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeCensusGrammarRef(t, root, "json", "{}")
			saved := censusPortBuildFn
			censusPortBuildFn = tc.fn
			defer func() { censusPortBuildFn = saved }()
			result, detail, _, _ := censusOneGrammar(root, "json")
			if result != "census-crashed" {
				t.Fatalf("result: got %q, want census-crashed", result)
			}
			if !strings.Contains(detail, tc.want) {
				t.Errorf("detail: got %q, want it to contain %q", detail, tc.want)
			}
		})
	}
}

func TestCensusPortOnlyOne_MissingGrammarIsBuildError(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "json", "MANIFEST"), []byte("abi 14\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, detail := censusPortOnlyOne(root, "json")
	if result != "build-error" {
		t.Fatalf("result: got %q, want build-error", result)
	}
	if detail == "" {
		t.Error("detail: got empty, want the missing-file message")
	}
}

func TestCensusCompareRecords_NoRecordsIsBuildError(t *testing.T) {
	cases := []struct {
		name           string
		port, refLines []string
		want           string
	}{
		{"both empty", nil, nil, "build-error"},
		{"port empty", nil, []string{"L4\tcounts\t3"}, "build-error"},
		{"reference empty", []string{"L4\tcounts\t3"}, nil, "build-error"},
		{"equal records", []string{"L4\tcounts\t3"}, []string{"L4\tcounts\t3"}, "equal"},
		{"differing records", []string{"L4\tcounts\t3"}, []string{"L4\tcounts\t4"}, "differs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, detail := censusCompareRecords(tc.port, tc.refLines)
			if result != tc.want {
				t.Fatalf("result: got %q, want %q (detail %q)", result, tc.want, detail)
			}
			if tc.want == "build-error" && detail != "no records compared" {
				t.Errorf("detail: got %q, want %q", detail, "no records compared")
			}
		})
	}
}
