// Package grammarpatch declares pinned upstream grammar overlays.
package grammarpatch

import "strings"

// Spec describes the checked-in source patches for a grammar.
type Spec struct {
	File             string
	RegenerateParser bool
	// GeneratorVersion uses the harness-provided CLI instead of a grammar-owned npm lockfile.
	GeneratorVersion string
	// GenerateFromJSON regenerates parser.c directly from <subdir>/grammar.json
	// at ABI 15 using the pinned generator CLI (no npm/JS evaluation).
	GenerateFromJSON bool `json:",omitempty"`
	// InstallDependencies runs `npm ci --ignore-scripts` before invoking
	// GeneratorVersion when a grammar's grammar.js imports npm dependencies
	// (e.g. tree-sitter-typescript requiring tree-sitter-javascript/grammar).
	InstallDependencies bool   `json:",omitempty"`
	ExtraFile           string `json:",omitempty"` // applied after File
}

// PatchFiles returns patch filenames in application order.
func (s Spec) PatchFiles() []string {
	if s.ExtraFile == "" {
		return []string{s.File}
	}
	return []string{s.File, s.ExtraFile}
}

// RegenerateForHarness keeps mixed-revision oracle harnesses compatible.
func (s Spec) RegenerateForHarness(repoDir, subdir string) error {
	return Regenerate(repoDir, subdir, s)
}

var byLanguage = map[string]Spec{
	"cobol": {
		File:             "tree-sitter-cobol-scanner-eof.patch",
		RegenerateParser: true,
		GeneratorVersion: "0.27.1",
		GenerateFromJSON: true,
	},
	"disassembly": {
		File:             "tree-sitter-disassembly-scanner-state.patch",
		RegenerateParser: true,
		GeneratorVersion: "0.27.1",
		GenerateFromJSON: true,
	},
	"earthfile": {
		File: "tree-sitter-earthfile-scanner-fixes.patch",
	},
	"fish": {
		File:             "tree-sitter-fish-no-word-token.patch",
		RegenerateParser: true,
		GeneratorVersion: "0.27.1",
	},
	"go": {
		File:             "tree-sitter-go-method-type-parameters.patch",
		ExtraFile:        "tree-sitter-go-syntax.patch",
		RegenerateParser: true,
		GeneratorVersion: "0.27.1",
	},
	"javascript": {
		File:             "tree-sitter-javascript-jsx-text-ampersand.patch",
		ExtraFile:        "tree-sitter-javascript-tagged-template-escapes.patch",
		RegenerateParser: true,
		GeneratorVersion: "0.27.1",
	},
	"jsonnet": {
		File:             "tree-sitter-jsonnet-scanner-state.patch",
		RegenerateParser: true,
		GeneratorVersion: "0.27.1",
		GenerateFromJSON: true,
	},
	"make": {
		File:             "tree-sitter-make-function-variables.patch",
		RegenerateParser: true,
		GeneratorVersion: "0.24.7",
	},
	"nickel": {
		File: "tree-sitter-nickel-scanner-safety.patch",
	},
	"python": {
		File:             "tree-sitter-python-pep696-type-parameters.patch",
		RegenerateParser: true,
		GeneratorVersion: "0.27.1",
	},
	"rst": {
		File:             "tree-sitter-rst-scanner-serialization.patch",
		RegenerateParser: true,
		GeneratorVersion: "0.27.1",
		GenerateFromJSON: true,
	},
	"typescript": {
		File:                "tree-sitter-typescript-import-type.patch",
		RegenerateParser:    true,
		GeneratorVersion:    "0.27.1",
		InstallDependencies: true,
	},
	"tsx": {
		File:                "tree-sitter-typescript-import-type.patch",
		RegenerateParser:    true,
		GeneratorVersion:    "0.27.1",
		InstallDependencies: true,
		ExtraFile:           "tree-sitter-tsx-jsx-text-ampersand.patch",
	},
	"yaml": {
		File: "tree-sitter-yaml-multiline-quoted-scalars.patch",
	},
}

// Lookup returns the overlay specification for a grammar.
func Lookup(name string) (Spec, bool) {
	spec, ok := byLanguage[strings.ToLower(strings.TrimSpace(name))]
	return spec, ok
}
