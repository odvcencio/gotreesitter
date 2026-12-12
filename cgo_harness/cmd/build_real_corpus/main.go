package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/odvcencio/gotreesitter/cgo_harness/internal/realcorpus"
	"github.com/odvcencio/gotreesitter/grammars"
)

const (
	defaultSmallMin  = 256
	defaultMediumMin = 2 * 1024
	defaultLargeMin  = 16 * 1024
	defaultMaxBytes  = 512 * 1024
)

type lockEntry struct {
	Name    string
	RepoURL string
	Commit  string
	Subdir  string
	Exts    []string
}

type profileSource struct {
	Language string `json:"language"`
	RepoURL  string `json:"repo_url"`
	Commit   string `json:"commit"`
	Subdir   string `json:"subdir,omitempty"`
}

type profileFile struct {
	Name      string          `json:"name"`
	Languages []string        `json:"languages"`
	Sources   []profileSource `json:"sources,omitempty"`
}

type corpusFile struct {
	AbsPath    string
	RelPath    string
	Size       int64
	SourceRoot string
	// UndersizedWitness marks a candidate admitted below the configured
	// small minimum only through an explicit exception (exact-path
	// selection or the CMake highlight witness), never ordinary files.
	UndersizedWitness bool
	// PinnedCommit/PinnedRepoURL carry a profile or cache source's expected
	// commit through selection and materialization. Candidates with a
	// pinned commit must be committed regular files at that commit;
	// empty means unpinned (primary lock entry or local cache handling).
	PinnedCommit  string
	PinnedRepoURL string
}

type corpusManifest struct {
	GeneratedAt       string                `json:"generated_at"`
	LockPath          string                `json:"lock_path"`
	ProfilePath       string                `json:"profile_path,omitempty"`
	WorkDir           string                `json:"work_dir"`
	Languages         []string              `json:"languages"`
	IncludeFixtures   bool                  `json:"include_fixtures"`
	MinSmallBytes     int                   `json:"min_small_bytes"`
	MinMediumBytes    int                   `json:"min_medium_bytes"`
	MinLargeBytes     int                   `json:"min_large_bytes"`
	MaxBytes          int                   `json:"max_bytes"`
	MaxFilesPerBucket int                   `json:"max_files_per_bucket"`
	Entries           []corpusManifestEntry `json:"entries"`
	Missing           []string              `json:"missing_languages,omitempty"`
}

type corpusManifestEntry struct {
	Language     string `json:"language"`
	Bucket       string `json:"bucket"`
	Bytes        int64  `json:"bytes"`
	SHA256       string `json:"sha256"`
	SourceRepo   string `json:"source_repo"`
	SourceCommit string `json:"source_commit"`
	SourcePath   string `json:"source_path"`
	OutputPath   string `json:"output_path"`
	Undersized   bool   `json:"undersized,omitempty"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "build_real_corpus: %v\n", err)
		os.Exit(2)
	}
}

// run owns the automatic work-directory cleanup defer, so returning
// an error (instead of exiting in place) cannot leak it.
func run() error {
	var (
		lockPath          string
		profilePath       string
		langsRaw          string
		langsFile         string
		outDir            string
		workDir           string
		repoCachePath     string
		keepWorkDir       bool
		includeFixtures   bool
		mergeExisting     bool
		externalOnly      bool
		maxFilesPerBucket int
		minSmallBytes     int
		minMediumBytes    int
		minLargeBytes     int
		maxBytes          int
		printLangs        bool
	)

	flag.StringVar(&lockPath, "lock", "", "path to grammars/languages.lock (auto-detected when empty)")
	flag.StringVar(&profilePath, "profile", "", "optional profile JSON path (e.g. cgo_harness/testdata/top50_manifest.json)")
	flag.StringVar(&langsRaw, "langs", "top50", "language list: all, top50, or comma-separated names; an explicit list limits a profile")
	flag.StringVar(&langsFile, "langs-file", "", "newline-, whitespace-, or comma-separated language list path")
	flag.StringVar(&outDir, "out", "cgo_harness/corpus_real", "output corpus directory")
	flag.StringVar(&workDir, "work-dir", "", "temporary clone work directory (default: temp dir)")
	flag.StringVar(&repoCachePath, "repo-cache", os.Getenv("GTS_PARITY_REPO_CACHE"), "optional root of cached git repos to mine for missing buckets")
	flag.BoolVar(&keepWorkDir, "keep-work-dir", false, "keep work directory after command exits")
	flag.BoolVar(&includeFixtures, "include-fixtures", false, "include upstream grammar corpus/tests/fixtures instead of restricting selection to real-world/example-style files")
	flag.BoolVar(&mergeExisting, "merge-existing", false, "merge with out/manifest.json, replacing only selected languages")
	flag.BoolVar(&externalOnly, "external-only", false, "select corpus candidates only from profile sources and repo-cache, not the locked grammar repo")
	flag.BoolVar(&printLangs, "print-langs", false, "print the resolved language list and exit without cloning or writing corpus files")
	flag.IntVar(&maxFilesPerBucket, "max-files-per-bucket", 1, "max files selected per bucket per language")
	flag.IntVar(&minSmallBytes, "min-small-bytes", defaultSmallMin, "minimum bytes for small bucket")
	flag.IntVar(&minMediumBytes, "min-medium-bytes", defaultMediumMin, "minimum bytes for medium bucket")
	flag.IntVar(&minLargeBytes, "min-large-bytes", defaultLargeMin, "minimum bytes for large bucket")
	flag.IntVar(&maxBytes, "max-bytes", defaultMaxBytes, "maximum bytes for selected files")
	flag.Parse()

	if maxFilesPerBucket <= 0 {
		return fmt.Errorf("-max-files-per-bucket must be > 0")
	}
	if !(minSmallBytes > 0 && minSmallBytes < minMediumBytes && minMediumBytes < minLargeBytes && minLargeBytes < maxBytes) {
		return fmt.Errorf("invalid size thresholds: require 0 < small < medium < large < max")
	}

	resolvedLockPath, err := resolveLockPath(lockPath)
	if err != nil {
		return fmt.Errorf("resolve lock path: %v", err)
	}
	lockEntries, err := parseLockFile(resolvedLockPath)
	if err != nil {
		return fmt.Errorf("parse lock: %v", err)
	}

	resolvedProfilePath, profile, languages, err := resolveLanguageList(profilePath, langsRaw, langsFile, lockEntries)
	if err != nil {
		return fmt.Errorf("resolve languages: %v", err)
	}
	if len(languages) == 0 {
		return fmt.Errorf("no languages selected")
	}
	if printLangs {
		for _, lang := range languages {
			fmt.Println(lang)
		}
		return nil
	}
	profileSources := groupProfileSources(profile.Sources)

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("create out dir: %v", err)
	}
	manifestPath := filepath.Join(outDir, "manifest.json")

	createdWorkDir := false
	if strings.TrimSpace(workDir) == "" {
		workDir, err = os.MkdirTemp("", "gotreesitter-real-corpus-*")
		if err != nil {
			return fmt.Errorf("create work dir: %v", err)
		}
		createdWorkDir = true
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return fmt.Errorf("create work dir: %v", err)
	}
	if createdWorkDir && !keepWorkDir {
		defer os.RemoveAll(workDir)
	}

	manifest := corpusManifest{
		GeneratedAt:       time.Now().UTC().Format(time.RFC3339),
		LockPath:          resolvedLockPath,
		ProfilePath:       resolvedProfilePath,
		WorkDir:           workDir,
		Languages:         append([]string(nil), languages...),
		IncludeFixtures:   includeFixtures,
		MinSmallBytes:     minSmallBytes,
		MinMediumBytes:    minMediumBytes,
		MinLargeBytes:     minLargeBytes,
		MaxBytes:          maxBytes,
		MaxFilesPerBucket: maxFilesPerBucket,
		Entries:           make([]corpusManifestEntry, 0, len(languages)*3*maxFilesPerBucket),
	}
	var existingManifest corpusManifest
	var hasExistingManifest bool
	// Loaded unconditionally so a failed default-mode refresh can
	// preserve the previous entries for failed languages.
	existing, existingOK, err := loadExistingCorpusManifest(manifestPath)
	if err != nil {
		var syntax *json.SyntaxError
		var mismatch *json.UnmarshalTypeError
		if mergeExisting || (!errors.As(err, &syntax) && !errors.As(err, &mismatch)) {
			return fmt.Errorf("load existing manifest: %v", err)
		}
		fmt.Fprintf(os.Stderr, "[warn] ignoring invalid existing manifest: %v\n", err)
	}
	existingManifest, hasExistingManifest = existing, existingOK

	repoRoot := filepath.Join(workDir, "repos")
	if err := os.MkdirAll(repoRoot, 0o755); err != nil {
		return fmt.Errorf("create repo root: %v", err)
	}
	repoMetaCache := map[string]repoMetadata{}

	successfulLanguages := make([]string, 0, len(languages))
	published := make([]publishedCorpusLanguage, 0, len(languages))
	failedLanguages := make([]string, 0)
	markFailed := func(lang string) {
		manifest.Missing = append(manifest.Missing, lang)
		failedLanguages = append(failedLanguages, lang)
	}

	for _, lang := range languages {
		entry, ok := lockEntries[lang]
		if !ok {
			markFailed(lang)
			fmt.Fprintf(os.Stderr, "[warn] language %q missing from lock; skipping\n", lang)
			continue
		}

		repoDir := filepath.Join(repoRoot, safeName(lang+"-"+shortCommit(entry.Commit)))
		if err := checkoutRepoAtCommit(entry.RepoURL, entry.Commit, repoDir); err != nil {
			markFailed(lang)
			fmt.Fprintf(os.Stderr, "[warn] checkout failed for %q: %v\n", lang, err)
			continue
		}

		candidates, warnings, err := collectLanguageCorpusCandidates(
			lang,
			entry,
			repoDir,
			profileSources,
			repoRoot,
			repoCachePath,
			maxBytes,
			minSmallBytes,
			minMediumBytes,
			minLargeBytes,
			includeFixtures,
			externalOnly,
		)
		if err != nil {
			markFailed(lang)
			fmt.Fprintf(os.Stderr, "[warn] collect candidates failed for %q: %v\n", lang, err)
			continue
		}
		for _, warning := range warnings {
			fmt.Fprintf(os.Stderr, "[warn] %s\n", warning)
		}
		if len(candidates) == 0 {
			markFailed(lang)
			fmt.Fprintf(os.Stderr, "[warn] no corpus candidates for %q\n", lang)
			continue
		}

		selected := selectFilesByBucket(candidates, maxFilesPerBucket, minSmallBytes, minMediumBytes, minLargeBytes)
		if len(selected) == 0 {
			markFailed(lang)
			fmt.Fprintf(os.Stderr, "[warn] no selected corpus files for %q\n", lang)
			continue
		}

		stageDir, err := createCorpusLanguageStage(outDir, lang)
		if err != nil {
			markFailed(lang)
			fmt.Fprintf(os.Stderr, "[warn] stage output for %q failed: %v\n", lang, err)
			continue
		}
		entries, err := writeSelectedCorpusFilesToStage(stageDir, lang, selected, repoDir, entry, repoMetaCache, maxBytes)
		if err != nil {
			_ = os.RemoveAll(stageDir)
			markFailed(lang)
			fmt.Fprintf(os.Stderr, "[warn] materialize %q failed (prior generation preserved): %v\n", lang, err)
			continue
		}
		publishedLang, err := publishCorpusLanguageOutputWithBackup(stageDir, outDir, lang)
		if err != nil {
			_ = os.RemoveAll(stageDir)
			markFailed(lang)
			fmt.Fprintf(os.Stderr, "[warn] publish %q failed (prior generation preserved): %v\n", lang, err)
			continue
		}
		published = append(published, publishedLang)
		manifest.Entries = append(manifest.Entries, entries...)
		successfulLanguages = append(successfulLanguages, lang)
		fmt.Printf("[ok] %s: selected=%d candidates=%d\n", lang, len(selected), len(candidates))
	}

	if hasExistingManifest {
		if mergeExisting {
			manifest = corpusManifestAfterRefresh(existingManifest, manifest, successfulLanguages)
		} else if len(failedLanguages) > 0 {
			// Default mode: a failed refresh must not discard the
			// previous manifest entries for the languages that failed
			// (their published directories were never touched).
			manifest = preserveFailedCorpusManifestEntries(existingManifest, manifest, failedLanguages)
		}
	}

	sort.Slice(manifest.Entries, func(i, j int) bool {
		a, b := manifest.Entries[i], manifest.Entries[j]
		if a.Language != b.Language {
			return a.Language < b.Language
		}
		if a.Bucket != b.Bucket {
			return a.Bucket < b.Bucket
		}
		return a.SourcePath < b.SourcePath
	})
	sort.Strings(manifest.Missing)

	if err := finalizeCorpusManifest(manifestPath, manifest, published); err != nil {
		return err
	}

	fmt.Printf("\nWrote real corpus: %s\n", outDir)
	fmt.Printf("Manifest: %s\n", manifestPath)
	fmt.Printf("Languages requested: %d\n", len(languages))
	fmt.Printf("Entries selected: %d\n", len(manifest.Entries))
	if len(manifest.Missing) > 0 {
		fmt.Printf("Missing/failed: %d (%s)\n", len(manifest.Missing), strings.Join(manifest.Missing, ", "))
	}
	if len(failedLanguages) > 0 {
		return fmt.Errorf("corpus refresh failed for %d language(s): %s (prior published generations preserved)", len(failedLanguages), strings.Join(failedLanguages, ", "))
	}
	return nil
}

func loadExistingCorpusManifest(path string) (corpusManifest, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return corpusManifest{}, false, nil
		}
		return corpusManifest{}, false, err
	}
	var manifest corpusManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return corpusManifest{}, false, fmt.Errorf("decode %s: %w", path, err)
	}
	return manifest, true, nil
}

func mergeExistingCorpusManifest(existing, current corpusManifest, replaceLanguages []string) corpusManifest {
	replace := make(map[string]struct{}, len(replaceLanguages))
	for _, lang := range replaceLanguages {
		lang = strings.TrimSpace(lang)
		if lang != "" {
			replace[lang] = struct{}{}
		}
	}

	merged := current
	merged.Languages = sortedUnion(existing.Languages, current.Languages)
	merged.Entries = make([]corpusManifestEntry, 0, len(existing.Entries)+len(current.Entries))
	for _, entry := range existing.Entries {
		if _, ok := replace[entry.Language]; ok {
			continue
		}
		merged.Entries = append(merged.Entries, entry)
	}
	merged.Entries = append(merged.Entries, current.Entries...)
	merged.Missing = make([]string, 0, len(existing.Missing)+len(current.Missing))
	for _, lang := range existing.Missing {
		if _, ok := replace[lang]; ok {
			continue
		}
		merged.Missing = append(merged.Missing, lang)
	}
	merged.Missing = append(merged.Missing, current.Missing...)
	merged.Missing = sortedUnique(merged.Missing)
	return merged
}

// corpusManifestAfterRefresh merges a refresh result into the existing
// manifest, replacing only languages that published successfully. Failed
// languages keep their prior entries (and are reported in Missing by the
// caller); their prior directories are never touched on failure.
func corpusManifestAfterRefresh(existing, current corpusManifest, successfulLanguages []string) corpusManifest {
	return mergeExistingCorpusManifest(existing, current, successfulLanguages)
}

// preserveFailedCorpusManifestEntries keeps the previous manifest
// entries for languages whose refresh failed, independently of
// -merge-existing. Successful languages keep only their fresh entries;
// entries for languages not requested in this run are dropped, matching
// default (non-merge) semantics.
func preserveFailedCorpusManifestEntries(existing, current corpusManifest, failedLanguages []string) corpusManifest {
	failed := make(map[string]struct{}, len(failedLanguages))
	for _, lang := range failedLanguages {
		if lang != "" {
			failed[lang] = struct{}{}
		}
	}
	merged := current
	preserved := make([]corpusManifestEntry, 0, len(existing.Entries))
	for _, entry := range existing.Entries {
		if _, ok := failed[entry.Language]; ok {
			preserved = append(preserved, entry)
		}
	}
	merged.Entries = append(preserved, current.Entries...)
	return merged
}

func writeCorpusManifestAtomic(path string, manifest corpusManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".manifest-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func corpusLanguageOutputPath(outDir, lang string) (string, error) {
	cleanName := safeName(lang)
	if cleanName != lang || cleanName == "file" {
		return "", fmt.Errorf("unsafe language name %q", lang)
	}
	absOut, err := filepath.Abs(outDir)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(filepath.Join(outDir, cleanName))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absOut, absTarget)
	if err != nil {
		return "", err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("language output %q escapes %q", absTarget, absOut)
	}
	return absTarget, nil
}

// createCorpusLanguageStage creates a fresh staging directory beside the
// language destination (same filesystem, for atomic rename publication).
func createCorpusLanguageStage(outDir, lang string) (string, error) {
	if _, err := corpusLanguageOutputPath(outDir, lang); err != nil {
		return "", err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(outDir, ".stage-"+safeName(lang)+"-*")
}

// renameCorpusDir is replaced in tests to simulate a failed publish.
var renameCorpusDir = os.Rename

// publishedCorpusLanguage records one published language directory and the
// sibling backup of its previous generation, retained until the manifest
// referencing the new generation has been published successfully.
type publishedCorpusLanguage struct {
	language   string
	finalPath  string
	backupPath string
}

// corpusManifestWriter writes the corpus manifest; replaced in tests to
// simulate a manifest publication failure.
var corpusManifestWriter = writeCorpusManifestAtomic

// publishCorpusLanguageOutput moves a staged language directory into place
// and discards the previous generation's backup. Callers that still have
// to publish a manifest use publishCorpusLanguageOutputWithBackup instead,
// so a manifest failure can roll the directory back.
func publishCorpusLanguageOutput(stagedDir, outDir, lang string) error {
	published, err := publishCorpusLanguageOutputWithBackup(stagedDir, outDir, lang)
	if err != nil {
		return err
	}
	removePublishedCorpusBackups([]publishedCorpusLanguage{published})
	return nil
}

// publishCorpusLanguageOutputWithBackup moves a staged language directory
// into place. An existing destination is first moved to a sibling backup
// which is retained (not deleted) until the caller reports manifest
// success via finalizeCorpusManifest; the backup is restored if this
// publish itself fails, so a failed publish never loses the prior
// generation.
func publishCorpusLanguageOutputWithBackup(stagedDir, outDir, lang string) (publishedCorpusLanguage, error) {
	finalPath, err := corpusLanguageOutputPath(outDir, lang)
	if err != nil {
		return publishedCorpusLanguage{}, err
	}
	if filepath.Clean(stagedDir) == filepath.Clean(finalPath) {
		return publishedCorpusLanguage{}, fmt.Errorf("staging directory %q is the publish destination", stagedDir)
	}
	backup := ""
	if _, err := os.Lstat(finalPath); err == nil {
		var suffix [4]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return publishedCorpusLanguage{}, err
		}
		backup = finalPath + ".prev-" + hex.EncodeToString(suffix[:])
		if err := renameCorpusDir(finalPath, backup); err != nil {
			return publishedCorpusLanguage{}, err
		}
	} else if !os.IsNotExist(err) {
		return publishedCorpusLanguage{}, err
	}
	if err := renameCorpusDir(stagedDir, finalPath); err != nil {
		if backup != "" {
			if rerr := renameCorpusDir(backup, finalPath); rerr != nil {
				return publishedCorpusLanguage{}, fmt.Errorf("publish %s: %w (restore from %s failed: %v)", finalPath, err, backup, rerr)
			}
		}
		return publishedCorpusLanguage{}, err
	}
	return publishedCorpusLanguage{language: lang, finalPath: finalPath, backupPath: backup}, nil
}

func removePublishedCorpusBackups(published []publishedCorpusLanguage) {
	for _, pub := range published {
		if pub.backupPath != "" {
			if err := os.RemoveAll(pub.backupPath); err != nil {
				fmt.Fprintf(os.Stderr, "[warn] published %s but could not remove backup %s: %v\n", pub.finalPath, pub.backupPath, err)
			}
		}
	}
}

// rollbackPublishedCorpusLanguages restores each published language's
// previous generation from its retained backup (or removes the new
// generation when there was no previous one), in reverse publish order.
func rollbackPublishedCorpusLanguages(published []publishedCorpusLanguage) error {
	var failures []string
	for i := len(published) - 1; i >= 0; i-- {
		pub := published[i]
		if err := os.RemoveAll(pub.finalPath); err != nil {
			failures = append(failures, fmt.Sprintf("remove %s: %v", pub.finalPath, err))
			continue
		}
		if pub.backupPath != "" {
			if err := renameCorpusDir(pub.backupPath, pub.finalPath); err != nil {
				failures = append(failures, fmt.Sprintf("restore %s from %s: %v", pub.finalPath, pub.backupPath, err))
			}
		}
	}
	if len(failures) > 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}

// finalizeCorpusManifest publishes the manifest referencing every language
// directory in published. Backups are discarded only after the manifest
// rename succeeds; on failure the published directories are rolled back
// so the surviving previous manifest still matches the files on disk.
func finalizeCorpusManifest(manifestPath string, manifest corpusManifest, published []publishedCorpusLanguage) error {
	if err := corpusManifestWriter(manifestPath, manifest); err != nil {
		if rerr := rollbackPublishedCorpusLanguages(published); rerr != nil {
			return fmt.Errorf("write manifest: %w (rollback failed: %v)", err, rerr)
		}
		return fmt.Errorf("write manifest: %w", err)
	}
	removePublishedCorpusBackups(published)
	return nil
}

// readSelectedCorpusContent reads a selected candidate through the trusted
// path: primary-repo files must match their pinned blob byte for byte and are
// read from the pinned commit; other files are read as contained regular
// files bounded by maxBytes.
func readSelectedCorpusContent(cf corpusFile, primaryRoot string, entry lockEntry, maxBytes int) ([]byte, error) {
	root := cf.SourceRoot
	if root == "" {
		return nil, fmt.Errorf("candidate %q has no source root", cf.RelPath)
	}
	relSlash := filepath.ToSlash(cf.RelPath)
	if strings.TrimSpace(cf.PinnedCommit) != "" {
		if err := realcorpus.VerifyRegularFileMatchesCommitted(root, cf.PinnedCommit, relSlash); err != nil {
			return nil, err
		}
		return realcorpus.ReadCommittedFile(root, cf.PinnedCommit, relSlash, int64(maxBytes))
	}
	if primaryRoot != "" && sameDir(root, primaryRoot) && strings.TrimSpace(entry.Commit) != "" {
		if err := realcorpus.VerifyRegularFileMatchesCommitted(root, entry.Commit, relSlash); err != nil {
			return nil, err
		}
		return realcorpus.ReadCommittedFile(root, entry.Commit, relSlash, int64(maxBytes))
	}
	return realcorpus.ReadRegularSourceBounded(root, relSlash, int64(maxBytes))
}

// writeSelectedCorpusFilesToStage materializes selected files into stageDir
// (a direct child of the corpus output directory) and returns manifest
// entries addressed at their final published paths. On any error nothing is
// published and the caller discards the staging directory.
func writeSelectedCorpusFilesToStage(stageDir, lang string, selected []selectedCorpusFile, primaryRoot string, entry lockEntry, repoMetaCache map[string]repoMetadata, maxBytes int) ([]corpusManifestEntry, error) {
	if repoMetaCache == nil {
		repoMetaCache = map[string]repoMetadata{}
	}
	outDir := filepath.Dir(filepath.Clean(stageDir))
	finalDir := filepath.Join(outDir, lang)
	entries := make([]corpusManifestEntry, 0, len(selected))
	usedNames := make(map[string]bool)
	for _, sf := range selected {
		content, err := readSelectedCorpusContent(sf.corpusFile, primaryRoot, entry, maxBytes)
		if err != nil {
			return nil, fmt.Errorf("read selected file %q: %w", sf.RelPath, err)
		}
		outputs := materializeCorpusOutputs(sf, content)
		for _, out := range outputs {
			sum := sha256.Sum256(out.Content)
			name := disambiguateOutputName(usedNames, sf.RelPath, out.Name)
			usedNames[name] = true
			outputPath := filepath.Join(finalDir, name)
			if err := os.WriteFile(filepath.Join(stageDir, name), out.Content, 0o644); err != nil {
				return nil, fmt.Errorf("write %s: %w", outputPath, err)
			}
			entries = append(entries, corpusManifestEntry{
				Language:     lang,
				Bucket:       sf.Bucket,
				Bytes:        int64(len(out.Content)),
				SHA256:       hex.EncodeToString(sum[:]),
				SourceRepo:   sourceRepoURL(sf.corpusFile, primaryRoot, entry, repoMetaCache),
				SourceCommit: sourceRepoCommit(sf.corpusFile, primaryRoot, entry, repoMetaCache),
				SourcePath:   sf.RelPath,
				OutputPath:   outputPath,
				Undersized:   sf.UndersizedWitness,
			})
		}
	}
	return entries, nil
}

func sortedUnion(left, right []string) []string {
	return sortedUnique(append(append([]string(nil), left...), right...))
}

func sortedUnique(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

type repoMetadata struct {
	URL    string
	Commit string
}

// primarySourceMetadata returns the lock identity for a primary-repo file
// only when the checkout verifies against that lock; otherwise it returns
// the observed remote/HEAD, never the lock values unverified.
func primarySourceMetadata(cf corpusFile, primaryRoot string, entry lockEntry, cache map[string]repoMetadata) repoMetadata {
	root := filepath.Clean(cf.SourceRoot)
	key := "primary:" + root
	if meta, ok := cache[key]; ok {
		return meta
	}
	meta := repoMetadata{URL: entry.RepoURL, Commit: entry.Commit}
	if id, err := realcorpus.VerifyCheckout(root, entry.RepoURL, entry.Commit); err != nil {
		meta.URL = id.ActualRemote
		if meta.URL == "" {
			meta.URL = "local:" + filepath.Base(root)
		}
		meta.Commit = id.ActualCommit
		if meta.Commit == "" {
			meta.Commit = inferredLocalCacheCommit(filepath.Base(root))
		}
	}
	cache[key] = meta
	return meta
}

func sourceRepoURL(cf corpusFile, primaryRoot string, entry lockEntry, cache map[string]repoMetadata) string {
	if strings.TrimSpace(cf.PinnedCommit) != "" && strings.TrimSpace(cf.PinnedRepoURL) != "" {
		return cf.PinnedRepoURL
	}
	if cf.SourceRoot == "" {
		return entry.RepoURL
	}
	if sameDir(cf.SourceRoot, primaryRoot) {
		return primarySourceMetadata(cf, primaryRoot, entry, cache).URL
	}
	return "local:" + filepath.Base(cf.SourceRoot)
}

func sourceRepoCommit(cf corpusFile, primaryRoot string, entry lockEntry, cache map[string]repoMetadata) string {
	if strings.TrimSpace(cf.PinnedCommit) != "" {
		return cf.PinnedCommit
	}
	if cf.SourceRoot == "" {
		return entry.Commit
	}
	if sameDir(cf.SourceRoot, primaryRoot) {
		return primarySourceMetadata(cf, primaryRoot, entry, cache).Commit
	}
	return ""
}

func repoMetadataForRoot(root string, cache map[string]repoMetadata) repoMetadata {
	root = filepath.Clean(root)
	if meta, ok := cache[root]; ok {
		return meta
	}
	base := filepath.Base(root)
	meta := repoMetadata{URL: "local:" + base}
	if isGitRepo(root) {
		if remote := strings.TrimSpace(gitOutput(root, "config", "--get", "remote.origin.url")); remote != "" {
			meta.URL = remote
		}
		meta.Commit = strings.TrimSpace(gitOutput(root, "rev-parse", "--verify", "HEAD"))
	}
	cache[root] = meta
	return meta
}

func gitOutput(dir string, args ...string) string {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func sameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func resolveLanguageList(profilePath, langsRaw, langsFile string, lockEntries map[string]lockEntry) (string, profileFile, []string, error) {
	if strings.TrimSpace(langsFile) != "" {
		if strings.TrimSpace(profilePath) != "" {
			return "", profileFile{}, nil, fmt.Errorf("set only one of -profile or -langs-file")
		}
		if !isDefaultLanguageSelector(langsRaw) {
			return "", profileFile{}, nil, fmt.Errorf("set only one of -langs or -langs-file")
		}
		p, err := resolvePath(langsFile, []string{langsFile})
		if err != nil {
			return "", profileFile{}, nil, err
		}
		langs, err := loadLanguageListFile(p)
		if err != nil {
			return "", profileFile{}, nil, err
		}
		profile := profileFile{Name: "file", Languages: langs}
		return "", profile, profile.Languages, nil
	}
	if strings.TrimSpace(profilePath) != "" {
		p, err := resolvePath(profilePath, []string{profilePath})
		if err != nil {
			return "", profileFile{}, nil, err
		}
		profile, err := loadProfile(p)
		if err != nil {
			return "", profileFile{}, nil, err
		}
		if !isDefaultLanguageSelector(langsRaw) {
			selected := parseInlineLanguageSelector(langsRaw)
			if len(selected) == 0 {
				return "", profileFile{}, nil, fmt.Errorf("profile language subset is empty")
			}
			available := make(map[string]struct{}, len(profile.Languages))
			for _, name := range profile.Languages {
				available[name] = struct{}{}
			}
			for _, name := range selected {
				if _, ok := available[name]; !ok {
					return "", profileFile{}, nil, fmt.Errorf("language %q is not in profile %s", name, p)
				}
			}
			return p, profile, selected, nil
		}
		return p, profile, dedupe(profile.Languages), nil
	}
	value := strings.TrimSpace(langsRaw)
	switch value {
	case "all", "lock", "locked", "all206":
		langs := languagesFromLock(lockEntries)
		if len(langs) == 0 {
			return "", profileFile{}, nil, fmt.Errorf("no languages available from lock")
		}
		profile := profileFile{Name: "all", Languages: langs}
		return "", profile, profile.Languages, nil
	case "", "top50", "top":
		listPath, err := resolveTop50Path()
		if err != nil {
			return "", profileFile{}, nil, err
		}
		langs, err := loadTop50List(listPath)
		if err != nil {
			return "", profileFile{}, nil, err
		}
		profile := profileFile{Name: "top50", Languages: dedupe(langs)}
		return "", profile, profile.Languages, nil
	default:
		out := parseInlineLanguageSelector(value)
		profile := profileFile{Name: "inline", Languages: dedupe(out)}
		return "", profile, profile.Languages, nil
	}
}

func parseInlineLanguageSelector(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name != "" {
			out = append(out, name)
		}
	}
	return dedupe(out)
}

func isDefaultLanguageSelector(value string) bool {
	value = strings.TrimSpace(value)
	return value == "" || value == "top50"
}

func languagesFromLock(lockEntries map[string]lockEntry) []string {
	out := make([]string, 0, len(lockEntries))
	for name := range lockEntries {
		name = strings.TrimSpace(name)
		if name != "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func loadLanguageListFile(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := strings.ReplaceAll(string(data), ",", " ")
	var out []string
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		out = append(out, strings.Fields(line)...)
	}
	out = dedupe(out)
	if len(out) == 0 {
		return nil, fmt.Errorf("language list %s is empty", path)
	}
	return out, nil
}

func loadProfile(path string) (profileFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return profileFile{}, err
	}
	var profile profileFile
	if err := json.Unmarshal(b, &profile); err != nil {
		return profileFile{}, fmt.Errorf("decode profile json: %w", err)
	}
	if len(profile.Languages) == 0 {
		return profileFile{}, fmt.Errorf("profile %s has no languages", path)
	}
	for i, src := range profile.Sources {
		if strings.TrimSpace(src.Language) == "" {
			return profileFile{}, fmt.Errorf("profile %s source[%d] missing language", path, i)
		}
		if strings.TrimSpace(src.RepoURL) == "" {
			return profileFile{}, fmt.Errorf("profile %s source[%d] missing repo_url", path, i)
		}
		if strings.TrimSpace(src.Commit) == "" {
			return profileFile{}, fmt.Errorf("profile %s source[%d] missing commit", path, i)
		}
	}
	return profile, nil
}

func resolveLockPath(raw string) (string, error) {
	if strings.TrimSpace(raw) != "" {
		return resolvePath(raw, []string{raw})
	}
	return resolvePath("grammars/languages.lock", []string{
		"grammars/languages.lock",
		filepath.Join("..", "grammars", "languages.lock"),
	})
}

func resolveTop50Path() (string, error) {
	return resolvePath("grammars/update_tier1_top50.txt", []string{
		"grammars/update_tier1_top50.txt",
		filepath.Join("..", "grammars", "update_tier1_top50.txt"),
	})
}

func resolvePath(label string, candidates []string) (string, error) {
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not find %s (tried: %s)", label, strings.Join(candidates, ", "))
}

func parseLockFile(path string) (map[string]lockEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := map[string]lockEntry{}
	scanner := bufio.NewScanner(f)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return nil, fmt.Errorf("%s:%d: invalid lock row", path, lineNo)
		}
		entry := lockEntry{
			Name:    fields[0],
			RepoURL: fields[1],
			Commit:  fields[2],
			Subdir:  "src",
		}
		if len(fields) >= 4 {
			entry.Subdir = fields[3]
		}
		if len(fields) >= 5 {
			rawExts := strings.Split(fields[4], ",")
			entry.Exts = make([]string, 0, len(rawExts))
			for _, ext := range rawExts {
				ext = strings.TrimSpace(ext)
				if ext == "" {
					continue
				}
				entry.Exts = append(entry.Exts, strings.ToLower(ext))
			}
		}
		out[entry.Name] = entry
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func loadTop50List(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func checkoutRepoAtCommit(repoURL, commit, dstDir string) error {
	if strings.TrimSpace(repoURL) == "" || strings.TrimSpace(commit) == "" {
		return errors.New("empty repo URL or commit")
	}
	if _, err := os.Stat(dstDir); err == nil {
		// Reused destinations must verify against the lock identity
		// (top-level directory, canonical origin, exact HEAD, no tracked
		// modifications); an arbitrary existing directory never passes.
		if _, err := realcorpus.VerifyCheckout(dstDir, repoURL, commit); err != nil {
			return fmt.Errorf("existing checkout %s does not verify: %w", dstDir, err)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(filepath.Clean(dstDir))
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	// Initialize beside the destination and publish by rename only after
	// the staged checkout verifies, so a failed init leaves no partial
	// destination behind.
	stageDir, err := os.MkdirTemp(parent, ".checkout-*")
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stageDir)
		}
	}()
	run := func(args ...string) error {
		cmd := exec.Command("git", args...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%w: %s", err, msg)
	}
	runRetry := func(attempts int, args ...string) error {
		if attempts < 1 {
			attempts = 1
		}
		var lastErr error
		for i := 0; i < attempts; i++ {
			if err := run(args...); err == nil {
				return nil
			} else {
				lastErr = err
				if !retryableGitCheckoutError(err) || i == attempts-1 {
					break
				}
			}
			delay := time.Duration(i+1) * time.Second
			if delay > 5*time.Second {
				delay = 5 * time.Second
			}
			time.Sleep(delay)
		}
		return lastErr
	}
	if err := run("-C", stageDir, "init"); err != nil {
		return fmt.Errorf("git init: %w", err)
	}
	if err := run("-C", stageDir, "remote", "add", "origin", repoURL); err != nil {
		return fmt.Errorf("git remote add: %w", err)
	}
	if err := runRetry(5, "-C", stageDir, "fetch", "--depth=1", "origin", commit); err != nil {
		return fmt.Errorf("git fetch %s: %w", shortCommit(commit), err)
	}
	if err := run("-C", stageDir, "checkout", "--detach", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("git checkout: %w", err)
	}
	if _, err := realcorpus.VerifyCheckout(stageDir, repoURL, commit); err != nil {
		return fmt.Errorf("staged checkout does not verify: %w", err)
	}
	if err := os.Rename(stageDir, dstDir); err != nil {
		return err
	}
	published = true
	return nil
}

func collectCandidates(repoDir string, exts []string, maxBytes int, includeFixtures bool) ([]corpusFile, error) {
	return collectCandidatesWithNames(repoDir, exts, nil, maxBytes, includeFixtures)
}

func collectCandidatesWithNames(repoDir string, exts, names []string, maxBytes int, includeFixtures bool) ([]corpusFile, error) {
	return collectCandidatesWithMatchers(repoDir, exts, names, nil, maxBytes, includeFixtures)
}

func collectCandidatesWithMatchers(repoDir string, exts, names, paths []string, maxBytes int, includeFixtures bool) ([]corpusFile, error) {
	return collectCandidatesWithMatchersFromRoot(repoDir, repoDir, exts, names, paths, maxBytes, defaultSmallMin, includeFixtures)
}

type candidateWalkKind int

const (
	walkOrdinary candidateWalkKind = iota
	walkPriority
	walkFixture
)

func collectCandidatesWithMatchersFromRoot(sourceRoot, walkRoot string, exts, names, paths []string, maxBytes int, minSmallBytes int, includeFixtures bool) ([]corpusFile, error) {
	return collectTreeCandidates(sourceRoot, walkRoot, "", exts, names, paths, maxBytes, minSmallBytes, includeFixtures)
}

func collectTreeCandidates(sourceRoot, walkRoot, commit string, exts, names, paths []string, maxBytes, minSmallBytes int, includeFixtures bool) ([]corpusFile, error) {
	var committed map[string]int64
	if commit != "" {
		files, err := realcorpus.CommittedRegularFiles(sourceRoot, commit)
		if err != nil {
			return nil, err
		}
		committed = make(map[string]int64, len(files))
		for _, f := range files {
			committed[f.Path] = f.Size
		}
	}

	if minSmallBytes <= 0 {
		minSmallBytes = defaultSmallMin
	}
	seen := map[string]struct{}{}
	out := make([]corpusFile, 0, 256)
	// The canonical matcher is authoritative for every ordinary source
	// path, in priority directories and the general walk alike.
	matcher := realcorpus.NewFileMatcherFromParts(exts, names, paths)
	extSet := map[string]struct{}{}
	for _, ext := range exts {
		extSet[strings.ToLower(strings.TrimSpace(ext))] = struct{}{}
	}
	nameSet := map[string]struct{}{}
	for _, name := range names {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		nameSet[name] = struct{}{}
	}
	pathSet := map[string]struct{}{}
	for _, path := range paths {
		path = normalizeRelativeMatcherPath(path)
		if path == "" {
			continue
		}
		pathSet[path] = struct{}{}
	}

	// Broken symlinks and unreadable entries are normal in upstream checkouts,
	// so they are skipped, counted, and summarized on stderr. Only an
	// unreadable walk root fails the call.
	skipped := 0
	var skipNotes []string
	noteSkip := func(path string, err error) {
		skipped++
		if len(skipNotes) < 5 {
			skipNotes = append(skipNotes, fmt.Sprintf("  %s: %v", path, err))
		}
	}

	addFile := func(absPath string, d fs.DirEntry, kind candidateWalkKind) {
		if d.IsDir() {
			return
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return
		}
		rel, err := filepath.Rel(sourceRoot, absPath)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return
		}
		relSlash := filepath.ToSlash(rel)
		_, pathMatched := pathSet[normalizeRelativeMatcherPath(rel)]
		switch kind {
		case walkFixture:
			// Explicit fixture discovery for tree-sitter corpus text; this
			// is the only path that may admit files the ordinary matcher
			// would reject, and only under includeFixtures roots.
			if !isFixtureDiscoveryPath(relSlash) || !looksCorpusCandidatePath(relSlash, includeFixtures, nameSet) {
				return
			}
		case walkPriority:
			if !matcher.Empty() {
				if !matcher.Matches(relSlash) || !looksCorpusCandidatePath(relSlash, includeFixtures, nameSet) {
					return
				}
			} else if !looksCorpusCandidatePath(relSlash, includeFixtures, nameSet) {
				return
			}
		default:
			if !matcher.Empty() {
				if !matcher.Matches(relSlash) || !looksCorpusCandidatePath(relSlash, includeFixtures, nameSet) {
					return
				}
			} else if !looksGenericSourcePath(relSlash, includeFixtures) {
				return
			}
		}
		if _, ok := seen[rel]; ok {
			return
		}
		info, err := d.Info()
		if err != nil {
			noteSkip(absPath, err)
			return
		}
		if !info.Mode().IsRegular() {
			return
		}
		size := info.Size()
		// Eligibility follows the bytes published, even after checkout conversion.
		if committed != nil {
			blobSize, ok := committed[relSlash]
			if !ok || blobSize < 0 {
				return
			}
			size = blobSize
		}
		if size > int64(maxBytes) {
			return
		}
		// The configured minimum governs the source container file; corpus
		// snippets split from it at materialization may be smaller.
		undersized := size < int64(minSmallBytes)
		if undersized && !pathMatched && !allowUndersizedSourceCandidate(relSlash, extSet, nameSet) {
			return
		}
		if !realcorpus.LooksTextRegularSource(sourceRoot, relSlash) {
			return
		}
		seen[rel] = struct{}{}
		out = append(out, corpusFile{
			AbsPath:           absPath,
			RelPath:           rel,
			Size:              size,
			SourceRoot:        sourceRoot,
			UndersizedWitness: undersized,
		})
	}

	type priorityDir struct {
		path string
		kind candidateWalkKind
	}
	priorityDirs := []priorityDir{
		{path: "examples", kind: walkPriority},
		{path: "example", kind: walkPriority},
		{path: "samples", kind: walkPriority},
		{path: "spec", kind: walkPriority},
	}
	if includeFixtures {
		priorityDirs = append([]priorityDir{
			{path: "test/corpus", kind: walkFixture},
			{path: "tests/corpus", kind: walkFixture},
			{path: "corpus", kind: walkFixture},
			{path: "test/fixtures", kind: walkFixture},
			{path: "tests/fixtures", kind: walkFixture},
			{path: "fixtures", kind: walkFixture},
		}, priorityDirs...)
	}
	for _, dir := range priorityDirs {
		root := filepath.Join(walkRoot, filepath.FromSlash(dir.path))
		if st, err := os.Lstat(root); err != nil || st.Mode()&fs.ModeSymlink != 0 || !st.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				noteSkip(path, err)
				return nil
			}
			if d.IsDir() {
				return nil
			}
			addFile(path, d, dir.kind)
			return nil
		})
	}
	var rootErr error
	_ = filepath.WalkDir(walkRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == walkRoot {
				rootErr = err
				return err
			}
			noteSkip(path, err)
			return nil
		}
		if path != walkRoot && d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			base := strings.ToLower(d.Name())
			switch base {
			case ".git", "node_modules", "vendor", "target", "build", "dist", "queries":
				return filepath.SkipDir
			default:
				return nil
			}
		}
		addFile(path, d, walkOrdinary)
		return nil
	})
	if rootErr != nil {
		return nil, fmt.Errorf("walk %s: %w", walkRoot, rootErr)
	}
	if skipped > 0 {
		fmt.Fprintf(os.Stderr, "build_real_corpus: skipped %d unreadable entries under %s (first %d):\n%s\n",
			skipped, walkRoot, len(skipNotes), strings.Join(skipNotes, "\n"))
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Size != out[j].Size {
			return out[i].Size < out[j].Size
		}
		return out[i].RelPath < out[j].RelPath
	})
	return out, nil
}

func collectLanguageCorpusCandidates(
	lang string,
	entry lockEntry,
	repoDir string,
	profileSources map[string][]profileSource,
	repoRoot string,
	repoCachePath string,
	maxBytes int,
	minSmallBytes int,
	minMediumBytes int,
	minLargeBytes int,
	includeFixtures bool,
	externalOnly bool,
) ([]corpusFile, []string, error) {
	candidateExts, candidateNames, candidatePaths := candidateMatchersForLanguage(lang, entry.Exts)
	var candidates []corpusFile
	var err error
	if !externalOnly {
		candidates, err = collectTreeCandidates(repoDir, repoDir, entry.Commit, candidateExts, candidateNames, candidatePaths, maxBytes, minSmallBytes, includeFixtures)
		if err != nil {
			return nil, nil, err
		}
	}

	var warnings []string
	if externalOnly || needsRepoCacheFallback(candidates, minMediumBytes, minLargeBytes) {
		extra, err := collectCandidatesFromProfileSources(profileSources[lang], repoRoot, candidateExts, candidateNames, candidatePaths, maxBytes, minSmallBytes, includeFixtures)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("profile-source fallback failed for %q: %v", lang, err))
		} else if len(extra) > 0 {
			candidates = appendUniqueCorpusFiles(candidates, extra)
		}
	}
	if externalOnly || needsRepoCacheFallback(candidates, minMediumBytes, minLargeBytes) {
		extra, err := collectCandidatesFromRepoCache(repoCachePath, repoDir, candidateExts, candidateNames, candidatePaths, maxBytes, minSmallBytes, includeFixtures)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("repo-cache fallback failed for %q: %v", lang, err))
		} else if len(extra) > 0 {
			candidates = appendUniqueCorpusFiles(candidates, extra)
		}
	}
	return candidates, warnings, nil
}

func collectCandidatesFromProfileSources(sources []profileSource, checkoutRoot string, exts []string, names []string, paths []string, maxBytes int, minSmallBytes int, includeFixtures bool) ([]corpusFile, error) {
	if len(sources) == 0 {
		return nil, nil
	}
	out := make([]corpusFile, 0, 64)
	var failures []string
	for _, src := range sources {
		repoDir := filepath.Join(checkoutRoot, safeName(profileSourceCheckoutKey(src)))
		if err := checkoutRepoAtCommit(src.RepoURL, src.Commit, repoDir); err != nil {
			failures = append(failures, fmt.Sprintf("%s@%s: %v", src.RepoURL, shortCommit(src.Commit), err))
			continue
		}
		walkRoot := repoDir
		if strings.TrimSpace(src.Subdir) != "" {
			resolved, err := realcorpus.ResolveContainedDir(repoDir, src.Subdir)
			if err != nil {
				failures = append(failures, fmt.Sprintf("%s@%s: invalid subdir %q: %v", src.RepoURL, shortCommit(src.Commit), src.Subdir, err))
				continue
			}
			walkRoot = resolved
		}
		pinned, err := collectPinnedCandidates(repoDir, walkRoot, src.Commit, src.RepoURL, exts, names, paths, maxBytes, minSmallBytes, includeFixtures)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s@%s: %v", src.RepoURL, shortCommit(src.Commit), err))
			continue
		}
		out = appendUniqueCorpusFiles(out, pinned)
	}
	if len(out) == 0 && len(failures) > 0 {
		return nil, errors.New(strings.Join(failures, "; "))
	}
	return out, nil
}

func collectPinnedCandidates(root, walkRoot, commit, url string, exts, names, paths []string, maxBytes, minSmallBytes int, includeFixtures bool) ([]corpusFile, error) {
	if strings.TrimSpace(commit) == "" {
		return nil, errors.New("missing pinned commit")
	}
	candidates, err := collectTreeCandidates(root, walkRoot, commit, exts, names, paths, maxBytes, minSmallBytes, includeFixtures)
	if err != nil {
		return nil, err
	}
	for i := range candidates {
		candidates[i].PinnedCommit = strings.TrimSpace(commit)
		candidates[i].PinnedRepoURL = strings.TrimSpace(url)
	}
	return candidates, nil
}

func collectCandidatesFromRepoCache(repoCachePath, primaryRepoDir string, exts []string, names []string, paths []string, maxBytes int, minSmallBytes int, includeFixtures bool) ([]corpusFile, error) {
	if strings.TrimSpace(repoCachePath) == "" {
		return nil, nil
	}
	repoRoots, err := discoverRepoRoots(repoCachePath)
	if err != nil {
		return nil, err
	}
	out := make([]corpusFile, 0, 64)
	primaryBase := filepath.Base(filepath.Clean(primaryRepoDir))
	for _, root := range repoRoots {
		if sameDir(root, primaryRepoDir) || filepath.Base(filepath.Clean(root)) == primaryBase {
			continue
		}
		var candidates []corpusFile
		if isGitRepo(root) {
			meta := repoMetadataForRoot(root, map[string]repoMetadata{})
			candidates, err = collectPinnedCandidates(root, root, meta.Commit, meta.URL, exts, names, paths, maxBytes, minSmallBytes, includeFixtures)
		} else {
			candidates, err = collectCandidatesWithMatchersFromRoot(root, root, exts, names, paths, maxBytes, minSmallBytes, includeFixtures)
		}
		if err != nil {
			continue
		}
		out = append(out, candidates...)
	}
	return out, nil
}

func discoverRepoRoots(root string) ([]string, error) {
	root = filepath.Clean(root)
	if strings.TrimSpace(root) == "" {
		return nil, nil
	}
	if st, err := os.Lstat(root); err != nil {
		return nil, err
	} else if !st.IsDir() {
		return nil, fmt.Errorf("invalid cache root %q", root)
	}
	if isGitRepo(root) {
		return []string{root}, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		path := filepath.Join(root, ent.Name())
		out = append(out, path)
	}
	sort.Strings(out)
	return out, nil
}

func isGitRepo(path string) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() {
		return false
	}
	top := strings.TrimSpace(gitOutput(path, "rev-parse", "--show-toplevel"))
	info, err := os.Stat(top)
	return err == nil && os.SameFile(st, info)
}

func needsRepoCacheFallback(candidates []corpusFile, minMedium, minLarge int) bool {
	var hasMedium, hasLarge bool
	for _, cf := range candidates {
		switch {
		case cf.Size >= int64(minLarge):
			hasLarge = true
		case cf.Size >= int64(minMedium):
			hasMedium = true
		}
		if hasMedium && hasLarge {
			return false
		}
	}
	return !hasMedium || !hasLarge
}

func appendUniqueCorpusFiles(dst, extra []corpusFile) []corpusFile {
	seen := make(map[string]struct{}, len(dst)+len(extra))
	for _, cf := range dst {
		seen[corpusFileKey(cf)] = struct{}{}
	}
	for _, cf := range extra {
		key := corpusFileKey(cf)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		dst = append(dst, cf)
	}
	return dst
}

func groupProfileSources(sources []profileSource) map[string][]profileSource {
	if len(sources) == 0 {
		return nil
	}
	out := make(map[string][]profileSource, len(sources))
	for _, src := range sources {
		lang := strings.TrimSpace(src.Language)
		if lang == "" {
			continue
		}
		out[lang] = append(out[lang], src)
	}
	return out
}

func corpusFileKey(cf corpusFile) string {
	if strings.TrimSpace(cf.AbsPath) != "" {
		return filepath.Clean(cf.AbsPath)
	}
	return filepath.ToSlash(cf.RelPath)
}

func inferredLocalCacheCommit(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return "unknown"
	}
	if idx := strings.LastIndexByte(base, '-'); idx >= 0 && idx+1 < len(base) {
		suffix := base[idx+1:]
		if len(suffix) >= 7 && len(suffix) <= 40 && isHexString(suffix) {
			return suffix
		}
	}
	return "unknown"
}

func isHexString(s string) bool {
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return s != ""
}

func profileSourceCheckoutKey(src profileSource) string {
	base := strings.TrimSuffix(filepath.Base(strings.TrimSpace(src.RepoURL)), ".git")
	if base == "" {
		base = "source"
	}
	return base + "-" + shortCommit(src.Commit)
}

func candidateMatchersForLanguage(lang string, exts []string) ([]string, []string, []string) {
	return realcorpus.NewFileMatcher(lang, exts, registryExtensionsForLanguage(lang)).Matchers()
}

func normalizeRelativeMatcherPath(path string) string {
	path = strings.ReplaceAll(strings.TrimSpace(path), "\\", "/")
	path = strings.ToLower(filepath.ToSlash(filepath.Clean(filepath.FromSlash(path))))
	if path == "." {
		return ""
	}
	return path
}

func registryExtensionsForLanguage(lang string) []string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang == "" {
		return nil
	}
	for _, entry := range grammars.AllLanguages() {
		if strings.ToLower(strings.TrimSpace(entry.Name)) != lang {
			continue
		}
		out := make([]string, 0, len(entry.Extensions))
		for _, ext := range entry.Extensions {
			ext = strings.ToLower(strings.TrimSpace(ext))
			if ext != "" {
				out = append(out, ext)
			}
		}
		return out
	}
	return nil
}

func allowUndersizedSourceCandidate(rel string, extSet, nameSet map[string]struct{}) bool {
	rel = strings.ToLower(filepath.ToSlash(rel))
	if !isAllowedSourceTestPath(rel) {
		return false
	}
	if strings.HasSuffix(rel, ".cmake") {
		_, hasExt := extSet[".cmake"]
		_, hasName := nameSet["cmakelists.txt"]
		return hasExt || hasName
	}
	return false
}

type materializedCorpusOutput struct {
	Name    string
	Content []byte
}

type treeSitterCorpusCase struct {
	Title  string
	Source []byte
}

// disambiguateOutputName keeps distinct selected files with colliding
// basenames (e.g. many kubernetes API groups shipping generated.pb.go) from
// silently overwriting each other in the language output directory. On
// collision the name gains source-path components, innermost first, then a
// numeric suffix as a last resort.
func disambiguateOutputName(used map[string]bool, relPath, name string) string {
	if !used[name] {
		return name
	}
	bucket, rest, hasBucket := strings.Cut(name, "__")
	dirParts := strings.Split(filepath.ToSlash(filepath.Dir(relPath)), "/")
	for i := len(dirParts) - 1; i >= 0; i-- {
		qual := safeName(strings.Join(dirParts[i:], "_"))
		if qual == "" || qual == "." {
			continue
		}
		candidate := name + "__" + qual
		if hasBucket {
			candidate = bucket + "__" + qual + "__" + rest
		}
		if !used[candidate] {
			return candidate
		}
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s__dup%d", name, i)
		if !used[candidate] {
			return candidate
		}
	}
}

func materializeCorpusOutputs(sf selectedCorpusFile, content []byte) []materializedCorpusOutput {
	baseName := fmt.Sprintf("%s__%s", sf.Bucket, safeName(filepath.Base(sf.RelPath)))
	cases, ok := splitTreeSitterCorpusSources(content)
	if !ok {
		return []materializedCorpusOutput{{Name: baseName, Content: content}}
	}

	out := make([]materializedCorpusOutput, 0, len(cases))
	for i, c := range cases {
		name := fmt.Sprintf("%s__case%d", baseName, i+1)
		if title := safeName(c.Title); title != "" {
			name += "__" + title
		}
		out = append(out, materializedCorpusOutput{
			Name:    name,
			Content: c.Source,
		})
	}
	return out
}

func splitTreeSitterCorpusSources(content []byte) ([]treeSitterCorpusCase, bool) {
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	lines := strings.SplitAfter(text, "\n")
	cases := make([]treeSitterCorpusCase, 0, 4)

	for i := 0; i < len(lines); {
		if !isRepeatedLine(lines[i], '=') {
			i++
			continue
		}
		if i+2 >= len(lines) || !isRepeatedLine(lines[i+2], '=') {
			return nil, false
		}
		title := strings.TrimSpace(lines[i+1])
		i += 3
		if i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
		start := i
		for i < len(lines) && !isRepeatedLine(lines[i], '-') {
			i++
		}
		if i >= len(lines) {
			return nil, false
		}
		source := strings.Join(lines[start:i], "")
		if strings.TrimSpace(source) == "" {
			return nil, false
		}
		cases = append(cases, treeSitterCorpusCase{
			Title:  title,
			Source: []byte(source),
		})
		i++
		for i < len(lines) && !isRepeatedLine(lines[i], '=') {
			i++
		}
	}

	return cases, len(cases) > 0
}

func isRepeatedLine(line string, want rune) bool {
	s := strings.TrimSpace(line)
	if len(s) < 3 {
		return false
	}
	for _, r := range s {
		if r != want {
			return false
		}
	}
	return true
}

// isFixtureDiscoveryPath reports whether a path lives under a tree-sitter
// corpus or fixture directory. It is only consulted for explicit fixture
// walks (includeFixtures); ordinary sources never use it.
func isFixtureDiscoveryPath(relPath string) bool {
	rel := strings.ToLower(filepath.ToSlash(relPath))
	for _, part := range strings.Split(rel, "/") {
		if part == "corpus" || part == "fixtures" || part == "fixture" {
			return true
		}
	}
	return false
}

func looksCorpusCandidatePath(relPath string, includeFixtures bool, specialNames map[string]struct{}) bool {
	rel := strings.ToLower(filepath.ToSlash(relPath))
	base := strings.ToLower(filepath.Base(rel))
	if strings.HasPrefix(base, ".") {
		// Dot-prefixed basenames are admitted only when the canonical
		// matcher explicitly names them (e.g. ".tmux.conf").
		if _, ok := specialNames[base]; !ok {
			return false
		}
	}
	switch base {
	case "readme", "readme.md", "readme.txt",
		"license", "license.md", "copying",
		"go.sum",
		"cargo.lock", "cargo.toml",
		"package-lock.json", "pnpm-lock.yaml", "yarn.lock",
		"pipfile.lock", "poetry.lock", "composer.lock",
		"gemfile.lock", "mix.lock":
		if _, ok := specialNames[base]; !ok {
			return false
		}
	case "go.mod":
		if _, ok := specialNames[base]; !ok {
			return false
		}
	}
	if strings.HasPrefix(rel, ".github/") ||
		strings.Contains(rel, "/.github/") ||
		strings.HasPrefix(rel, "bindings/") ||
		strings.Contains(rel, "/bindings/") ||
		strings.Contains(rel, "/node_modules/") ||
		strings.Contains(rel, "/vendor/") ||
		strings.Contains(rel, "/dist/") ||
		strings.Contains(rel, "/build/") {
		if !isAllowedSourceMetadataPath(rel) && !isAllowedSourceBindingPath(rel) {
			return false
		}
	}
	if !includeFixtures {
		if strings.HasPrefix(rel, "test/") ||
			strings.HasPrefix(rel, "tests/") ||
			strings.Contains(rel, "/test/") ||
			strings.Contains(rel, "/tests/") {
			if !isAllowedSourceTestPath(rel) {
				return false
			}
		}
		if strings.Contains(rel, "/corpus/") ||
			strings.Contains(rel, "/fixture") {
			return false
		}
	}
	return true
}

func isAllowedSourceTestPath(rel string) bool {
	rel = strings.ToLower(filepath.ToSlash(rel))
	return strings.HasPrefix(rel, "test/highlight/") ||
		strings.HasPrefix(rel, "tests/highlight/") ||
		strings.HasPrefix(rel, "test/tags/") ||
		strings.HasPrefix(rel, "tests/tags/") ||
		strings.Contains(rel, "/test/highlight/") ||
		strings.Contains(rel, "/tests/highlight/") ||
		strings.Contains(rel, "/test/tags/") ||
		strings.Contains(rel, "/tests/tags/")
}

func isAllowedSourceBindingPath(rel string) bool {
	rel = strings.ToLower(filepath.ToSlash(rel))
	return strings.HasPrefix(rel, "bindings/r/r/") ||
		strings.Contains(rel, "/bindings/r/r/") ||
		rel == "bindings/r/bootstrap.r" ||
		strings.HasSuffix(rel, "/bindings/r/bootstrap.r")
}

func isAllowedSourceMetadataPath(rel string) bool {
	rel = strings.ToLower(filepath.ToSlash(rel))
	if !strings.HasSuffix(rel, ".yml") && !strings.HasSuffix(rel, ".yaml") {
		return false
	}
	return strings.HasPrefix(rel, ".github/workflows/") ||
		strings.Contains(rel, "/.github/workflows/") ||
		strings.HasPrefix(rel, ".github/issue_template/") ||
		strings.Contains(rel, "/.github/issue_template/")
}

func looksGenericSourcePath(relPath string, includeFixtures bool) bool {
	if !looksCorpusCandidatePath(relPath, includeFixtures, nil) {
		return false
	}
	rel := strings.ToLower(filepath.ToSlash(relPath))
	if includeFixtures {
		if strings.Contains(rel, "/test/") ||
			strings.Contains(rel, "/tests/") ||
			strings.Contains(rel, "/corpus/") ||
			strings.Contains(rel, "/fixture") ||
			strings.Contains(rel, "/example") ||
			strings.Contains(rel, "/sample") {
			return true
		}
		return false
	}
	if strings.Contains(rel, "/example") ||
		strings.Contains(rel, "/sample") {
		return true
	}
	return false
}

func selectFilesByBucket(candidates []corpusFile, maxPerBucket, minSmall, minMedium, minLarge int) []selectedCorpusFile {
	small, medium, large := make([]corpusFile, 0), make([]corpusFile, 0), make([]corpusFile, 0)
	for _, cf := range candidates {
		if cf.UndersizedWitness {
			continue
		}
		switch classifyBucket(cf, minSmall, minMedium, minLarge) {
		case "small":
			small = append(small, cf)
		case "medium":
			medium = append(medium, cf)
		case "large":
			large = append(large, cf)
		}
	}

	pick := func(bucket string, pool []corpusFile) []selectedCorpusFile {
		if len(pool) == 0 {
			return nil
		}
		result := make([]selectedCorpusFile, 0, maxPerBucket)
		switch bucket {
		case "small":
			sort.Slice(pool, func(i, j int) bool {
				if pool[i].Size != pool[j].Size {
					return pool[i].Size < pool[j].Size
				}
				return pool[i].RelPath < pool[j].RelPath
			})
		case "medium":
			target := int64((minMedium + minLarge) / 2)
			sort.Slice(pool, func(i, j int) bool {
				di := abs64(pool[i].Size - target)
				dj := abs64(pool[j].Size - target)
				if di != dj {
					return di < dj
				}
				return pool[i].RelPath < pool[j].RelPath
			})
		case "large":
			sort.Slice(pool, func(i, j int) bool {
				if pool[i].Size != pool[j].Size {
					return pool[i].Size > pool[j].Size
				}
				return pool[i].RelPath < pool[j].RelPath
			})
		}
		for i := 0; i < len(pool) && len(result) < maxPerBucket; i++ {
			result = append(result, selectedCorpusFile{
				corpusFile: pool[i],
				Bucket:     bucket,
			})
		}
		return result
	}

	// Fallback pool: eligible candidates only. Ordinary files below the
	// configured minimum never re-enter here; explicit undersized witnesses
	// (UndersizedWitness) classify as small and remain eligible.
	all := make([]corpusFile, 0, len(candidates))
	for _, cf := range candidates {
		if classifyBucket(cf, minSmall, minMedium, minLarge) != "" {
			all = append(all, cf)
		}
	}
	out := make([]selectedCorpusFile, 0, maxPerBucket*3)
	used := map[string]struct{}{}
	for _, bucketPick := range [][]selectedCorpusFile{
		pick("small", small),
		pick("medium", medium),
		pick("large", large),
	} {
		for _, sf := range bucketPick {
			if _, ok := used[corpusFileKey(sf.corpusFile)]; ok {
				continue
			}
			used[corpusFileKey(sf.corpusFile)] = struct{}{}
			out = append(out, sf)
		}
	}

	target := maxPerBucket * 3
	if len(out) < target {
		sort.Slice(all, func(i, j int) bool {
			if all[i].Size != all[j].Size {
				return all[i].Size > all[j].Size
			}
			return all[i].RelPath < all[j].RelPath
		})
		for _, cf := range all {
			if len(out) >= target {
				break
			}
			if _, ok := used[corpusFileKey(cf)]; ok {
				continue
			}
			used[corpusFileKey(cf)] = struct{}{}
			out = append(out, selectedCorpusFile{
				corpusFile: cf,
				Bucket:     classifyBucket(cf, minSmall, minMedium, minLarge),
			})
		}
	}
	return out
}

type selectedCorpusFile struct {
	corpusFile
	Bucket string
}

func dedupe(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		name := strings.TrimSpace(item)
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

func safeName(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	out := strings.Trim(b.String(), "._")
	if out == "" {
		return "file"
	}
	return out
}

func shortCommit(commit string) string {
	commit = strings.TrimSpace(commit)
	if len(commit) <= 12 {
		return commit
	}
	return commit[:12]
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

func retryableGitCheckoutError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "could not resolve host") ||
		strings.Contains(msg, "temporary failure in name resolution") ||
		strings.Contains(msg, "name or service not known") ||
		strings.Contains(msg, "tls handshake timeout") ||
		strings.Contains(msg, "operation timed out") ||
		strings.Contains(msg, "connection reset by peer")
}

// classifyBucket returns the bucket for a candidate, or "" when the file is
// below the configured small minimum without an explicit undersized-witness
// exception.
func classifyBucket(cf corpusFile, minSmall, minMedium, minLarge int) string {
	switch {
	case cf.Size >= int64(minLarge):
		return "large"
	case cf.Size >= int64(minMedium):
		return "medium"
	case cf.Size >= int64(minSmall):
		return "small"
	case cf.UndersizedWitness:
		return "small"
	default:
		return ""
	}
}
