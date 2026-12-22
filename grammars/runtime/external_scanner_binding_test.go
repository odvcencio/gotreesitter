//go:build !grammar_subset || (grammar_subset_kotlin && grammar_subset_swift)

package grammarruntime

import (
	"slices"
	"sync"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func TestKotlinSwiftExternalScannerSpecs(t *testing.T) {
	kotlinSpec, ok := LookupExternalScannerSpec("kotlin")
	if !ok {
		t.Fatal("missing kotlin external scanner spec")
	}
	if got, want := kotlinSpec.UpstreamRepo, "https://github.com/fwcd/tree-sitter-kotlin"; got != want {
		t.Fatalf("kotlin repo = %q, want %q", got, want)
	}
	if got, want := kotlinSpec.UpstreamCommit, "1852ea17b7f60fb3f9d84e0b1555d56b46b39fb1"; got != want {
		t.Fatalf("kotlin commit = %q, want %q", got, want)
	}
	if got, want := kotlinSpec.Externals, []string{
		"_automatic_semicolon",
		"multiline_comment",
		"_string_start",
		"_string_end",
		"string_content",
		"_primary_constructor_keyword",
		"_import_dot",
		"_interpolation_expression_start",
		"_interpolation_identifier_start",
		"_by_delegation_hint",
	}; !slices.Equal(got, want) {
		t.Fatalf("kotlin externals = %v, want %v", got, want)
	}

	swiftSpec, ok := LookupExternalScannerSpec("SWIFT")
	if !ok {
		t.Fatal("missing swift external scanner spec")
	}
	if got, want := swiftSpec.UpstreamRepo, "https://github.com/alex-pinkus/tree-sitter-swift"; got != want {
		t.Fatalf("swift repo = %q, want %q", got, want)
	}
	if got, want := swiftSpec.UpstreamCommit, "171fa3bc343233fe07f5e17205aaada33d778825"; got != want {
		t.Fatalf("swift commit = %q, want %q", got, want)
	}
	if got, want := len(swiftSpec.Externals), swtTokenCount; got != want {
		t.Fatalf("swift external count = %d, want %d", got, want)
	}

	swiftSpec.Externals[0] = "mutated"
	again, ok := LookupExternalScannerSpec("swift")
	if !ok {
		t.Fatal("missing swift external scanner spec after mutation")
	}
	if got, want := again.Externals[0], "multiline_comment"; got != want {
		t.Fatalf("swift spec registry was mutated through lookup: got %q, want %q", got, want)
	}
}

func TestLanguageBoundExternalScannersBindPositionally(t *testing.T) {
	// Positional binding: external index i binds to scanner token i for every
	// provenance. These synthetic languages present a shuffled subset of the real
	// externals; positional binding maps them by position, not by symbol name.
	//
	// Kotlin's own literal-valued external (safe_nav, displayed as "\?.") was
	// retired in the 2.1 grammar refresh (fwcd/tree-sitter-kotlin@1852ea17b7f6);
	// `?.` is lexed in-grammar now. The display-name-mismatch demonstration
	// this case used to carry lives on in the swift case below.
	kotlinLang := externalBindingTestLanguage(
		"_extension_only",
		"_import_dot",
		"multiline_comment",
		"_automatic_semicolon",
	)
	kotlinScanner, ok := KotlinExternalScanner{}.ExternalScannerForLanguage(kotlinLang).(KotlinExternalScanner)
	if !ok {
		t.Fatalf("KotlinExternalScanner binding type = %T, want KotlinExternalScanner", KotlinExternalScanner{}.ExternalScannerForLanguage(kotlinLang))
	}
	if got, want := kotlinScanner.externalToToken, []int{0, 1, 2, 3}; !slices.Equal(got, want) {
		t.Fatalf("kotlin externalToToken = %v, want %v", got, want)
	}
	// External index 2 is named multiline_comment here, but the real Kotlin
	// scanner keeps that token at index kotlinTokMultilineComment (1).
	// Positional binding maps by position, so index 2 binds to token 2 and
	// carries this language's third external symbol.
	if got, want := kotlinScanner.externalToToken[2], 2; got != want {
		t.Fatalf("kotlin external index 2 mapped to token %d, want %d", got, want)
	}
	if got, want := kotlinScanner.symbols[2], gotreesitter.Symbol(3); got != want {
		t.Fatalf("kotlin token 2 result symbol = %d, want %d", got, want)
	}

	swiftLang := externalBindingTestLanguage(
		"_fake_try_bang",
		"else",
		"_directive_else",
	)
	swiftScanner, ok := SwiftExternalScanner{}.ExternalScannerForLanguage(swiftLang).(SwiftExternalScanner)
	if !ok {
		t.Fatalf("SwiftExternalScanner binding type = %T, want SwiftExternalScanner", SwiftExternalScanner{}.ExternalScannerForLanguage(swiftLang))
	}
	if got, want := swiftScanner.externalToToken, []int{0, 1, 2}; !slices.Equal(got, want) {
		t.Fatalf("swift externalToToken = %v, want %v", got, want)
	}
	if got, want := swiftScanner.symbols[2], gotreesitter.Symbol(3); got != want {
		t.Fatalf("swift token-2 result symbol = %d, want %d", got, want)
	}
}

func TestExternalScannerBindingBindsPositionally(t *testing.T) {
	lang := externalBindingTestLanguage(
		"",
		"named_two",
		"",
	)
	names := []string{
		"missing_zero",
		"missing_one",
		"named_two",
	}

	symbols := make([]gotreesitter.Symbol, len(names))
	externalToToken := bindExternalScannerSymbolNames(lang, names, func(tokenIdx int, sym gotreesitter.Symbol) {
		symbols[tokenIdx] = sym
	})

	// External index i binds to token i; empty and mismatched Language names do
	// not change the mapping.
	if got := externalToToken; got != nil {
		t.Fatalf("externalToToken = %v, want nil (every external is the token of the same index)", got)
	}
	if got, want := symbols[0], gotreesitter.Symbol(1); got != want {
		t.Fatalf("token 0 symbol = %d, want %d", got, want)
	}
	if got, want := symbols[1], gotreesitter.Symbol(2); got != want {
		t.Fatalf("token 1 symbol = %d, want %d", got, want)
	}
	if got, want := symbols[2], gotreesitter.Symbol(3); got != want {
		t.Fatalf("token 2 symbol = %d, want %d", got, want)
	}
}

func TestExternalScannerBindingPositionalRecordsNameDrift(t *testing.T) {
	// Positional binding ignores name disagreement (the old algorithm left these
	// unbound as [-1, 2, -1]); every disagreeing index is recorded as drift so a
	// genuine spec/grammar ordering skew is observable instead of silent.
	lang := externalBindingTestLanguage(
		"alias_zero",
		"named_two",
		"alias_one",
	)
	names := []string{
		"missing_zero",
		"missing_one",
		"named_two",
	}

	symbols := make([]gotreesitter.Symbol, len(names))
	externalBindingDriftBeginCapture()
	t.Cleanup(func() { externalBindingDriftEndCapture() })
	externalToToken := bindExternalScannerSymbolNames(lang, names, func(tokenIdx int, sym gotreesitter.Symbol) {
		symbols[tokenIdx] = sym
	})
	drift := externalBindingDriftEndCapture()

	if got := externalToToken; got != nil {
		t.Fatalf("externalToToken = %v, want nil (every external is the token of the same index)", got)
	}
	if got, want := symbols[0], gotreesitter.Symbol(1); got != want {
		t.Fatalf("token 0 symbol = %d, want %d", got, want)
	}
	if got, want := symbols[1], gotreesitter.Symbol(2); got != want {
		t.Fatalf("token 1 symbol = %d, want %d", got, want)
	}
	if got, want := symbols[2], gotreesitter.Symbol(3); got != want {
		t.Fatalf("token 2 symbol = %d, want %d", got, want)
	}
	if len(drift) != 3 {
		t.Fatalf("drift entries = %d (%v), want 3 (every index disagrees)", len(drift), drift)
	}
}

// TestExternalBindingDriftFiresOnMismatchSilentOnAligned and
// TestExternalBindingLengthMismatchBindsMin live in this file, rather than in
// external_scanner_positional_binding_test.go (gated !grammar_subset only),
// because neither depends on any real language: both exercise
// bindExternalScannerSymbolNames purely through the synthetic
// externalBindingTestLanguage fixture below. This file's broader tag keeps them
// visible to grammar_subset builds that select kotlin+swift.

// TestExternalBindingDriftFiresOnMismatchSilentOnAligned verifies the
// verification-only drift signal: aligned specs are silent, name disagreements are
// recorded (with their index), and empty Language names never drift.
func TestExternalBindingDriftFiresOnMismatchSilentOnAligned(t *testing.T) {
	totalBefore := externalBindingDriftTotal()

	// Aligned: Language symbol names match spec names at every index -> no drift.
	aligned := externalBindingTestLanguage("alpha", "beta", "gamma")
	externalBindingDriftBeginCapture()
	t.Cleanup(func() { externalBindingDriftEndCapture() })
	bindExternalScannerSymbolNames(aligned, []string{"alpha", "beta", "gamma"}, func(int, gotreesitter.Symbol) {})
	if drift := externalBindingDriftEndCapture(); len(drift) != 0 {
		t.Fatalf("aligned spec produced drift: %v", drift)
	}

	// Skewed at indices 0 and 2; index 1 matches.
	skewed := externalBindingTestLanguage("alpha", "beta", "gamma")
	externalBindingDriftBeginCapture()
	t.Cleanup(func() { externalBindingDriftEndCapture() })
	bindExternalScannerSymbolNames(skewed, []string{"ALPHA", "beta", "GAMMA"}, func(int, gotreesitter.Symbol) {})
	drift := externalBindingDriftEndCapture()
	if len(drift) != 2 {
		t.Fatalf("skewed spec drift = %d (%v), want 2", len(drift), drift)
	}
	if drift[0].Index != 0 || drift[1].Index != 2 {
		t.Fatalf("drift indices = %v, want [0 2]", drift)
	}
	if drift[0].Got != "alpha" || drift[0].Want != "ALPHA" {
		t.Fatalf("drift[0] = %+v, want got=alpha want=ALPHA", drift[0])
	}

	// Empty Language names cannot be verified and never drift.
	unnamed := externalBindingTestLanguage("", "", "")
	externalBindingDriftBeginCapture()
	t.Cleanup(func() { externalBindingDriftEndCapture() })
	bindExternalScannerSymbolNames(unnamed, []string{"a", "b", "c"}, func(int, gotreesitter.Symbol) {})
	if drift := externalBindingDriftEndCapture(); len(drift) != 0 {
		t.Fatalf("empty Language names produced drift: %v", drift)
	}

	// The process-wide counter tracks every disagreement; only the skewed bind
	// above contributed (two indices). This test is non-parallel, so no other
	// binder call overlaps this delta.
	if got := externalBindingDriftTotal() - totalBefore; got != 2 {
		t.Fatalf("drift counter delta = %d, want 2", got)
	}
}

// TestExternalBindingLengthMismatchBindsMin documents the length-mismatch contract:
// bind min(externals, specTokens); surplus scanner tokens keep defaults (never
// bound), surplus externals stay -1.
func TestExternalBindingLengthMismatchBindsMin(t *testing.T) {
	// Spec longer than externals: only the first len(externals) tokens are bound.
	lang := externalBindingTestLanguage("a", "b")
	var boundTokens []int
	ett := bindExternalScannerSymbolNames(lang, []string{"a", "b", "c", "d"}, func(tok int, _ gotreesitter.Symbol) {
		boundTokens = append(boundTokens, tok)
	})
	if got, want := ett, []int{0, 1}; !slices.Equal(got, want) {
		t.Fatalf("spec-longer externalToToken = %v, want %v", got, want)
	}
	if got, want := boundTokens, []int{0, 1}; !slices.Equal(got, want) {
		t.Fatalf("spec-longer bound tokens = %v, want %v", got, want)
	}

	// Externals longer than spec: surplus externals stay unbound (-1).
	lang2 := externalBindingTestLanguage("a", "b", "c", "d")
	ett2 := bindExternalScannerSymbolNames(lang2, []string{"a", "b"}, func(int, gotreesitter.Symbol) {})
	if got, want := ett2, []int{0, 1, -1, -1}; !slices.Equal(got, want) {
		t.Fatalf("externals-longer externalToToken = %v, want %v", got, want)
	}
}

// TestExternalBindingLengthMismatchTotalAndCaptureRace verifies the dedicated
// length-mismatch counter (kept separate from the name-drift counter) and that
// concurrent drift recording / capture toggling is race-free under -race.
func TestExternalBindingLengthMismatchTotalAndCaptureRace(t *testing.T) {
	lang := externalBindingTestLanguage("a")
	lenBefore := externalBindingLengthMismatchTotal()
	driftBefore := externalBindingDriftTotal()
	bindExternalScannerSymbolNames(lang, []string{"a", "b", "c"}, func(int, gotreesitter.Symbol) {})
	bindExternalScannerSymbolNames(lang, []string{"a"}, func(int, gotreesitter.Symbol) {})
	if got := externalBindingLengthMismatchTotal() - lenBefore; got != 1 {
		t.Fatalf("length-mismatch delta = %d, want 1", got)
	}
	if got := externalBindingDriftTotal() - driftBefore; got != 0 {
		t.Fatalf("drift delta from length mismatch = %d, want 0 (length mismatches must not mix into drift total)", got)
	}
	const workers = 8
	const perWorker = 100
	driftBeforeConcurrent := externalBindingDriftTotal()
	lenBeforeConcurrent := externalBindingLengthMismatchTotal()
	externalBindingDriftBeginCapture()
	t.Cleanup(func() { externalBindingDriftEndCapture() })
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				noteExternalBindingDrift(i, "got", "want")
				noteExternalBindingLengthMismatch(2, 1, 1)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			externalBindingDriftBeginCapture()
			_ = externalBindingDriftEndCapture()
		}
	}()
	wg.Wait()
	_ = externalBindingDriftEndCapture()
	if got, want := externalBindingDriftTotal()-driftBeforeConcurrent, workers*perWorker; got != want {
		t.Fatalf("concurrent drift delta = %d, want %d", got, want)
	}
	if got, want := externalBindingLengthMismatchTotal()-lenBeforeConcurrent, int64(workers*perWorker); got != want {
		t.Fatalf("concurrent length-mismatch delta = %d, want %d", got, want)
	}
}

func externalBindingTestLanguage(names ...string) *gotreesitter.Language {
	symbolNames := make([]string, len(names)+1)
	symbols := make([]gotreesitter.Symbol, len(names))
	for i, name := range names {
		symbolNames[i+1] = name
		symbols[i] = gotreesitter.Symbol(i + 1)
	}
	return &gotreesitter.Language{
		SymbolNames:     symbolNames,
		ExternalSymbols: symbols,
	}
}
