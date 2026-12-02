package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/grammarpatch"
	"golang.org/x/sync/errgroup"
)

// RunBatchManifest clones each grammar repo in the manifest, extracts parser
// tables, and writes generated Go grammar files to outDir.
func RunBatchManifest(manifestPath, outDir, pkg string, compact bool) error {
	entries, err := ParseManifest(manifestPath)
	if err != nil {
		return fmt.Errorf("parse manifest: %w", err)
	}
	if len(entries) == 0 {
		return fmt.Errorf("manifest is empty: %s", manifestPath)
	}

	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("mkdir outdir: %w", err)
	}
	blobDir := filepath.Join(outDir, "grammar_blobs")
	if err := os.MkdirAll(blobDir, 0755); err != nil {
		return fmt.Errorf("mkdir blob dir: %w", err)
	}

	tmpRoot, err := os.MkdirTemp("", "ts2go-batch-*")
	if err != nil {
		return fmt.Errorf("mktemp: %w", err)
	}
	defer os.RemoveAll(tmpRoot)

	compactor := NewLanguageCompactor()
	loaderSpecs := make([]embeddedLoaderSpec, 0, len(entries))

	grp, grpCtx := errgroup.WithContext(context.Background())
	grp.SetLimit(runtime.GOMAXPROCS(-1))
	var mu sync.Mutex
	for _, entry := range entries {
		if err := grpCtx.Err(); err != nil {
			break
		}
		if grammargenOwnedBlobs[entry.Name] {
			// This language's checked-in blob is compiled by grammargen, not
			// ts2go. Keep the embedded loader entry pointing at the existing
			// blob but never re-extract it from C tables or emit a ts2go
			// register stub for it (its registry entry advertises
			// GrammarSourceGrammargenBlob).
			mu.Lock()
			loaderSpecs = append(loaderSpecs, embeddedLoaderSpec{
				Name:     entry.Name,
				BlobName: safeFileBase(entry.Name) + ".bin",
			})
			mu.Unlock()
			fmt.Println(grammargenOwnedBlobSkipMessage(entry.Name))
			continue
		}
		grp.Go(func() error {
			if err := grpCtx.Err(); err != nil {
				return err
			}
			repoDir := filepath.Join(tmpRoot, safeFileBase(entry.Name))
			if err := cloneRepo(entry.RepoURL, entry.Commit, repoDir); err != nil {
				return fmt.Errorf("%s: clone: %w", entry.Name, err)
			}
			if err := applyUpstreamGrammarPatch(entry, repoDir, filepath.Dir(manifestPath)); err != nil {
				return fmt.Errorf("%s: apply upstream grammar patch: %w", entry.Name, err)
			}

			parserPath := filepath.Join(repoDir, entry.Subdir, "parser.c")
			if _, err := os.Stat(parserPath); err != nil {
				detected, derr := findParserC(repoDir)
				if derr != nil {
					return fmt.Errorf("%s: parser.c not found under %s", entry.Name, repoDir)
				}
				parserPath = detected
			}
			source, err := os.ReadFile(parserPath)
			if err != nil {
				return fmt.Errorf("%s: read %s: %w", entry.Name, parserPath, err)
			}

			grammar, err := ExtractGrammar(string(source))
			if err != nil {
				return fmt.Errorf("%s: extract: %w", entry.Name, err)
			}
			grammar.Name = entry.Name

			fileBase := safeFileBase(entry.Name)
			blobName := fileBase + ".bin"
			blobPath := filepath.Join(blobDir, blobName)

			var compactLang func(*gotreesitter.Language)
			if compact {
				compactLang = func(lang *gotreesitter.Language) {
					mu.Lock()
					compactor.CompactLanguage(lang)
					mu.Unlock()
				}
			}
			blob, err := encodeConvertedBlob(grammar, source, compactLang)
			if err != nil {
				return fmt.Errorf("%s: %w", entry.Name, err)
			}
			if err := os.WriteFile(blobPath, blob, 0644); err != nil {
				return fmt.Errorf("%s: write %s: %w", entry.Name, blobPath, err)
			}

			mu.Lock()
			loaderSpecs = append(loaderSpecs, embeddedLoaderSpec{
				Name:     grammar.Name,
				BlobName: blobName,
			})
			mu.Unlock()

			highlightQuery, _ := loadHighlightQuery(repoDir)
			if err := writeRegisterStub(outDir, entry, highlightQuery); err != nil {
				return fmt.Errorf("%s: write register stub: %w", entry.Name, err)
			}
			sourceComment := externalLexStatesSourceComment(entry)
			if err := writeExternalLexStatesSidecar(outDir, pkg, entry.Name, sourceComment, grammar.ExternalLexStates); err != nil {
				return fmt.Errorf("%s: write external lex states: %w", entry.Name, err)
			}

			fmt.Printf("generated %s (%d states, %d symbols)\n", blobPath, grammar.StateCount, grammar.SymbolCount)
			return nil
		})
	}
	if err := grp.Wait(); err != nil {
		return err
	}

	if err := removeLegacyLoaderFiles(outDir); err != nil {
		return fmt.Errorf("cleanup old loader stubs: %w", err)
	}
	outFile, err := writeEmbeddedLoaderAggregate(outDir, pkg, loaderSpecs)
	if err != nil {
		return fmt.Errorf("write embedded loader aggregate: %w", err)
	}
	fmt.Printf("generated %s (%d languages)\n", outFile, len(loaderSpecs))

	return nil
}

// applyUpstreamGrammarPatch applies a checked-in, pinned source patch before
// extracting a generated parser table. Patches are intentionally narrow: they
// are only used while an upstream grammar fix has not been released, and a
// changed upstream context fails loudly instead of silently changing grammar
// semantics during regeneration.
func applyUpstreamGrammarPatch(entry ManifestEntry, repoDir, manifestDir string) error {
	spec, ok := grammarpatch.Lookup(entry.Name)
	if !ok {
		return nil
	}
	for _, patchPath := range upstreamGrammarPatchPaths(entry.Name, manifestDir) {
		if _, err := os.Stat(patchPath); err != nil {
			return fmt.Errorf("read patch %s: %w", patchPath, err)
		}
		// git -C reads a relative patch path from repoDir, not from here: a
		// relative -manifest such as grammars/languages.lock gave a relative path.
		patchPath, err := filepath.Abs(patchPath)
		if err != nil {
			return err
		}
		for _, args := range [][]string{{"apply", "--check", patchPath}, {"apply", patchPath}} {
			cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				return fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
			}
		}
	}
	if spec.RegenerateParser {
		if err := grammarpatch.Regenerate(repoDir, entry.Subdir, spec); err != nil {
			return err
		}
	}
	return nil
}

func upstreamGrammarPatchPaths(name, manifestDir string) []string {
	spec, ok := grammarpatch.Lookup(name)
	if !ok {
		return nil
	}
	files := spec.PatchFiles()
	for i, name := range files {
		files[i] = filepath.Join(manifestDir, "patches", name)
	}
	return files
}

type embeddedLoaderSpec struct {
	Name     string
	BlobName string
}

func removeLegacyLoaderFiles(outDir string) error {
	matches, err := filepath.Glob(filepath.Join(outDir, "*_grammar_loader.go"))
	if err != nil {
		return err
	}
	for _, p := range matches {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func writeEmbeddedLoaderAggregate(outDir, pkg string, specs []embeddedLoaderSpec) (string, error) {
	sort.Slice(specs, func(i, j int) bool {
		return specs[i].Name < specs[j].Name
	})

	var b strings.Builder
	b.WriteString("// Code generated by cmd/ts2go batch; DO NOT EDIT.\n\n")
	fmt.Fprintf(&b, "package %s\n\n", pkg)
	b.WriteString("import \"github.com/odvcencio/gotreesitter\"\n\n")

	for _, spec := range specs {
		funcName := languageFuncName(spec.Name)
		fmt.Fprintf(&b, "// %s returns the %s language definition.\n", funcName, spec.Name)
		fmt.Fprintf(&b, "func %s() *gotreesitter.Language {\n", funcName)
		fmt.Fprintf(&b, "\treturn loadEmbeddedLanguage(%q)\n", spec.BlobName)
		b.WriteString("}\n\n")
	}

	outFile := filepath.Join(outDir, "embedded_grammars_gen.go")
	if err := os.WriteFile(outFile, []byte(b.String()), 0644); err != nil {
		return "", err
	}
	return outFile, nil
}

func cloneRepo(repoURL, commit, dest string) error {
	cmd := exec.Command("git", "clone", "--depth=1", repoURL, dest)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	if commit == "" {
		return nil
	}

	// Fast path: pinned commit is already available in shallow clone.
	cmd = exec.Command("git", "-C", dest, "checkout", "--detach", commit)
	if _, err := cmd.CombinedOutput(); err == nil {
		return nil
	}

	// Fallback: fetch the exact pinned commit, then detach at FETCH_HEAD.
	cmd = exec.Command("git", "-C", dest, "fetch", "--depth=1", "origin", commit)
	out, err = cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("fetch commit %s: %v: %s", commit, err, strings.TrimSpace(string(out)))
	}
	cmd = exec.Command("git", "-C", dest, "checkout", "--detach", "FETCH_HEAD")
	out, err = cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("checkout commit %s: %v: %s", commit, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func loadHighlightQuery(repoDir string) (string, bool) {
	candidates := []string{
		filepath.Join(repoDir, "queries", "highlights.scm"),
		filepath.Join(repoDir, "queries", "highlight.scm"),
	}
	for _, p := range candidates {
		b, err := os.ReadFile(p)
		if err == nil {
			return string(b), true
		}
	}
	return "", false
}

// grammargenOwnedBlobs lists languages whose checked-in grammar_blobs/*.bin
// is compiled by grammargen (go run ./cmd/grammargen emit ...)
// instead of the ts2go C-table extraction pipeline. Batch regeneration must
// not clobber these blobs or relabel their registry entries: they advertise
// GrammarSourceGrammargenBlob in grammars/registry_builtin_gen.go.
var grammargenOwnedBlobs = map[string]bool{
	"cobol":        true,
	"disassembly":  true,
	"dot":          true,
	"earthfile":    true,
	"fish":         true,
	"fsharp":       true,
	"gn":           true,
	"go":           true,
	"heex":         true,
	"http":         true,
	"hurl":         true,
	"javascript":   true,
	"jq":           true,
	"jsonnet":      true,
	"liquid":       true,
	"nickel":       true,
	"properties":   true,
	"regex":        true,
	"requirements": true,
	"robot":        true,
	"rst":          true,
	"squirrel":     true,
	"swift":        true,
	"tsx":          true,
	"typescript":   true,
	"uxntal":       true,
	"yaml":         true,
}

// grammargenOwnedBlobSkipMessage returns the batch-skip log line for a
// grammargen-owned blob, with a regeneration hint accurate for how that
// specific language is actually built. The builtin grammargen grammars
// (see builtinGrammars in cmd/grammargen/main.go) regenerate via the emit
// subcommand below, none of them with -lr-split (confirmed by
// grammargen/blob_reproducibility_test.go). "regex" is not a grammargen
// builtin name. It imports a resolved tree-sitter grammar.json with
// grammargen's -json flag. The builtin command would fail for regex.
// See docs/grammar-ownership.md's "Regex ownership" section and
// grammargen/testdata/regex_upstream_grammar.json for the pinned import path
// this blob must remain parity-checked against.
func grammargenOwnedBlobSkipMessage(name string) string {
	switch name {
	case "cobol", "disassembly", "dot", "earthfile", "fish", "fsharp", "gn", "go", "heex", "http", "hurl", "javascript", "jq", "jsonnet", "liquid", "nickel", "properties", "requirements", "robot", "rst", "squirrel", "swift", "tsx", "typescript", "uxntal", "yaml":
		return fmt.Sprintf("skipped %s (grammargen-owned blob; regenerate with: go run ./cmd/grammargen emit %s -bin grammars/grammar_blobs/%s.bin)",
			name, name, safeFileBase(name))
	}
	if name == "regex" {
		return fmt.Sprintf("skipped %s (grammargen-owned blob; regex.bin is grammargen-built via a "+
			"tree-sitter grammar.json import, not a grammargen builtin grammar name — "+
			"see docs/grammar-ownership.md's \"Regex ownership\" section for the import/parity path; "+
			"do not regenerate it through this batch pipeline or clobber it here)", name)
	}
	return fmt.Sprintf("skipped %s (grammargen-owned blob; regenerate with: go run ./cmd/grammargen emit %s -lr-split -bin grammars/grammar_blobs/%s.bin)",
		name, name, safeFileBase(name))
}

func writeRegisterStub(outDir string, entry ManifestEntry, highlightQuery string) error {
	nameIdent := languageRegisterIdentifier(entry.Name)
	funcName := languageFuncName(entry.Name)

	var extList strings.Builder
	for i, ext := range entry.Extensions {
		if i > 0 {
			extList.WriteString(", ")
		}
		extList.WriteString(fmt.Sprintf("%q", ext))
	}
	extExpr := "nil"
	if extList.Len() > 0 {
		extExpr = "[]string{" + extList.String() + "}"
	}

	code := fmt.Sprintf(`// Code generated by cmd/ts2go batch; DO NOT EDIT.

package grammars

func init() {
	Register(LangEntry{
		Name:           %q,
		Extensions:     %s,
		Language:       %s,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: %sHighlightQuery,
		TokenSourceFactory: defaultTokenSourceFactory(%q),
	})
}

const %sHighlightQuery = %q
`, entry.Name, extExpr, funcName, nameIdent, entry.Name, nameIdent, highlightQuery)

	outFile := filepath.Join(outDir, safeFileBase(entry.Name)+"_register.go")
	return os.WriteFile(outFile, []byte(code), 0644)
}

func safeFileBase(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return "lang"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

func languageRegisterIdentifier(name string) string {
	id := toExportedIdentifier(name)
	if id == "" {
		id = "Lang"
	}
	return strings.ToLower(id[:1]) + id[1:]
}

// registersOnRequest names the grammars that licenses/grammars.json marks
// copyleft. Their generated runtime tables register when
// grammarruntime.Register<Name>Support runs, not from init: grammars/runtime is
// one package, so an init there links the tables into every program that
// imports it, including a program that imports only a permissive grammar's
// package. TestRegistersOnRequestMatchesLicenseAudit keeps the list equal to
// the audit.
var registersOnRequest = map[string]bool{"caddy": true, "disassembly": true, "jq": true, "nim": true}

// registrationOpener returns the line that opens the function holding the
// registration of name's generated table: init, or for a grammar in
// registersOnRequest, register<Name><table>, which Register<Name>Support calls.
func registrationOpener(name, table string) string {
	if registersOnRequest[name] {
		return "func register" + toExportedIdentifier(name) + table + "() {\n"
	}
	return "func init() {\n"
}

func externalLexStatesSourceComment(entry ManifestEntry) string {
	parts := []string{entry.RepoURL}
	if entry.Commit != "" {
		parts = append(parts, entry.Commit)
	}
	if entry.Subdir != "" {
		parts = append(parts, filepath.Join(entry.Subdir, "parser.c"))
	} else {
		parts = append(parts, "parser.c")
	}
	comment := strings.Join(parts, " ")
	if spec, ok := grammarpatch.Lookup(entry.Name); ok {
		for _, name := range spec.PatchFiles() {
			comment += " + grammars/patches/" + name
		}
	}
	return comment
}

func writeExternalLexStatesSidecar(outDir, pkg, name, sourceComment string, states [][]bool) error {
	if len(states) == 0 {
		return nil
	}
	// Keep sidecars beside the shared runtime when generating this catalog.
	if pkg == "grammars" {
		if info, err := os.Stat(filepath.Join(outDir, "runtime")); err == nil && info.IsDir() {
			outDir = filepath.Join(outDir, "runtime")
			pkg = "grammarruntime"
		}
	}

	fileBase := safeFileBase(name)
	varName := languageRegisterIdentifier(name) + "ExternalLexStates"
	buildTag := "grammar_subset_" + fileBase

	var b strings.Builder
	fmt.Fprintf(&b, "//go:build !grammar_subset || %s\n\n", buildTag)
	b.WriteString("// Code generated by cmd/ts2go; DO NOT EDIT.\n")
	if strings.TrimSpace(sourceComment) != "" {
		fmt.Fprintf(&b, "// Source: %s\n", sourceComment)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "package %s\n\n", pkg)
	fmt.Fprintf(&b, "// %s mirrors C tree-sitter ts_external_scanner_states.\n", varName)
	fmt.Fprintf(&b, "var %s = [][]bool{\n", varName)
	width := len(fmt.Sprintf("%d", len(states)-1))
	for i, row := range states {
		fmt.Fprintf(&b, "\t/* %*d */ {", width, i)
		for j, v := range row {
			if j > 0 {
				b.WriteString(", ")
			}
			if v {
				b.WriteString("true")
			} else {
				b.WriteString("false")
			}
		}
		b.WriteString("},\n")
	}
	b.WriteString("}\n\n")
	b.WriteString(registrationOpener(name, "ExternalLexStates"))
	fmt.Fprintf(&b, "\tRegisterExternalLexStates(%q, %s)\n", name, varName)
	b.WriteString("}\n")

	outFile := filepath.Join(outDir, fileBase+"_external_lex_states_gen.go")
	return os.WriteFile(outFile, []byte(b.String()), 0644)
}

func findParserC(repoDir string) (string, error) {
	var candidates []string
	err := filepath.WalkDir(repoDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			base := filepath.Base(path)
			if base == ".git" || base == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "parser.c" {
			candidates = append(candidates, path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("parser.c not found")
	}
	for _, c := range candidates {
		if strings.Contains(c, string(filepath.Separator)+"src"+string(filepath.Separator)+"parser.c") {
			return c, nil
		}
	}
	return candidates[0], nil
}
