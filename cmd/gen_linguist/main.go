// Command gen_linguist generates grammars/linguist_gen.go by matching
// gotreesitter grammar names to GitHub Linguist's languages.yml.
//
// Usage:
//
//	go run ./cmd/gen_linguist -manifest grammars/languages.manifest [-languages-yml path] [-out grammars/linguist_gen.go]
//
// If -languages-yml is not specified, fetches from GitHub.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const linguistURL = "https://raw.githubusercontent.com/github-linguist/linguist/master/lib/linguist/languages.yml"

// linguistEntry is the subset of languages.yml we care about.
type linguistEntry struct {
	Type         string   `yaml:"type"`
	Aliases      []string `yaml:"aliases"`
	Extensions   []string `yaml:"extensions"`
	Filenames    []string `yaml:"filenames"`
	Interpreters []string `yaml:"interpreters"`
}

// grammarToLinguist maps gotreesitter names that can't be auto-matched
// to their linguist canonical name. Empty string means explicitly no match.
var grammarToLinguist = map[string]string{
	"bash":              "Shell",
	"c_sharp":           "C#",
	"commonlisp":        "Common Lisp",
	"cpp":               "C++",
	"cuda":              "Cuda",
	"dockerfile":        "Dockerfile",
	"elisp":             "Emacs Lisp",
	"embedded_template": "HTML+ERB",
	"fsharp":            "F#",
	"gdscript":          "GDScript",
	"gitattributes":     "Gitattributes",
	"gitcommit":         "Git Commit",
	"git_config":        "Git Config",
	"gitignore":         "Gitignore",
	"git_rebase":        "Git Rebase",
	"godot_resource":    "Godot Resource",
	"gomod":             "Go Module",
	"hack":              "Hack",
	"heex":              "HTML+EEX",
	"javascript":        "JavaScript",
	"jsdoc":             "JSDoc",
	"json5":             "JSON5",
	"jsonnet":           "Jsonnet",
	"linkerscript":      "Linker Script",
	"make":              "Makefile",
	"markdown_inline":   "",
	"matlab":            "MATLAB",
	"nushell":           "Nu",
	"objc":              "Objective-C",
	"pascal":            "Pascal",
	"powershell":        "PowerShell",
	"proto":             "Protocol Buffer",
	"ql":                "CodeQL",
	"regex":             "",
	"comment":           "",
	"requirements":      "Pip Requirements",
	"rescript":          "ReScript",
	"scss":              "SCSS",
	"ssh_config":        "",
	"starlark":          "Starlark",
	"tablegen":          "TableGen",
	"textproto":         "Protocol Buffer Text Format",
	"tlaplus":           "TLA",
	"tsx":               "TSX",
	"typescript":        "TypeScript",
	"vimdoc":            "Vim Help File",
	"wolfram":           "Wolfram Language",
	// Matched but with non-obvious linguist names.
	"capnp":      "Cap'n Proto",
	"dot":        "Graphviz (DOT)",
	"jinja2":     "Jinja",
	"properties": "Java Properties",
	"rego":       "Open Policy Agent",
	"robot":      "RobotFramework",
	"wat":        "WebAssembly",
	// No linguist entry — suppress warnings.
	"angular":     "",
	"arduino":     "",
	"authzed":     "",
	"bass":        "",
	"beancount":   "",
	"chatito":     "",
	"corn":        "",
	"cpon":        "",
	"devicetree":  "",
	"disassembly": "",
	"djot":        "",
	"doxygen":     "",
	"dtd":         "",
	"eds":         "",
	"elsa":        "",
	"enforce":     "",
	"facility":    "",
	"fidl":        "",
	"foam":        "",
	"hyprlang":    "",
	"kconfig":     "",
	"ledger":      "",
	"norg":        "",
	"pem":         "",
	"promql":      "",
	"tmux":        "",
	"todotxt":     "",
	"uxntal":      "",
	"yuck":        "",
}

func main() {
	manifestPath := flag.String("manifest", "grammars/languages.manifest", "path to languages.manifest")
	langYMLPath := flag.String("languages-yml", "", "local path to languages.yml (fetches from GitHub if empty)")
	outPath := flag.String("out", "grammars/linguist_gen.go", "output Go file path")
	check := flag.Bool("check", false, "compare generated output with -out without writing; exit non-zero if different")
	flag.Parse()

	if err := run(*manifestPath, *langYMLPath, *outPath, *check); err != nil {
		fmt.Fprintln(os.Stderr, "gen_linguist:", err)
		os.Exit(1)
	}
}

func run(manifestPath, langYMLPath, outPath string, check bool) error {
	// 1. Parse manifest for grammar names.
	grammarNames, err := parseManifestNames(manifestPath)
	if err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	fmt.Fprintf(os.Stderr, "manifest: %d grammars\n", len(grammarNames))

	// 2. Load languages.yml.
	langData, err := loadLanguagesYML(langYMLPath)
	if err != nil {
		return fmt.Errorf("languages.yml: %w", err)
	}
	fmt.Fprintf(os.Stderr, "linguist: %d languages\n", len(langData))

	// 3. Build lookup index: normalized linguist name -> canonical name.
	linguistByNormalized, linguistByAlias := buildLookupIndex(langData)

	// 4. Match each grammar to its linguist entry.
	type match struct {
		grammar      string
		linguistName string
	}
	var matches []match
	var unmatched []string

	for _, g := range grammarNames {
		var lingName string

		// Check explicit override first.
		if override, ok := grammarToLinguist[g]; ok {
			if override == "" {
				matches = append(matches, match{grammar: g})
				continue
			}
			lingName = override
		}

		if lingName == "" {
			if canonical, ok := linguistByNormalized[g]; ok {
				lingName = canonical
			}
		}
		if lingName == "" {
			if canonical, ok := linguistByAlias[g]; ok {
				lingName = canonical
			}
		}
		if lingName == "" {
			normalized := strings.ReplaceAll(g, "_", " ")
			if canonical, ok := linguistByNormalized[normalized]; ok {
				lingName = canonical
			}
		}

		if lingName == "" {
			unmatched = append(unmatched, g)
			matches = append(matches, match{grammar: g})
		} else {
			matches = append(matches, match{grammar: g, linguistName: lingName})
		}
	}

	if len(unmatched) > 0 {
		fmt.Fprintf(os.Stderr, "WARNING: %d grammars unmatched: %s\n", len(unmatched), strings.Join(unmatched, ", "))
	}

	// 5. Build output maps.
	aliasMap := make(map[string]string)
	displayMap := make(map[string]string)
	filenameMap := make(map[string]string)    // exact filename → grammar
	extensionMap := make(map[string]string)   // extension → grammar
	interpreterMap := make(map[string]string) // interpreter → grammar

	for _, m := range matches {
		aliasMap[m.grammar] = m.grammar

		if m.linguistName == "" {
			continue
		}

		displayMap[m.grammar] = m.linguistName
		aliasMap[strings.ToLower(m.linguistName)] = m.grammar

		if entry, ok := langData[m.linguistName]; ok {
			for _, alias := range entry.Aliases {
				aliasMap[strings.ToLower(alias)] = m.grammar
			}
			for _, fn := range entry.Filenames {
				// First grammar to claim a filename wins.
				if _, exists := filenameMap[fn]; !exists {
					filenameMap[fn] = m.grammar
				}
			}
			for _, ext := range entry.Extensions {
				ext = strings.ToLower(ext)
				// First grammar to claim an extension wins.
				if _, exists := extensionMap[ext]; !exists {
					extensionMap[ext] = m.grammar
				}
			}
			for _, interp := range entry.Interpreters {
				interp = strings.ToLower(interp)
				if _, exists := interpreterMap[interp]; !exists {
					interpreterMap[interp] = m.grammar
				}
			}
		}
	}

	// 6. Generate Go source.
	code := generateGoSource(aliasMap, displayMap, filenameMap, extensionMap, interpreterMap)
	rendered := []byte(code)
	if check {
		existing, err := os.ReadFile(outPath)
		if err != nil {
			return fmt.Errorf("read %s: %w", outPath, err)
		}
		if !bytes.Equal(existing, rendered) {
			return fmt.Errorf("%s is out of date; rerun without -check", outPath)
		}
		fmt.Fprintf(os.Stderr, "check passed: %s is up to date\n", outPath)
		return nil
	}
	if err := writeFileAtomic(outPath, rendered); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}

	matched := 0
	for _, m := range matches {
		if m.linguistName != "" {
			matched++
		}
	}
	fmt.Fprintf(os.Stderr, "generated %s: %d aliases, %d display names, %d filenames, %d extensions, %d interpreters (%d/%d grammars matched)\n",
		outPath, len(aliasMap), len(displayMap), len(filenameMap), len(extensionMap), len(interpreterMap), matched, len(grammarNames))
	return nil
}

// buildLookupIndex builds normalized-name and alias lookups. Canonical
// names are visited in sorted order so that when two canonical names
// normalize to the same key, or claim the same alias, the winner is
// deterministic (the last canonical in sorted order).
func buildLookupIndex(langData map[string]linguistEntry) (map[string]string, map[string]string) {
	canonicals := make([]string, 0, len(langData))
	for canonical := range langData {
		canonicals = append(canonicals, canonical)
	}
	slices.Sort(canonicals)

	byNormalized := make(map[string]string)
	byAlias := make(map[string]string)
	for _, canonical := range canonicals {
		entry := langData[canonical]
		byNormalized[strings.ToLower(canonical)] = canonical
		for _, alias := range entry.Aliases {
			byAlias[strings.ToLower(alias)] = canonical
		}
	}
	return byNormalized, byAlias
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func parseManifestNames(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var names []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 1 {
			names = append(names, fields[0])
		}
	}
	return names, sc.Err()
}

func loadLanguagesYML(localPath string) (map[string]linguistEntry, error) {
	var data []byte
	var err error

	if localPath != "" {
		data, err = os.ReadFile(localPath)
	} else {
		fmt.Fprintln(os.Stderr, "fetching languages.yml from GitHub...")
		client := &http.Client{Timeout: 30 * time.Second}
		resp, herr := client.Get(linguistURL)
		if herr != nil {
			return nil, herr
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		data, err = io.ReadAll(io.LimitReader(resp.Body, 32<<20+1))
	}
	if err != nil {
		return nil, err
	}

	var result map[string]linguistEntry
	if err := yaml.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("parse YAML: %w", err)
	}
	return result, nil
}

func generateGoSource(aliasMap, displayMap, filenameMap, extensionMap, interpreterMap map[string]string) string {
	var b strings.Builder
	b.WriteString("// Code generated by cmd/gen_linguist; DO NOT EDIT.\n")
	b.WriteString("// Re-generate: go run ./cmd/gen_linguist -manifest grammars/languages.manifest\n\n")
	b.WriteString("package grammars\n\n")

	writeMap := func(name, comment string, m map[string]string) {
		fmt.Fprintf(&b, "// %s\n", comment)
		fmt.Fprintf(&b, "var %s = map[string]string{\n", name)
		for _, k := range sortedKeys(m) {
			fmt.Fprintf(&b, "\t%q: %q,\n", k, m[k])
		}
		b.WriteString("}\n\n")
	}

	writeMap("linguistToGrammar",
		"linguistToGrammar maps lowercased linguist names and aliases to gotreesitter grammar names.",
		aliasMap)
	writeMap("grammarDisplayNames",
		"grammarDisplayNames maps gotreesitter grammar names to their linguist canonical display name.",
		displayMap)
	writeMap("linguistFilenames",
		"linguistFilenames maps exact filenames to gotreesitter grammar names.",
		filenameMap)
	writeMap("linguistExtensions",
		"linguistExtensions maps lowercased file extensions to gotreesitter grammar names.",
		extensionMap)
	writeMap("linguistInterpreters",
		"linguistInterpreters maps interpreter names (from shebangs) to gotreesitter grammar names.",
		interpreterMap)

	return b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
