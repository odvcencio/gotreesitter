//go:build cgo && treesitter_c_parity

package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	cgoharness "github.com/odvcencio/gotreesitter/cgo_harness"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

var topParityLanguages = []string{
	"go",
	"javascript",
	"typescript",
	"python",
	"rust",
	"c",
	"cpp",
	"java",
	"json",
	"yaml",
	"html",
	"css",
	"markdown",
}

type parityResult struct {
	Language       string                       `json:"language"`
	FileID         string                       `json:"file_id"`
	FilePath       string                       `json:"file_path"`
	SourceSHA256   string                       `json:"source_sha256"`
	DumpVersion    string                       `json:"dump_version"`
	GoRootType     string                       `json:"go_root_type,omitempty"`
	GoRootHasError bool                         `json:"go_root_has_error,omitempty"`
	CRootType      string                       `json:"c_root_type,omitempty"`
	CRootHasError  bool                         `json:"c_root_has_error,omitempty"`
	Pass           bool                         `json:"pass"`
	Category       string                       `json:"category,omitempty"`
	FirstMismatch  *cgoharness.DumpV1Divergence `json:"first_divergence,omitempty"`
	GoDumpPath     string                       `json:"go_dump_path,omitempty"`
	CDumpPath      string                       `json:"c_dump_path,omitempty"`
	Error          string                       `json:"error,omitempty"`
}

type languageRunner struct {
	name                string
	entry               grammars.LangEntry
	support             grammars.ParseSupport
	goLang              *gotreesitter.Language
	goParser            *gotreesitter.Parser
	cParser             *sitter.Parser
	oracleTimeoutMicros uint64
	// Test seams; nil means production parsers above.
	cParseFunc  func(src []byte, opts *sitter.ParseOptions) *sitter.Tree
	cResetFunc  func()
	goParseFunc func(src []byte) (*gotreesitter.Tree, *gotreesitter.Language, error)
}

type score struct {
	total int
	pass  int
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("corpus_parity", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fail := func(format string, args ...any) int { fmt.Fprintf(stderr, format+"\n", args...); return 1 }
	var (
		langFlag                string
		corpusFlag              string
		outFlag                 string
		artifactFlag            string
		artifactMode            string
		scoreboardMD            string
		oracleFlag              string
		oracleTimeoutMS         int
		gcAfterFile             bool
		skipGoOnOracleRootError bool
		failOnMismatch          bool
		workers                 int
	)

	fs.StringVar(&langFlag, "lang", "top10", "language name, comma list, or top10")
	fs.StringVar(&corpusFlag, "corpus", "", "corpus root directory")
	fs.StringVar(&outFlag, "out", "parity_out/results.jsonl", "JSONL output path")
	fs.StringVar(&artifactFlag, "artifact-dir", "parity_out/dump_v1", "directory for dump.v1 artifacts; empty disables dump emission")
	fs.StringVar(&artifactMode, "artifact-mode", "all", "artifact emission mode: all|failures")
	fs.StringVar(&scoreboardMD, "scoreboard", "PARITY.md", "scoreboard markdown output path; empty disables scoreboard emission")
	fs.StringVar(&oracleFlag, "oracle", "c", "oracle runtime (only 'c' is supported)")
	fs.IntVar(&oracleTimeoutMS, "oracle-timeout-ms", 0, "if >0, set a timeout for pinned C oracle parses and emit oracle_timeout rows when they abort")
	fs.BoolVar(&gcAfterFile, "gc-after-file", false, "when true, force GC and return free heap pages to the OS after each file; intended for bounded corpus sweeps")
	fs.BoolVar(&skipGoOnOracleRootError, "skip-go-on-oracle-error", false, "when true, emit a result row and skip gotreesitter parsing if the C oracle root already has parse errors")
	fs.BoolVar(&failOnMismatch, "fail-on-mismatch", false, "when true, exit non-zero after writing outputs if any result row has pass=false")
	fs.IntVar(&workers, "workers", 1, "parallel parity workers per language; each worker owns separate Go and C parsers")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if corpusFlag == "" {
		return fail("--corpus is required")
	}
	if oracleFlag != "c" {
		return fail("--oracle=%s is not supported; use --oracle c", oracleFlag)
	}
	if oracleTimeoutMS < 0 {
		return fail("--oracle-timeout-ms must be >= 0")
	}
	if workers < 1 {
		return fail("--workers must be >= 1")
	}
	var err error
	artifactMode, err = normalizeArtifactMode(artifactMode)
	if err != nil {
		return fail("%v", err)
	}

	langs := parseLangs(langFlag)
	if len(langs) == 0 {
		return fail("no languages selected")
	}

	entriesByName := make(map[string]grammars.LangEntry)
	for _, entry := range grammars.AllLanguages() {
		entriesByName[entry.Name] = entry
	}
	supportByName := make(map[string]grammars.ParseSupport, len(langs))
	for _, name := range langs {
		if report, ok := grammars.ParseSupportFor(name); ok {
			supportByName[report.Name] = report
		}
	}

	if err := os.MkdirAll(filepath.Dir(outFlag), 0o755); err != nil {
		return fail("create out dir: %v", err)
	}
	if strings.TrimSpace(artifactFlag) != "" {
		if err := os.MkdirAll(artifactFlag, 0o755); err != nil {
			return fail("create artifact dir: %v", err)
		}
	}

	outFile, err := os.Create(outFlag)
	if err != nil {
		return fail("create %s: %v", outFlag, err)
	}
	defer outFile.Close()
	writer := bufio.NewWriter(outFile)
	defer writer.Flush()

	enc := json.NewEncoder(writer)
	enc.SetEscapeHTML(false)

	scores := make(map[string]score, len(langs))
	compared := initLanguageCoverage(langs)
	for _, lang := range langs {
		scores[lang] = score{}
	}
	seenFiles := 0
	failedFiles := 0

	for _, lang := range langs {
		files, root, err := collectFilesForLanguage(corpusFlag, lang, len(langs) == 1)
		if err != nil {
			return fail("%s corpus: %v", lang, err)
		}
		if len(files) == 0 {
			fmt.Fprintf(stderr, "[%s] no files under %s\n", lang, root)
			continue
		}

		langArtifacts := ""
		if strings.TrimSpace(artifactFlag) != "" {
			langArtifacts = filepath.Join(artifactFlag, lang)
			if err := os.MkdirAll(langArtifacts, 0o755); err != nil {
				return fail("create artifact lang dir %s: %v", langArtifacts, err)
			}
		}

		results, err := runLanguageParity(
			lang,
			files,
			root,
			langArtifacts,
			artifactMode,
			skipGoOnOracleRootError,
			entriesByName,
			supportByName,
			oracleTimeoutMS,
			workers,
			gcAfterFile,
		)
		if err != nil {
			return fail("%s parity: %v", lang, err)
		}
		for _, result := range results {
			if err := enc.Encode(result); err != nil {
				return fail("write jsonl for %s: %v", result.FilePath, err)
			}
			updateScore(scores, lang, result.Pass)
			compared[lang]++
			seenFiles++
			if !result.Pass {
				failedFiles++
			}
		}
	}

	if err := writer.Flush(); err != nil {
		return fail("flush %s: %v", outFlag, err)
	}
	if strings.TrimSpace(scoreboardMD) != "" {
		if err := writeScoreboard(scoreboardMD, scores); err != nil {
			return fail("write scoreboard: %v", err)
		}
	}

	fmt.Fprintf(stdout, "wrote %d results to %s\n", seenFiles, outFlag)
	if strings.TrimSpace(scoreboardMD) != "" {
		fmt.Fprintf(stdout, "updated scoreboard: %s\n", scoreboardMD)
	}
	missing := missingCoverageLanguages(langs, compared)
	if code := mismatchGateExitCode(failOnMismatch, failedFiles, missing); code != 0 {
		if failedFiles > 0 {
			fmt.Fprintf(stderr, "parity mismatches: %d/%d result rows failed\n", failedFiles, seenFiles)
		}
		if len(missing) > 0 {
			fmt.Fprintf(stderr, "missing corpus coverage for languages: %s\n", strings.Join(missing, ","))
		}
		return code
	}
	return 0
}

func mismatchGateExitCode(enabled bool, failedRows int, missing []string) int {
	if enabled && (failedRows > 0 || len(missing) > 0) {
		return 2
	}
	return 0
}

func initLanguageCoverage(selected []string) map[string]int {
	compared := make(map[string]int, len(selected))
	for _, lang := range selected {
		compared[lang] = 0
	}
	return compared
}

func missingCoverageLanguages(selected []string, compared map[string]int) []string {
	var missing []string
	for _, lang := range selected {
		if compared[lang] <= 0 {
			missing = append(missing, lang)
		}
	}
	return missing
}

type fileParityTask struct {
	index int
	abs   string
	rel   string
}

type fileParityOutput struct {
	index  int
	result parityResult
}

func runLanguageParity(
	lang string,
	files []string,
	root string,
	artifactDir string,
	artifactMode string,
	skipGoOnOracleRootError bool,
	entriesByName map[string]grammars.LangEntry,
	supportByName map[string]grammars.ParseSupport,
	oracleTimeoutMS int,
	workers int,
	gcAfterFile bool,
) ([]parityResult, error) {
	workerCount := effectiveCorpusParityWorkers(workers, len(files))
	if workerCount == 0 {
		return nil, nil
	}
	runners := make([]*languageRunner, 0, workerCount)
	for i := 0; i < workerCount; i++ {
		runner, err := buildRunner(lang, entriesByName, supportByName, oracleTimeoutMS)
		if err != nil {
			for _, existing := range runners {
				existing.Close()
			}
			return nil, fmt.Errorf("init worker %d runner: %w", i, err)
		}
		runners = append(runners, runner)
	}
	defer func() {
		for _, runner := range runners {
			runner.Close()
		}
	}()

	tasks := make(chan fileParityTask)
	outputs := make(chan fileParityOutput, len(files))
	var wg sync.WaitGroup
	for _, runner := range runners {
		wg.Add(1)
		go func(runner *languageRunner) {
			defer wg.Done()
			for task := range tasks {
				result := runPathParity(runner, artifactDir, artifactMode, skipGoOnOracleRootError, task.abs, task.rel)
				outputs <- fileParityOutput{index: task.index, result: result}
				if gcAfterFile {
					runtime.GC()
					debug.FreeOSMemory()
				}
			}
		}(runner)
	}
	go func() {
		for i, abs := range files {
			rel, err := filepath.Rel(root, abs)
			if err != nil {
				rel = filepath.Base(abs)
			}
			tasks <- fileParityTask{index: i, abs: abs, rel: rel}
		}
		close(tasks)
		wg.Wait()
		close(outputs)
	}()

	results := make([]parityResult, len(files))
	for output := range outputs {
		results[output.index] = output.result
	}
	return results, nil
}

func effectiveCorpusParityWorkers(requested, fileCount int) int {
	if fileCount <= 0 {
		return 0
	}
	if requested < 1 {
		return 1
	}
	if requested > fileCount {
		return fileCount
	}
	return requested
}

func parseLangs(raw string) []string {
	value := strings.TrimSpace(raw)
	switch value {
	case "", "top10", "top":
		out := make([]string, len(topParityLanguages))
		copy(out, topParityLanguages)
		return out
	case "top50":
		if langs, err := loadLangsFromListFile([]string{
			filepath.Join("..", "grammars", "update_tier1_top50.txt"),
			filepath.Join("grammars", "update_tier1_top50.txt"),
		}); err == nil && len(langs) > 0 {
			return langs
		}
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

func loadLangsFromListFile(candidates []string) ([]string, error) {
	var path string
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		st, err := os.Stat(candidate)
		if err == nil && !st.IsDir() {
			path = candidate
			break
		}
	}
	if path == "" {
		return nil, fmt.Errorf("list file not found")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(b), "\n")
	out := make([]string, 0, len(lines))
	seen := make(map[string]struct{}, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if _, ok := seen[line]; ok {
			continue
		}
		seen[line] = struct{}{}
		out = append(out, line)
	}
	return out, nil
}

func buildRunner(lang string, entries map[string]grammars.LangEntry, support map[string]grammars.ParseSupport, oracleTimeoutMS int) (*languageRunner, error) {
	entry, ok := entries[lang]
	if !ok {
		return nil, fmt.Errorf("language %q is not in grammars registry", lang)
	}
	report, ok := support[lang]
	if !ok {
		return nil, fmt.Errorf("language %q has no parse support report", lang)
	}
	if report.Backend == grammars.ParseBackendUnsupported {
		return nil, fmt.Errorf("language %q parse backend is unsupported", lang)
	}
	goLang := entry.Language()
	goParser := gotreesitter.NewParser(goLang)
	cLang, err := cgoharness.ParityCLanguage(lang)
	if err != nil {
		return nil, fmt.Errorf("load C oracle language: %w", err)
	}
	cParser := sitter.NewParser()
	if err := cParser.SetLanguage(cLang); err != nil {
		cParser.Close()
		return nil, fmt.Errorf("set C language: %w", err)
	}
	var oracleTimeoutMicros uint64
	if oracleTimeoutMS > 0 {
		oracleTimeoutMicros = uint64(oracleTimeoutMS) * 1000
		cParser.SetTimeoutMicros(oracleTimeoutMicros)
	}
	return &languageRunner{
		name:                lang,
		entry:               entry,
		support:             report,
		goLang:              goLang,
		goParser:            goParser,
		cParser:             cParser,
		oracleTimeoutMicros: oracleTimeoutMicros,
	}, nil
}

func (r *languageRunner) Close() {
	if r == nil || r.cParser == nil {
		return
	}
	r.cParser.Close()
}

func (r *languageRunner) parseC(src []byte, opts *sitter.ParseOptions) *sitter.Tree {
	if r.cParseFunc != nil {
		return r.cParseFunc(src, opts)
	}
	if opts != nil && opts.ProgressCallback != nil {
		return r.cParser.ParseWithOptions(func(i int, _ sitter.Point) []byte {
			if i < len(src) {
				return src[i:]
			}
			return []byte{}
		}, nil, opts)
	}
	return r.cParser.Parse(src, nil)
}

func (r *languageRunner) resetCParser() {
	if r.cResetFunc != nil {
		r.cResetFunc()
		return
	}
	if r.cParser != nil {
		r.cParser.Reset()
	}
}

func (r *languageRunner) parseGo(src []byte) (*gotreesitter.Tree, *gotreesitter.Language, error) {
	if r.goParseFunc != nil {
		return r.goParseFunc(src)
	}
	return parseWithGoRunner(r, src)
}

func collectFilesForLanguage(corpusRoot, lang string, allowRawRoot bool) ([]string, string, error) {
	root := filepath.Join(corpusRoot, lang)
	if info, err := os.Stat(root); err == nil && info.IsDir() {
		return collectFiles(root)
	}
	if allowRawRoot {
		return collectFiles(corpusRoot)
	}
	return nil, "", fmt.Errorf("missing language directory %s", root)
}

func collectFiles(root string) ([]string, string, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		return []string{root}, filepath.Dir(root), nil
	}

	files := make([]string, 0, 128)
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Strings(files)
	return files, root, nil
}

func runPathParity(runner *languageRunner, artifactDir, artifactMode string, skipGoOnOracleRootError bool, absPath, fileID string) parityResult {
	src, err := os.ReadFile(absPath)
	if err != nil {
		return parityResult{
			Language:    runner.name,
			FileID:      fileID,
			FilePath:    absPath,
			DumpVersion: cgoharness.DumpV1Version,
			Pass:        false,
			Category:    "io",
			Error:       err.Error(),
		}
	}
	return runFileParity(runner, artifactDir, artifactMode, skipGoOnOracleRootError, absPath, fileID, src)
}

func runFileParity(runner *languageRunner, artifactDir, artifactMode string, skipGoOnOracleRootError bool, absPath, fileID string, src []byte) parityResult {
	hash := sha256.Sum256(src)
	sourceHash := hex.EncodeToString(hash[:])

	res := parityResult{
		Language:     runner.name,
		FileID:       fileID,
		FilePath:     absPath,
		SourceSHA256: sourceHash,
		DumpVersion:  cgoharness.DumpV1Version,
	}

	cTree := runner.parseC(src, nil)
	if cTree == nil || cTree.RootNode() == nil {
		if cTree != nil {
			cTree.Close()
		}
		// An interrupted C parse leaves outstanding state that would resume
		// on the next document; reset before reusing this parser. C/parser.c:2197-2199,2253-2255
		runner.resetCParser()
		res.Pass = false
		res.Category, res.Error = oracleParseFailure(runner.oracleTimeoutMicros)
		return res
	}
	defer cTree.Close()
	cRoot := cTree.RootNode()
	res.CRootType = cRoot.Kind()
	res.CRootHasError = cRoot.HasError()
	if skipGoOnOracleRootError && res.CRootHasError {
		res.Pass = false
		res.Category = "oracle_error"
		res.Error = "skipped gotreesitter parse because C oracle root has errors"
		return res
	}

	goTree, goLang, err := runner.parseGo(src)
	if err != nil {
		res.Pass = false
		res.Category = "go_parse"
		res.Error = err.Error()
		return res
	}
	if goTree == nil || goTree.RootNode() == nil {
		res.Pass = false
		res.Category = "go_parse"
		res.Error = "gotreesitter returned nil tree"
		return res
	}
	defer goTree.Release()
	goRoot := goTree.RootNode()
	res.GoRootType = goRoot.Type(goLang)
	res.GoRootHasError = goRoot.HasError()

	diff := cgoharness.FirstDivergenceDumpV1(goRoot, goLang, cRoot)
	if diff != nil {
		res.Pass = false
		res.Category = diff.Category
		res.FirstMismatch = diff
	} else {
		res.Pass = true
	}

	if shouldEmitArtifacts(artifactDir, artifactMode, res.Pass) {
		goDump := cgoharness.DumpV1FromGo(goRoot, goLang)
		cDump := cgoharness.DumpV1FromC(cRoot)
		safeID := safeArtifactID(fileID)
		goDumpPath := filepath.Join(artifactDir, safeID+".go.dump.v1.json")
		cDumpPath := filepath.Join(artifactDir, safeID+".c.dump.v1.json")

		if err := writeJSON(goDumpPath, goDump); err != nil {
			res.Pass = false
			res.Category = "artifact"
			res.Error = fmt.Sprintf("write %s: %v", goDumpPath, err)
			return res
		}
		if err := writeJSON(cDumpPath, cDump); err != nil {
			res.Pass = false
			res.Category = "artifact"
			res.Error = fmt.Sprintf("write %s: %v", cDumpPath, err)
			return res
		}
		res.GoDumpPath = goDumpPath
		res.CDumpPath = cDumpPath
	}
	return res
}

func oracleParseFailure(timeoutMicros uint64) (string, string) {
	if timeoutMicros > 0 {
		return "oracle_timeout", fmt.Sprintf("C oracle parse aborted after %dms timeout", timeoutMicros/1000)
	}
	return "c_parse", "C oracle returned nil tree"
}

func normalizeArtifactMode(raw string) (string, error) {
	switch mode := strings.ToLower(strings.TrimSpace(raw)); mode {
	case "", "all":
		return "all", nil
	case "failures":
		return "failures", nil
	default:
		return "", fmt.Errorf("invalid --artifact-mode %q (want all|failures)", raw)
	}
}

func shouldEmitArtifacts(artifactDir, artifactMode string, pass bool) bool {
	if strings.TrimSpace(artifactDir) == "" {
		return false
	}
	switch artifactMode {
	case "failures":
		return !pass
	case "all":
		return true
	default:
		return false
	}
}

func parseWithGoRunner(runner *languageRunner, src []byte) (*gotreesitter.Tree, *gotreesitter.Language, error) {
	switch runner.support.Backend {
	case grammars.ParseBackendTokenSource:
		if runner.entry.TokenSourceFactory == nil {
			return nil, nil, fmt.Errorf("token_source backend without TokenSourceFactory")
		}
		tree, err := runner.goParser.ParseWithTokenSource(src, runner.entry.TokenSourceFactory(src, runner.goLang))
		return tree, runner.goLang, err
	case grammars.ParseBackendDFA, grammars.ParseBackendDFAPartial:
		tree, err := runner.goParser.Parse(src)
		return tree, runner.goLang, err
	default:
		return nil, nil, fmt.Errorf("unsupported backend %q", runner.support.Backend)
	}
}

func writeJSON(path string, v any) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*.json")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	enc := json.NewEncoder(tmp)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return nil
}

func safeArtifactID(fileID string) string {
	normalized := filepath.ToSlash(fileID)
	sum := sha256.Sum256([]byte(normalized))
	digest := hex.EncodeToString(sum[:])
	base := normalized
	if idx := strings.LastIndex(normalized, "/"); idx >= 0 {
		base = normalized[idx+1:]
	}
	var b strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	readable := b.String()
	if len(readable) > 48 {
		readable = readable[:48]
	}
	readable = strings.TrimRight(readable, "._-")
	if readable == "" {
		readable = "file"
	}
	return readable + "-" + digest
}

func updateScore(scores map[string]score, lang string, pass bool) {
	s := scores[lang]
	s.total++
	if pass {
		s.pass++
	}
	scores[lang] = s
}

func writeScoreboard(path string, scores map[string]score) error {
	langs := make([]string, 0, len(scores))
	for lang := range scores {
		langs = append(langs, lang)
	}
	sort.Strings(langs)

	totalPass := 0
	total := 0
	var b strings.Builder
	b.WriteString("# PARITY\n\n")
	b.WriteString(fmt.Sprintf("_Generated: %s_\n\n", time.Now().UTC().Format(time.RFC3339)))
	b.WriteString("| Language | Fresh Parse Parity |\n")
	b.WriteString("| --- | --- |\n")
	for _, lang := range langs {
		s := scores[lang]
		totalPass += s.pass
		total += s.total
		b.WriteString(fmt.Sprintf("| %s | %d/%d |\n", lang, s.pass, s.total))
	}
	b.WriteString(fmt.Sprintf("| **TOTAL** | **%d/%d** |\n", totalPass, total))
	b.WriteString("\n")
	b.WriteString("- Dump artifact: `dump.v1`\n")
	b.WriteString("- Incremental parity scoreboard: pending integration in this command\n")
	b.WriteString("- Query parity scoreboard: pending integration in this command\n")

	return os.WriteFile(path, []byte(b.String()), 0o644)
}
