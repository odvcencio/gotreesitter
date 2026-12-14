package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/odvcencio/gotreesitter/cgo_harness/internal/realcorpus"
)

const defaultCorpusSourceRoot = "../gotreesitter-corpora/corpus_sources"

type extractionSummary struct {
	Language       string          `json:"language"`
	Recipe         string          `json:"recipe"`
	RepoPath       string          `json:"repo_path"`
	OutputDir      string          `json:"output_dir"`
	SourceFiles    int             `json:"source_files"`
	ExtractedFiles int             `json:"extracted_files"`
	ExtractedBytes int64           `json:"extracted_bytes"`
	Commit         string          `json:"commit,omitempty"`
	Snippets       []snippetRecord `json:"snippets,omitempty"`
}

type snippetRecord struct {
	SourcePath string `json:"source_path"`
	OutputPath string `json:"output_path"`
	SHA256     string `json:"sha256"`
	Bytes      int    `json:"bytes"`
}

func main() {
	var (
		rootRaw string
		langs   string
	)
	flag.StringVar(&rootRaw, "root", "", "root containing external per-language corpus checkouts")
	flag.StringVar(&langs, "langs", "comment,doxygen,gitcommit,jsdoc,markdown_inline", "comma-separated languages to extract")
	flag.Parse()

	root, err := resolveCorpusSourceRoot(rootRaw)
	if err != nil {
		fatalf("resolve corpus source root: %v", err)
	}
	selected := parseLangs(langs)
	if len(selected) == 0 {
		fatalf("no languages selected")
	}

	var summaries []extractionSummary
	for _, lang := range selected {
		summary, err := extractLanguage(root, lang)
		if err != nil {
			fatalf("%s: %v", lang, err)
		}
		summaries = append(summaries, summary)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(summaries); err != nil {
		fatalf("write summary: %v", err)
	}
}

func parseLangs(raw string) []string {
	seen := map[string]bool{}
	var out []string
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		field = strings.ToLower(strings.TrimSpace(field))
		if field == "" || seen[field] {
			continue
		}
		seen[field] = true
		out = append(out, field)
	}
	return out
}

func resolveCorpusSourceRoot(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = os.Getenv("GOT_CORPUS_SOURCES_ROOT")
	}
	if raw == "" {
		for _, candidate := range []string{
			defaultCorpusSourceRoot,
			filepath.Join("..", "..", "gotreesitter-corpora", "corpus_sources"),
		} {
			if _, err := os.Stat(candidate); err == nil {
				raw = candidate
				break
			}
		}
	}
	if raw == "" {
		raw = defaultCorpusSourceRoot
	}
	if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(home, strings.TrimPrefix(raw, "~/"))
		}
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw), nil
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	return abs, nil
}

func extractLanguage(root, lang string) (extractionSummary, error) {
	if lang != "gitcommit" && len(realcorpus.RecipeExtensions(lang)) == 0 {
		return extractionSummary{}, fmt.Errorf("no extraction recipe")
	}
	repo := filepath.Join(root, lang)
	if st, err := os.Lstat(repo); err != nil || !st.IsDir() {
		return extractionSummary{}, fmt.Errorf("missing checkout %s", repo)
	}
	outDir := filepath.Join(repo, ".gts-extracted", lang)
	parentDir := filepath.Dir(outDir)
	if err := os.Mkdir(parentDir, 0755); err != nil && !os.IsExist(err) {
		return extractionSummary{}, err
	}
	for _, path := range []string{parentDir, outDir} {
		st, err := os.Lstat(path)
		if path == outDir && os.IsNotExist(err) {
			continue
		}
		if err != nil || !st.IsDir() {
			return extractionSummary{}, fmt.Errorf("unsafe extraction directory %s", path)
		}
	}
	resolved, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return extractionSummary{}, err
	}
	parent, err := filepath.EvalSymlinks(parentDir)
	if err != nil || parent != filepath.Join(resolved, ".gts-extracted") {
		return extractionSummary{}, fmt.Errorf("extraction parent outside checkout: %s", parentDir)
	}

	tmpDir, err := os.MkdirTemp(parentDir, ".extract-*")
	if err != nil {
		return extractionSummary{}, err
	}
	if err := os.Chmod(tmpDir, 0o755); err != nil {
		os.RemoveAll(tmpDir)
		return extractionSummary{}, err
	}
	succeeded := false
	defer func() {
		if !succeeded {
			os.RemoveAll(tmpDir)
		}
	}()

	commit, err := gitOutput(repo, "rev-parse", "HEAD")
	if err != nil {
		return extractionSummary{}, err
	}
	recipe := lang
	sourceFiles, committedFiles, snippets, err := extractSnippets(repo, lang, commit)
	if err != nil {
		return extractionSummary{}, err
	}
	if len(snippets) == 0 {
		return extractionSummary{}, fmt.Errorf("no snippets extracted")
	}
	sort.Slice(snippets, func(i, j int) bool {
		if snippets[i].SourcePath != snippets[j].SourcePath {
			return snippets[i].SourcePath < snippets[j].SourcePath
		}
		return snippets[i].SourceID < snippets[j].SourceID
	})

	if err := verifyExtractedSnippetProvenance(repo, lang, commit, committedFiles, snippets); err != nil {
		return extractionSummary{}, err
	}
	summary := extractionSummary{
		Language:    lang,
		Recipe:      recipe,
		RepoPath:    repo,
		OutputDir:   outDir,
		SourceFiles: sourceFiles,
		Commit:      commit,
	}
	for i, snip := range snippets {
		ext := extractedExtension(lang)
		name := fmt.Sprintf("%05d-%s%s", i+1, shortHash(snip.Content), ext)
		finalPath := filepath.Join(outDir, name)
		outPath := filepath.Join(tmpDir, name)
		content := realcorpus.NormalizeSnippetBytes(snip.Content)
		if err := os.WriteFile(outPath, content, 0o644); err != nil {
			return extractionSummary{}, err
		}
		relOut, err := filepath.Rel(repo, finalPath)
		if err != nil {
			return extractionSummary{}, err
		}
		sum := sha256.Sum256(content)
		summary.ExtractedFiles++
		summary.ExtractedBytes += int64(len(content))
		summary.Snippets = append(summary.Snippets, snippetRecord{
			SourcePath: snip.SourcePath,
			OutputPath: filepath.ToSlash(relOut),
			SHA256:     hex.EncodeToString(sum[:]),
			Bytes:      len(content),
		})
	}
	if err := writeExtractionManifest(tmpDir, summary); err != nil {
		return extractionSummary{}, err
	}
	if err := publishDir(tmpDir, outDir); err != nil {
		return extractionSummary{}, err
	}
	succeeded = true
	return summary, nil
}

// verifyExtractedSnippetProvenance binds extraction to committed
// inputs at HEAD: file recipes require each snippet source to be a
// committed regular file with matching worktree bytes; the gitcommit
// recipe requires each "git-log:<hash>" source to name an ancestor
// of HEAD. Untracked or modified worktree sources are rejected
// before anything is published.
func verifyExtractedSnippetProvenance(repo, lang, commit string, committed []realcorpus.CommittedFile, snippets []realcorpus.Snippet) error {
	seen := map[string]bool{}
	if lang == "gitcommit" {
		// git log already traversed the reachable history.
		return nil
	}
	if committed == nil {
		var err error
		committed, err = realcorpus.CommittedRegularFiles(repo, commit)
		if err != nil {
			return fmt.Errorf("enumerate committed files at %s: %w", commit, err)
		}
	}
	byPath := make(map[string]realcorpus.CommittedFile, len(committed))
	for _, cf := range committed {
		byPath[cf.Path] = cf
	}
	identity := realcorpus.CheckoutIdentity{Root: repo}
	for _, snip := range snippets {
		if seen[snip.SourcePath] {
			continue
		}
		seen[snip.SourcePath] = true
		cf, ok := byPath[snip.SourcePath]
		if !ok {
			return fmt.Errorf("extracted source %q is not committed at %s", snip.SourcePath, commit)
		}
		if err := identity.VerifyWorktreeFile(cf); err != nil {
			return fmt.Errorf("extracted source %q is not committed at %s: %w", snip.SourcePath, commit, err)
		}
	}
	return nil
}

// renameDir is replaced in tests to simulate a failed publish.
var renameDir = os.Rename

// publishRemoveAll removes the backup directory after a successful publish;
// replaced in tests to simulate a failed removal.
var publishRemoveAll = os.RemoveAll

// publishWarn receives publish warnings; replaced in tests.
var publishWarn io.Writer = os.Stderr

// publishDir moves stagedDir to outDir. An existing outDir is first moved to
// a sibling backup and restored if the final rename fails, so a failed
// publish never loses the previous output.
func publishDir(stagedDir, outDir string) error {
	backup := ""
	if _, err := os.Lstat(outDir); err == nil {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return err
		}
		backup = outDir + ".prev-" + hex.EncodeToString(suffix[:])
		if err := renameDir(outDir, backup); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := renameDir(stagedDir, outDir); err != nil {
		if backup != "" {
			if rerr := renameDir(backup, outDir); rerr != nil {
				return fmt.Errorf("publish %s: %w (restore from %s failed: %v)", outDir, err, backup, rerr)
			}
		}
		return err
	}
	if backup != "" {
		if err := publishRemoveAll(backup); err != nil {
			fmt.Fprintf(publishWarn, "warning: published %s but could not remove backup %s: %v\n", outDir, backup, err)
		}
	}
	return nil
}

func extractedExtension(lang string) string {
	switch lang {
	case "comment":
		return ".comment"
	case "doxygen":
		return ".doxygen"
	case "gitcommit":
		return ".gitcommit"
	case "git_rebase":
		return ".git-rebase-todo"
	case "jsdoc":
		return ".jsdoc"
	case "markdown_inline":
		return ".mdinline"
	default:
		return ".txt"
	}
}

func writeExtractionManifest(outDir string, summary extractionSummary) error {
	path := filepath.Join(outDir, "manifest.json")
	data, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func shortHash(src []byte) string {
	sum := sha256.Sum256(src)
	return hex.EncodeToString(sum[:])[:12]
}

// extractSnippets extracts snippets for lang at commit. For file recipes
// it lists the commit tree once, reads each committed blob through one
// CommittedBlobBatch using the CommittedFile record from that listing,
// and rejects a walked file that is not a committed regular file at
// commit. It returns the number of committed source files read, the
// committed listing (so provenance verification need not list the tree
// again), and the snippets.
func extractSnippets(repo, lang, commit string) (int, []realcorpus.CommittedFile, []realcorpus.Snippet, error) {
	if lang == "gitcommit" {
		isShallow, err := gitOutput(repo, "rev-parse", "--is-shallow-repository")
		if err != nil {
			return 0, nil, nil, err
		}
		if isShallow == "true" {
			cmd := exec.Command("git", "-C", repo, "fetch", "--unshallow", "--filter=blob:none", "origin")
			if out, err := cmd.CombinedOutput(); err != nil {
				return 0, nil, nil, fmt.Errorf("fetch git history: %w: %s", err, strings.TrimSpace(string(out)))
			}
		}
		snips, err := realcorpus.GitCommitSnippets(repo, commit)
		return len(snips), nil, snips, err
	}
	exts := realcorpus.RecipeExtensions(lang)
	if len(exts) == 0 {
		return 0, nil, nil, fmt.Errorf("no extraction recipe")
	}
	root := repo
	if sub := realcorpus.RecipeSourceRoot(lang); sub != "" {
		dir := filepath.Join(repo, filepath.FromSlash(sub))
		if st, err := os.Lstat(dir); err == nil && st.IsDir() {
			root = dir
		}
	}
	files, err := walkFiles(root, exts)
	if err != nil {
		return 0, nil, nil, err
	}
	committed, err := realcorpus.CommittedRegularFiles(repo, commit)
	if err != nil {
		return 0, nil, nil, err
	}
	byPath := make(map[string]realcorpus.CommittedFile, len(committed))
	for _, cf := range committed {
		byPath[cf.Path] = cf
	}
	var out []realcorpus.Snippet
	var batch *realcorpus.CommittedBlobBatch
	defer func() {
		if batch != nil {
			_ = batch.Close()
		}
	}()
	sourceFiles := 0
	for _, path := range files {
		rel, err := filepath.Rel(repo, path)
		if err != nil {
			return 0, nil, nil, err
		}
		relSlash := filepath.ToSlash(rel)
		cf, ok := byPath[relSlash]
		if !ok {
			return 0, nil, nil, fmt.Errorf("%q is not a committed regular file at %s", relSlash, commit)
		}
		if cf.Size < 0 {
			return 0, nil, nil, fmt.Errorf("%q is not a committed regular file at %s", relSlash, commit)
		}
		if batch == nil {
			batch, err = realcorpus.StartCommittedBlobBatch(repo)
			if err != nil {
				return 0, nil, nil, err
			}
		}
		data, err := batch.ReadBlob(cf, cf.Size)
		if err != nil {
			return 0, nil, nil, err
		}
		sourceFiles++
		out = append(out, realcorpus.FileSnippets(lang, relSlash, data)...)
	}
	if batch != nil {
		if err := batch.Close(); err != nil {
			return 0, nil, nil, err
		}
	}
	return sourceFiles, committed, out, nil
}

func walkFiles(root string, exts []string) ([]string, error) {
	extSet := map[string]struct{}{}
	for _, ext := range exts {
		extSet[strings.ToLower(ext)] = struct{}{}
	}
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Only regular, contained files are witnesses: symlinks (to files
		// or directories, dangling or not) are never followed or admitted.
		if path != root && d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			switch strings.ToLower(d.Name()) {
			case ".git", ".gts-extracted", ".gradle", "bazel-bin", "bazel-out", "bazel-testlogs", "build", "dist", "node_modules", "target", "vendor":
				if path == root {
					return nil
				}
				return filepath.SkipDir
			default:
				return nil
			}
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if _, ok := extSet[strings.ToLower(filepath.Ext(path))]; ok {
			out = append(out, path)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

func gitOutput(repo string, args ...string) (string, error) {
	cmdArgs := append([]string{"-C", repo}, args...)
	out, err := exec.Command("git", cmdArgs...).Output()
	if err != nil {
		return "", fmt.Errorf("git %s in %s: %w", strings.Join(args, " "), repo, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func fatalf(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "real_corpus_extract: "+format+"\n", args...)
	os.Exit(1)
}
