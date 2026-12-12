//go:build cgo && treesitter_c_parity

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	cgoharness "github.com/odvcencio/gotreesitter/cgo_harness"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestNormalizeArtifactMode(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "default empty", in: "", want: "all"},
		{name: "all", in: "all", want: "all"},
		{name: "all uppercase", in: "ALL", want: "all"},
		{name: "failures", in: "failures", want: "failures"},
		{name: "trimmed", in: " failures ", want: "failures"},
		{name: "invalid", in: "passes", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeArtifactMode(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("normalizeArtifactMode(%q) error = nil, want non-nil", tc.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeArtifactMode(%q) error = %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("normalizeArtifactMode(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestShouldEmitArtifacts(t *testing.T) {
	cases := []struct {
		name     string
		dir      string
		mode     string
		pass     bool
		wantEmit bool
	}{
		{name: "empty dir", dir: "", mode: "all", pass: false, wantEmit: false},
		{name: "all passing", dir: "artifacts", mode: "all", pass: true, wantEmit: true},
		{name: "all failing", dir: "artifacts", mode: "all", pass: false, wantEmit: true},
		{name: "failures passing", dir: "artifacts", mode: "failures", pass: true, wantEmit: false},
		{name: "failures failing", dir: "artifacts", mode: "failures", pass: false, wantEmit: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldEmitArtifacts(tc.dir, tc.mode, tc.pass)
			if got != tc.wantEmit {
				t.Fatalf("shouldEmitArtifacts(%q, %q, %v) = %v, want %v", tc.dir, tc.mode, tc.pass, got, tc.wantEmit)
			}
		})
	}
}

func TestShouldSkipGoOnOracleRootError(t *testing.T) {
	cases := []struct {
		name            string
		skip            bool
		src             []byte
		wantGoCalls     int
		wantCRootHasErr bool
		wantCategory    string
		wantPass        bool
		checkPass       bool
	}{
		{name: "disabled oracle error invokes go", skip: false, src: []byte("{invalid"), wantGoCalls: 1, wantCRootHasErr: true},
		{name: "enabled oracle clean invokes go", skip: true, src: []byte(`{"b":1}`), wantGoCalls: 1, wantCRootHasErr: false, wantPass: true, checkPass: true},
		{name: "enabled oracle error skips go", skip: true, src: []byte("{invalid"), wantGoCalls: 0, wantCRootHasErr: true, wantCategory: "oracle_error"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := buildJSONRunner(t)
			defer runner.Close()
			goCalls := 0
			runner.goParseFunc = func(src []byte) (*gotreesitter.Tree, *gotreesitter.Language, error) {
				goCalls++
				return parseWithGoRunner(runner, src)
			}
			res := runFileParity(runner, "", "all", tc.skip, "a.json", "a.json", tc.src)
			if goCalls != tc.wantGoCalls {
				t.Fatalf("go invocations = %d, want %d (res=%+v)", goCalls, tc.wantGoCalls, res)
			}
			if res.CRootHasError != tc.wantCRootHasErr {
				t.Fatalf("CRootHasError = %v, want %v (res=%+v)", res.CRootHasError, tc.wantCRootHasErr, res)
			}
			if res.CRootType == "" {
				t.Fatalf("expected C root type, got empty (res=%+v)", res)
			}
			if tc.wantCategory != "" && res.Category != tc.wantCategory {
				t.Fatalf("Category = %q, want %q (res=%+v)", res.Category, tc.wantCategory, res)
			}
			if tc.wantCategory == "oracle_error" {
				if res.Pass {
					t.Fatalf("oracle_error skip unexpectedly passed: %+v", res)
				}
				if res.GoRootType != "" {
					t.Fatalf("skipped Go parse left GoRootType=%q, want empty", res.GoRootType)
				}
			}
			if tc.checkPass && res.Pass != tc.wantPass {
				t.Fatalf("Pass = %v, want %v (res=%+v)", res.Pass, tc.wantPass, res)
			}
			if tc.wantGoCalls > 0 && res.GoRootType == "" {
				t.Fatalf("expected Go root type from invoked Go parse, got empty (res=%+v)", res)
			}
		})
	}
}

func TestMismatchGateExitCode(t *testing.T) {
	cases := []struct {
		name       string
		enabled    bool
		failedRows int
		selected   []string
		compared   map[string]int
		want       int
	}{
		{name: "disabled clean", enabled: false, failedRows: 0},
		{name: "disabled failing", enabled: false, failedRows: 3},
		{name: "disabled empty coverage", enabled: false, failedRows: 0, selected: []string{"go", "python"}, compared: map[string]int{"go": 1}},
		{name: "enabled clean covered", enabled: true, failedRows: 0, selected: []string{"go"}, compared: map[string]int{"go": 2}},
		{name: "enabled failing covered", enabled: true, failedRows: 1, selected: []string{"go"}, compared: map[string]int{"go": 2}, want: 2},
		{name: "enabled empty selection coverage", enabled: true, failedRows: 0, selected: []string{"go", "python"}, compared: map[string]int{}, want: 2},
		{name: "enabled one empty language", enabled: true, failedRows: 0, selected: []string{"go", "python"}, compared: map[string]int{"go": 3}, want: 2},
		{name: "enabled one covered pass", enabled: true, failedRows: 0, selected: []string{"go", "python"}, compared: map[string]int{"go": 1, "python": 1}},
		{name: "enabled mixed pass failure", enabled: true, failedRows: 1, selected: []string{"go", "python"}, compared: map[string]int{"go": 1, "python": 1}, want: 2},
		{name: "enabled failing and empty language", enabled: true, failedRows: 1, selected: []string{"go", "python"}, compared: map[string]int{"go": 1}, want: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			missing := missingCoverageLanguages(tc.selected, tc.compared)
			if got := mismatchGateExitCode(tc.enabled, tc.failedRows, missing); got != tc.want {
				t.Fatalf("mismatchGateExitCode(%v, %d, %v) = %d, want %d", tc.enabled, tc.failedRows, missing, got, tc.want)
			}
		})
	}
}

func TestEffectiveCorpusParityWorkers(t *testing.T) {
	cases := []struct {
		name      string
		requested int
		fileCount int
		want      int
	}{
		{name: "no files", requested: 4, fileCount: 0, want: 0},
		{name: "default single", requested: 1, fileCount: 5, want: 1},
		{name: "invalid clamps to one", requested: 0, fileCount: 5, want: 1},
		{name: "requested workers", requested: 3, fileCount: 5, want: 3},
		{name: "more workers than files", requested: 8, fileCount: 2, want: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := effectiveCorpusParityWorkers(tc.requested, tc.fileCount); got != tc.want {
				t.Fatalf("effectiveCorpusParityWorkers(%d, %d) = %d, want %d", tc.requested, tc.fileCount, got, tc.want)
			}
		})
	}
}

func TestOracleParseFailure(t *testing.T) {
	cases := []struct {
		name          string
		timeoutMicros uint64
		wantCategory  string
		wantError     string
	}{
		{
			name:         "no timeout configured",
			wantCategory: "c_parse",
			wantError:    "C oracle returned nil tree",
		},
		{
			name:          "timeout configured",
			timeoutMicros: 5_000_000,
			wantCategory:  "oracle_timeout",
			wantError:     "C oracle parse aborted after 5000ms timeout",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCategory, gotError := oracleParseFailure(tc.timeoutMicros)
			if gotCategory != tc.wantCategory {
				t.Fatalf("oracleParseFailure(%d) category = %q, want %q", tc.timeoutMicros, gotCategory, tc.wantCategory)
			}
			if gotError != tc.wantError {
				t.Fatalf("oracleParseFailure(%d) error = %q, want %q", tc.timeoutMicros, gotError, tc.wantError)
			}
		})
	}
}

func buildJSONRunner(t *testing.T) *languageRunner {
	t.Helper()
	if _, err := os.Stat(filepath.Join("..", "grammars", "languages.lock")); err != nil {
		// The test binary runs in this package dir; the C oracle lock lookup
		// is relative to the cgo_harness dir.
		t.Chdir(filepath.Join("..", ".."))
	}
	entriesByName := make(map[string]grammars.LangEntry)
	for _, entry := range grammars.AllLanguages() {
		entriesByName[entry.Name] = entry
	}
	supportByName := make(map[string]grammars.ParseSupport)
	if report, ok := grammars.ParseSupportFor("json"); ok {
		supportByName[report.Name] = report
	}
	runner, err := buildRunner("json", entriesByName, supportByName, 0)
	if err != nil {
		t.Fatalf("buildRunner(json): %v", err)
	}
	return runner
}

func TestCorpusOracleInterruptedParseResets(t *testing.T) {
	runner := buildJSONRunner(t)
	defer runner.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-done:
		case <-time.After(60 * time.Second):
			t.Errorf("interrupted-parse scenario timed out after 60s")
		}
	}()
	large := []byte("[" + strings.Repeat("0,", 10000) + "0]")
	progressCalls := 0
	sawProgress := false
	canceled := false
	resets := 0
	cParser := runner.cParser
	runner.cParseFunc = func(src []byte, _ *sitter.ParseOptions) *sitter.Tree {
		if len(src) < 1000 {
			return cParser.Parse(src, nil)
		}
		return cParser.ParseWithOptions(func(i int, _ sitter.Point) []byte {
			if i < len(src) {
				return src[i:]
			}
			return []byte{}
		}, nil, &sitter.ParseOptions{ProgressCallback: func(state sitter.ParseState) bool {
			progressCalls++
			if state.CurrentByteOffset > 0 {
				sawProgress = true
				canceled = true
				return true
			}
			return false
		}})
	}
	runner.cResetFunc = func() {
		resets++
		cParser.Reset()
	}
	resA := runFileParity(runner, "", "all", false, "a.json", "a.json", large)
	if resA.Pass {
		t.Fatalf("interrupted parse unexpectedly passed: %+v", resA)
	}
	if resA.Category != "c_parse" {
		t.Fatalf("interrupted parse category = %q, want c_parse", resA.Category)
	}
	if progressCalls == 0 || !sawProgress || !canceled {
		t.Fatalf("progress cancellation not observed: calls=%d sawProgress=%v canceled=%v", progressCalls, sawProgress, canceled)
	}
	if resets != 1 {
		t.Fatalf("resetCParser invocations after interrupted parse = %d, want 1", resets)
	}
	cLang, err := cgoharness.ParityCLanguage("json")
	if err != nil {
		t.Fatalf("ParityCLanguage(json): %v", err)
	}
	for _, srcB := range [][]byte{[]byte{}, []byte(`{"b":1}`)} {
		reusedTree := runner.cParser.Parse(srcB, nil)
		if reusedTree == nil {
			t.Fatalf("reused parser returned nil tree for %q", srcB)
		}
		reusedDigest, err := cgoharness.COracleDeepDigest(reusedTree)
		if err != nil {
			reusedTree.Close()
			t.Fatalf("reused digest for %q: %v", srcB, err)
		}
		reusedRoot := reusedTree.RootNode()
		reusedKind := reusedRoot.Kind()
		reusedHasError := reusedRoot.HasError()
		reusedTree.Close()
		freshParser := sitter.NewParser()
		if err := freshParser.SetLanguage(cLang); err != nil {
			freshParser.Close()
			t.Fatalf("fresh parser set language: %v", err)
		}
		freshTree := freshParser.Parse(srcB, nil)
		if freshTree == nil {
			freshParser.Close()
			t.Fatalf("fresh parser returned nil tree for %q", srcB)
		}
		freshDigest, err := cgoharness.COracleDeepDigest(freshTree)
		if err != nil {
			freshTree.Close()
			freshParser.Close()
			t.Fatalf("fresh digest for %q: %v", srcB, err)
		}
		freshRoot := freshTree.RootNode()
		freshKind := freshRoot.Kind()
		freshHasError := freshRoot.HasError()
		freshTree.Close()
		freshParser.Close()
		if reusedDigest != freshDigest || reusedHasError != freshHasError || reusedKind != freshKind {
			t.Errorf("reused parser mismatch for %q: kind=%q hasError=%v digest=%s, fresh kind=%q hasError=%v digest=%s", srcB, reusedKind, reusedHasError, reusedDigest, freshKind, freshHasError, freshDigest)
		}
		reusedRes := runFileParity(runner, "", "all", false, "b.json", "b.json", srcB)
		freshRunner := buildJSONRunner(t)
		freshRes := runFileParity(freshRunner, "", "all", false, "b.json", "b.json", srcB)
		freshRunner.Close()
		if reusedRes.Pass != freshRes.Pass || reusedRes.CRootType != freshRes.CRootType || reusedRes.CRootHasError != freshRes.CRootHasError || reusedRes.GoRootType != freshRes.GoRootType || reusedRes.GoRootHasError != freshRes.GoRootHasError {
			t.Errorf("reused runner result mismatch for %q: reused=%+v fresh=%+v", srcB, reusedRes, freshRes)
		}
	}
}

func TestArtifactPathsPreserveDistinctFileIDs(t *testing.T) {
	ids := []string{
		"a/b.go",
		"a__b.go",
		"a b.go",
		"a_b.go",
		"a:b.go",
		"x/a:b.go",
		strings.Repeat("long", 80) + ".go",
		strings.Repeat("long", 80) + "x.go",
		"dir/" + strings.Repeat("a", 300) + ".go",
		"dir2/" + strings.Repeat("a", 300) + ".go",
	}
	seen := make(map[string]string, len(ids))
	for _, id := range ids {
		got := safeArtifactID(id)
		if prev, ok := seen[got]; ok {
			t.Errorf("safeArtifactID collision: %q and %q both -> %q", prev, id, got)
		}
		seen[got] = id
		if len(got) > 113 {
			t.Errorf("safeArtifactID(%q) len=%d, want bounded <=113: %q", id, len(got), got)
		}
		sum := sha256.Sum256([]byte(filepath.ToSlash(id)))
		wantSuffix := hex.EncodeToString(sum[:])
		if !strings.HasSuffix(got, wantSuffix) {
			t.Errorf("safeArtifactID(%q) = %q, want suffix %q", id, got, wantSuffix)
		}
		if strings.ContainsAny(got, "/:\\ ") {
			t.Errorf("safeArtifactID(%q) = %q contains unsafe separator", id, got)
		}
	}
	dir := t.TempDir()
	type dump struct {
		FileID string `json:"file_id"`
		Mark   string `json:"mark"`
	}
	readDump := func(path string) dump {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var got dump
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("invalid JSON in %s: %v (%s)", path, err, b)
		}
		return got
	}
	for _, id := range ids {
		goPath := filepath.Join(dir, safeArtifactID(id)+".go.dump.v1.json")
		cPath := filepath.Join(dir, safeArtifactID(id)+".c.dump.v1.json")
		if err := writeJSON(goPath, dump{FileID: id, Mark: "go-seq"}); err != nil {
			t.Fatalf("writeJSON go for %q: %v", id, err)
		}
		if err := writeJSON(cPath, dump{FileID: id, Mark: "c-seq"}); err != nil {
			t.Fatalf("writeJSON c for %q: %v", id, err)
		}
		if got := readDump(goPath); got != (dump{FileID: id, Mark: "go-seq"}) {
			t.Errorf("sequential go dump for %q = %+v", id, got)
		}
		if got := readDump(cPath); got != (dump{FileID: id, Mark: "c-seq"}) {
			t.Errorf("sequential c dump for %q = %+v", id, got)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(ids)*2)
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			goPath := filepath.Join(dir, safeArtifactID(id)+".go.dump.v1.json")
			cPath := filepath.Join(dir, safeArtifactID(id)+".c.dump.v1.json")
			if err := writeJSON(goPath, dump{FileID: id, Mark: "go-concurrent"}); err != nil {
				errs <- err
			}
			if err := writeJSON(cPath, dump{FileID: id, Mark: "c-concurrent"}); err != nil {
				errs <- err
			}
		}(id)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent writeJSON: %v", err)
	}
	for _, id := range ids {
		goPath := filepath.Join(dir, safeArtifactID(id)+".go.dump.v1.json")
		cPath := filepath.Join(dir, safeArtifactID(id)+".c.dump.v1.json")
		if got := readDump(goPath); got != (dump{FileID: id, Mark: "go-concurrent"}) {
			t.Errorf("concurrent go dump for %q = %+v", id, got)
		}
		if got := readDump(cPath); got != (dump{FileID: id, Mark: "c-concurrent"}) {
			t.Errorf("concurrent c dump for %q = %+v", id, got)
		}
	}
	badPath := filepath.Join(dir, "bad.json")
	if err := writeJSON(badPath, make(chan int)); err == nil {
		t.Fatalf("writeJSON(unencodable) error = nil, want non-nil")
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Errorf("writeJSON(unencodable) published partial file at %s (stat err=%v)", badPath, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read artifact dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tmp-") {
			t.Errorf("leftover temp artifact %q in %s", entry.Name(), dir)
		}
	}
}

func TestMismatchGateEmptyCorpus(t *testing.T) {
	dir := t.TempDir()
	for _, lang := range []string{"go", "python"} {
		if err := os.MkdirAll(filepath.Join(dir, lang), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", lang, err)
		}
	}
	langs := parseLangs("go,python")
	compared := initLanguageCoverage(langs)
	for _, lang := range langs {
		files, _, err := collectFilesForLanguage(dir, lang, len(langs) == 1)
		if err != nil {
			t.Fatalf("collectFilesForLanguage(%q): %v", lang, err)
		}
		if len(files) != 0 {
			t.Fatalf("collectFilesForLanguage(%q) files = %v, want empty", lang, files)
		}
		compared[lang] += len(files)
	}
	missing := missingCoverageLanguages(langs, compared)
	if len(missing) != len(langs) {
		t.Fatalf("missingCoverageLanguages(%v, %v) = %v, want all selected missing", langs, compared, missing)
	}
	for i, lang := range langs {
		if missing[i] != lang {
			t.Fatalf("missing[%d] = %q, want %q (all missing %v)", i, missing[i], lang, missing)
		}
	}
	if got := mismatchGateExitCode(true, 0, missing); got != 2 {
		t.Fatalf("enabled gate with empty corpus = %d, want 2", got)
	}
	if got := mismatchGateExitCode(false, 0, missing); got != 0 {
		t.Fatalf("disabled gate with empty corpus = %d, want 0", got)
	}

	singleDir := t.TempDir()
	single := parseLangs("go")
	singleCompared := initLanguageCoverage(single)
	for _, lang := range single {
		files, _, err := collectFilesForLanguage(singleDir, lang, len(single) == 1)
		if err != nil {
			t.Fatalf("collectFilesForLanguage(single %q): %v", lang, err)
		}
		singleCompared[lang] += len(files)
	}
	if got := mismatchGateExitCode(true, 0, missingCoverageLanguages(single, singleCompared)); got != 2 {
		t.Fatalf("enabled gate with single empty corpus = %d, want 2", got)
	}
}

func TestRunCoverage(t *testing.T) {
	dir := t.TempDir()
	// The C oracle loader finds grammars/languages.lock relative to cgo_harness.
	t.Chdir("../..")
	for _, lang := range []string{"json", "python"} {
		if err := os.Mkdir(filepath.Join(dir, lang), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "json", "a.json"), []byte(`{"a":1}`), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		langs string
		code  int
	}{{"json,python", 2}, {"json", 0}} {
		var stdout, stderr bytes.Buffer
		code := run([]string{"-lang", tc.langs, "-corpus", dir, "-out", filepath.Join(dir, "results.jsonl"), "-fail-on-mismatch", "-scoreboard", "", "-artifact-dir", "", "-oracle-timeout-ms", "5000"}, &stdout, &stderr)
		if code != tc.code || tc.code == 2 && !strings.Contains(stderr.String(), "missing corpus coverage for languages: python") {
			t.Errorf("%s exit %d: %s", tc.langs, code, stderr.String())
		}
	}
}
