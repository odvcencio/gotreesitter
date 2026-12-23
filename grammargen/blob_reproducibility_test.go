package grammargen

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// blobReproducibilityCase names one grammargen-owned blob under
// grammars/grammar_blobs/ and the exact recipe that must reproduce it.
// grammars/registry_builtin_gen.go marks a grammar's GrammarSource as
// GrammarSourceGrammargenBlob when cmd/grammargen, not cmd/ts2go, owns the
// shipped artifact. As of 2026-09-20 that is go, regex, swift, and yaml.
type blobReproducibilityCase struct {
	name     string
	blobPath string
	// recipe, when set, names the cmd/grammargen builtin grammar that
	// produces the shipped blob, when that name differs from name.
	recipe string
	// jsonPath, when set, builds the grammar by importing a resolved
	// tree-sitter grammar.json from this path (relative to this package)
	// instead of calling a cmd/grammargen builtin grammar function.
	jsonPath   string
	skipReason string
}

var blobReproducibilityCases = []blobReproducibilityCase{
	{
		name:     "cobol",
		blobPath: "../grammars/grammar_blobs/cobol.bin",
	},
	{
		name:     "earthfile",
		blobPath: "../grammars/grammar_blobs/earthfile.bin",
	},
	{
		name:     "go",
		blobPath: "../grammars/grammar_blobs/go.bin",
		// GoCoreGrammar includes the local overlays. TestGoCoreBlobEqualsPinnedTables
		// checks the unmodified upstream grammar against the pinned parser.c.
	},
	{
		name:     "javascript",
		blobPath: "../grammars/grammar_blobs/javascript.bin",
	},
	{
		name:     "jsonnet",
		blobPath: "../grammars/grammar_blobs/jsonnet.bin",
	},
	{
		name:     "nickel",
		blobPath: "../grammars/grammar_blobs/nickel.bin",
	},
	{
		name:     "python",
		blobPath: "../grammars/grammar_blobs/python.bin",
	},
	{
		// regex.bin imports tree-sitter-regex's own resolved grammar.json
		// (ImportGrammarJSON), not a cmd/grammargen builtin grammar
		// function; see TestRegexImportCharacterClassRangeParity for the
		// same import path. testdata/regex_upstream_grammar.json is a
		// pinned copy of that file so this test does not need network
		// access or an offline clone of grammars/languages.lock's "regex"
		// entry to run.
		//
		// Pinned source: github.com/tree-sitter/tree-sitter-regex, commit
		// b2ac15e27fce703d2f37a79ccd94a5c0cbe9720b (tag 0.25.0, matches
		// grammars/languages.lock), file src/grammar.json,
		// sha256=a2e6cef007b68b11ea646d866e58747686b167c24789c1092958e9c77b27c6f6,
		// MIT license (see that repo's LICENSE).
		name:     "regex",
		blobPath: "../grammars/grammar_blobs/regex.bin",
		jsonPath: "testdata/regex_upstream_grammar.json",
	},
	{
		name:     "rst",
		blobPath: "../grammars/grammar_blobs/rst.bin",
	},
	{
		name:     "swift",
		blobPath: "../grammars/grammar_blobs/swift.bin",
	},
	{
		name:     "tsx",
		blobPath: "../grammars/grammar_blobs/tsx.bin",
	},
	{
		name:     "typescript",
		blobPath: "../grammars/grammar_blobs/typescript.bin",
	},
	{
		name:     "heex",
		blobPath: "../grammars/grammar_blobs/heex.bin",
	},
	{
		name:     "http",
		blobPath: "../grammars/grammar_blobs/http.bin",
	},
	{
		name:     "liquid",
		blobPath: "../grammars/grammar_blobs/liquid.bin",
	},
	{
		name:     "robot",
		blobPath: "../grammars/grammar_blobs/robot.bin",
	},
	{
		name:     "yaml",
		blobPath: "../grammars/grammar_blobs/yaml.bin",
	},
	{
		name:     "hurl",
		blobPath: "../grammars/grammar_blobs/hurl.bin",
	},
	{
		name:     "fsharp",
		blobPath: "../grammars/grammar_blobs/fsharp.bin",
	},
	{
		name:     "fish",
		blobPath: "../grammars/grammar_blobs/fish.bin",
	},
	{
		name:     "dot",
		blobPath: "../grammars/grammar_blobs/dot.bin",
	},
	{
		name:     "gn",
		blobPath: "../grammars/grammar_blobs/gn.bin",
	},
	{
		name:     "properties",
		blobPath: "../grammars/grammar_blobs/properties.bin",
	},
	{
		name:     "requirements",
		blobPath: "../grammars/grammar_blobs/requirements.bin",
	},
	{
		name:     "squirrel",
		blobPath: "../grammars/grammar_blobs/squirrel.bin",
	},
	{
		name:     "uxntal",
		blobPath: "../grammars/grammar_blobs/uxntal.bin",
	},
}

// TestGrammargenOwnedBlobsAreReproducible regenerates every grammargen-owned
// blob (grammars/registry_builtin_gen.go: GrammarSource ==
// GrammarSourceGrammargenBlob) with its documented recipe and compares the
// decoded *gotreesitter.Language against the shipped file. This is the guard
// against the class of drift found in the go.bin audit before v0.53.0
// ("grammargen go.bin not rebuildable"): the checked-in blob and the
// generator silently diverging because a later generator change was never
// re-baked into the shipped artifact. A case without a skip reason must
// reproduce every table field. Add a skip reason only when reproducing a
// blob needs a resource this test cannot obtain on its own (for example
// network access), and state exactly what is missing.
//
// This compares decoded structs, not raw bytes. encoding/gob assigns each
// concrete struct type's wire type ID from a process-global, monotonically
// increasing counter the first time that type crosses any Encoder in the
// process, so the *byte encoding* of an unchanged Language can still differ
// depending on what else this test binary gob-encoded first (confirmed
// 2026-09-20: running TestEncodeLanguageBlobDeterministicWithLargeStateGotos
// before this test changes go.bin's regenerated SHA-256, but every decoded
// field, including ParseTable, SmallParseTable, ParseActions, and LexStates,
// stays identical). A raw byte comparison would make this test's pass/fail
// depend on unrelated test execution order.
func TestGrammargenOwnedBlobsAreReproducible(t *testing.T) {
	for _, tc := range blobReproducibilityCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if tc.skipReason != "" {
				t.Skip(tc.skipReason)
			}
			grammar, regenerateHint, err := buildReproducibilityGrammar(tc)
			if err != nil {
				t.Fatalf("build %s grammar: %v", tc.name, err)
			}
			blob, err := Generate(grammar)
			if err != nil {
				t.Fatalf("generate %s: %v", tc.name, err)
			}
			got, err := decodeLanguageBlob(blob)
			if err != nil {
				t.Fatalf("decode regenerated %s blob: %v", tc.name, err)
			}
			shippedBytes, err := os.ReadFile(filepath.Join(filepath.FromSlash(tc.blobPath)))
			if err != nil {
				t.Fatalf("read shipped %s blob: %v", tc.name, err)
			}
			// shippedBytes predates the hardening/fuzz-blob-safety version
			// header and is not being regenerated by this slice, so it has
			// no header; decodeLanguageBlob passes a headerless blob through
			// its version-header unwrap step unchanged, exactly as
			// LoadLanguage does, so this still decodes correctly and stays
			// comparable to got (decodeLanguageBlob does not stamp per-load
			// identity metadata -- see decodeLanguageBlob's doc comment).
			want, err := decodeLanguageBlob(shippedBytes)
			if err != nil {
				t.Fatalf("decode shipped %s blob: %v", tc.name, err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s.bin is not reproducible: decoded Language differs from the shipped blob (regenerated sha256=%x, shipped sha256=%x; a differing sha256 alone is not conclusive, see the gob type-ID note above)\nregenerate with:\n  %s",
					tc.name, sha256.Sum256(blob), sha256.Sum256(shippedBytes), regenerateHint)
			}
		})
	}
}

// buildReproducibilityGrammar constructs the *Grammar a case's recipe
// describes, plus the shell command that reproduces its regenerate step, for
// use in a failure message.
func buildReproducibilityGrammar(tc blobReproducibilityCase) (*Grammar, string, error) {
	if tc.jsonPath != "" {
		source, err := os.ReadFile(filepath.FromSlash(tc.jsonPath))
		if err != nil {
			return nil, "", fmt.Errorf("read %s: %w", tc.jsonPath, err)
		}
		grammar, err := ImportGrammarJSON(source)
		if err != nil {
			return nil, "", fmt.Errorf("import %s: %w", tc.jsonPath, err)
		}
		return grammar, fmt.Sprintf("go run ./cmd/grammargen -json grammargen/%s -bin %s", tc.jsonPath, tc.blobPath), nil
	}
	recipe := tc.name
	if tc.recipe != "" {
		recipe = tc.recipe
	}
	fn, ok := builtinGrammarByName(recipe)
	if !ok {
		return nil, "", fmt.Errorf("grammar %q has no cmd/grammargen builtin entry and no jsonPath; add one or add a skip reason", recipe)
	}
	return fn(), fmt.Sprintf("go run ./cmd/grammargen -bin %s %s", tc.blobPath, recipe), nil
}

// builtinGrammarByName exposes the subset of cmd/grammargen's builtin
// grammar table this package can construct directly, without importing
// package main. Keep it in sync with the grammars this test covers, not
// with cmd/grammargen's full list.
var extraBuiltinGrammars = map[string]func() *Grammar{}

func builtinGrammarByName(name string) (func() *Grammar, bool) {
	switch name {
	case "cobol":
		return CobolGrammar, true
	case "earthfile":
		return EarthfileGrammar, true
	case "go":
		return GoCoreGrammar, true
	case "heex":
		return HeexGrammar, true
	case "http":
		return HttpGrammar, true
	case "javascript":
		return JavaScriptGrammar, true
	case "jsonnet":
		return JsonnetGrammar, true
	case "liquid":
		return LiquidGrammar, true
	case "nickel":
		return NickelGrammar, true
	case "robot":
		return RobotGrammar, true
	case "rst":
		return RstGrammar, true
	case "swift":
		return SwiftGrammar, true
	case "tsx":
		return TSXGrammar, true
	case "typescript":
		return TypeScriptGrammar, true
	case "yaml":
		return YAMLGrammar, true
	case "hurl":
		return HurlGrammar, true
	case "fsharp":
		return FsharpGrammar, true
	case "fish":
		return FishGrammar, true
	case "dot":
		return DotGrammar, true
	case "gn":
		return GnGrammar, true
	case "properties":
		return PropertiesGrammar, true
	case "python":
		return PythonGrammar, true
	case "requirements":
		return RequirementsGrammar, true
	case "squirrel":
		return SquirrelGrammar, true
	case "uxntal":
		return UxntalGrammar, true
	default:
		fn, ok := extraBuiltinGrammars[name]
		return fn, ok
	}
}
