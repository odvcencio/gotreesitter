package parse_test

// Copies of declarations from test files outside this package.
// Each entry names its source file in a "// from" comment.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
)

// from parser_typescript_merge_cap_subsumption_test.go
// ironwoodParseNoFatal parses source with the named grammar and returns the
// tree and language without failing on a parse-level ERROR, so the caller can
// assert the error state itself.
func ironwoodParseNoFatal(t *testing.T, name, src string) (*gotreesitter.Tree, *gotreesitter.Language) {
	t.Helper()
	var entry grammars.LangEntry
	var report grammars.ParseSupport
	for _, e := range grammars.AllLanguages() {
		if e.Name == name {
			entry = e
		}
	}
	for _, r := range grammars.AuditParseSupport() {
		if r.Name == name {
			report = r
		}
	}
	lang := entry.Language()
	parser := gotreesitter.NewParser(lang)
	srcBytes := []byte(src)
	var tree *gotreesitter.Tree
	var err error
	if report.Backend == grammars.ParseBackendTokenSource {
		tree, err = parser.ParseWithTokenSource(srcBytes, entry.TokenSourceFactory(srcBytes, lang))
	} else {
		tree, err = parser.Parse(srcBytes)
	}
	if err != nil {
		t.Fatalf("%s parse failed: %v", name, err)
	}
	return tree, lang
}

// from parser_external_scanner_incremental_test.go
func requireAuthenticatedTokenInvariantReuse(t *testing.T, profile gotreesitter.IncrementalParseProfile) {
	t.Helper()
	if profile.ReuseUnsupported || profile.ReusedSubtrees == 0 {
		t.Fatalf("edit did not use incremental reuse: %+v", profile)
	}
}

// from incremental_invariant_gate_test.go
type incrGateCorpusEntry struct {
	language string
	path     string // relative to testdata/incremental_gate
	stride   int
}

// from incremental_invariant_gate_test.go
var incrGateCorpus = []incrGateCorpusEntry{
	{language: "python", path: "python_setup.py", stride: 1},
	{language: "python", path: "python_large_indent.py", stride: 900},
	{language: "javascript", path: "javascript_grammar.js", stride: 200},
	{language: "json", path: "json_contract.json", stride: 15},
	{language: "go", path: "go_print.go", stride: 600},
	{language: "rust", path: "rust_ast.rs", stride: 600},
	{language: "css", path: "css_stylesheet.css", stride: 300},
	{language: "bash", path: "bash_clean_old.sh", stride: 16},
	{language: "c", path: "c_repeated_functions.c", stride: 3999},
}

// from incremental_invariant_gate_test.go
// incrGateErrReuseActive reports whether lang's certificate enables ErrReuse
// (D8 error-tree split). All Parser parses route through internal/ccore.
func incrGateErrReuseActive(lang *gotreesitter.Language, incr *gotreesitter.Tree) bool {
	if lang == nil || incr == nil {
		return false
	}
	sha, ok := lang.GrammarBlobSHA256()
	if !ok {
		return false
	}
	cert, hasCert := certified.Blobs[sha]
	return hasCert && cert.Modes&certified.ErrReuse != 0
}

// from incremental_invariant_gate_test.go
func incrGateAllowD8ErrorSplit(
	errReuse bool,
	oldErr, freshErr, incrHasErrorNode, incrHasError bool,
	incrFullSpan, incrErrorRootWithoutHasError bool,
) bool {
	if !errReuse {
		return false
	}
	incrErr := incrHasErrorNode || incrHasError
	if !oldErr && !freshErr && !incrErr {
		return false
	}
	if incrHasErrorNode && !incrHasError {
		return false
	}
	if !incrFullSpan || incrErrorRootWithoutHasError {
		return false
	}
	return true
}

// from incremental_invariant_gate_test.go
type incrGateDivergence struct {
	kind, nodeType, path, detail string
}

// from incremental_invariant_gate_test.go
func incrGateFirstDivergence(lang *gotreesitter.Language, fresh, incr *gotreesitter.Node, ancestorPath []string) *incrGateDivergence {
	if fresh == nil || incr == nil {
		if fresh != incr {
			nodeType := "<nil>"
			if fresh != nil {
				nodeType = fresh.Type(lang)
			} else if incr != nil {
				nodeType = incr.Type(lang)
			}
			return &incrGateDivergence{kind: "nil", nodeType: nodeType, path: strings.Join(ancestorPath, ">")}
		}
		return nil
	}
	ft, it := fresh.Type(lang), incr.Type(lang)
	if ft != it {
		return &incrGateDivergence{kind: "type", nodeType: ft, path: strings.Join(ancestorPath, ">"), detail: fmt.Sprintf("%s!=%s", ft, it)}
	}
	curPath := append(append([]string{}, ancestorPath...), ft)
	if fresh.StartByte() != incr.StartByte() || fresh.EndByte() != incr.EndByte() {
		return &incrGateDivergence{kind: "span", nodeType: ft, path: strings.Join(curPath, ">"),
			detail: fmt.Sprintf("[%d,%d)!=[%d,%d)", fresh.StartByte(), fresh.EndByte(), incr.StartByte(), incr.EndByte())}
	}
	if fresh.IsNamed() != incr.IsNamed() {
		return &incrGateDivergence{kind: "named", nodeType: ft, path: strings.Join(curPath, ">")}
	}
	if fresh.IsMissing() != incr.IsMissing() {
		return &incrGateDivergence{kind: "missing", nodeType: ft, path: strings.Join(curPath, ">")}
	}
	fc, ic := fresh.ChildCount(), incr.ChildCount()
	if fc != ic {
		return &incrGateDivergence{kind: "childCount", nodeType: ft, path: strings.Join(curPath, ">"), detail: fmt.Sprintf("%+d", ic-fc)}
	}
	for i := 0; i < fc; i++ {
		if d := incrGateFirstDivergence(lang, fresh.Child(i), incr.Child(i), curPath); d != nil {
			return d
		}
	}
	return nil
}

// from roottest/bench/benchmark_test.go
type editSite struct {
	offset int
	start  gotreesitter.Point
	end    gotreesitter.Point
}

// from roottest/bench/benchmark_test.go
func makeBenchmarkEditSites(src []byte, marker string) []editSite {
	needle := []byte(marker)
	sites := make([]editSite, 0, 64)
	from := 0
	for from < len(src) {
		idx := bytes.Index(src[from:], needle)
		if idx < 0 {
			break
		}
		offset := from + idx + len(marker)
		if offset >= len(src) {
			break
		}
		sites = append(sites, editSite{
			offset: offset,
			start:  pointAtOffset(src, offset),
			end:    pointAtOffset(src, offset+1),
		})
		from = offset + 1
	}
	return sites
}

// from roottest/bench/benchmark_test.go
func toggleDigitAt(src []byte, offset int) {
	if offset < 0 || offset >= len(src) {
		return
	}
	if src[offset] == '0' {
		src[offset] = '1'
		return
	}
	src[offset] = '0'
}

// from roottest/bench/benchmark_big3_test.go
func makeTypeScriptBenchmarkSource(funcCount int) []byte {
	const lineLen = len("export function f0(): number { const v = 0; return v }\n")
	buf := make([]byte, 0, funcCount*lineLen)
	for i := 0; i < funcCount; i++ {
		buf = append(buf, []byte("export function f")...)
		buf = append(buf, []byte(strconv.Itoa(i))...)
		buf = append(buf, []byte("(): number { const v = ")...)
		buf = append(buf, []byte(strconv.Itoa(i))...)
		buf = append(buf, []byte("; return v }\n")...)
	}
	return buf
}

// from roottest/bench/benchmark_big3_test.go
func makePythonBenchmarkSource(funcCount int) []byte {
	const lineLen = len("def f0():\n    v = 0\n    return v\n\n")
	buf := make([]byte, 0, funcCount*lineLen)
	for i := 0; i < funcCount; i++ {
		buf = append(buf, []byte("def f")...)
		buf = append(buf, []byte(strconv.Itoa(i))...)
		buf = append(buf, []byte("():\n    v = ")...)
		buf = append(buf, []byte(strconv.Itoa(i))...)
		buf = append(buf, []byte("\n    return v\n\n")...)
	}
	return buf
}

// repoRootPath joins elements onto the module root, found by walking up from
// the working directory to go.mod. Tests moved out of the root directory use
// it to reach files that stay at the root.
func repoRootPath(elem ...string) string {
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(append([]string{dir}, elem...)...)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			panic("go.mod not found above working directory")
		}
		dir = parent
	}
}
