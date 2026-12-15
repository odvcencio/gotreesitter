package walk

import (
	"errors"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestWalkRejectsStoppedTree checks that a parser safety stop (here a
// deterministic iteration limit) is reported as an error with the exact stop
// reason instead of being published as an ordinary completed parse, while
// valid source and ordinary syntax errors keep their existing behaviour.
func TestWalkRejectsStoppedTree(t *testing.T) {
	lang := grammars.GoLanguage()
	valid := []byte("package p\nvar x = 1\n")

	// Stopped parse: no root/walker may be published as ordinary output.
	limited := gts.NewParser(lang)
	limited.SetParseWorkLimits(gts.ParseWorkLimits{IterationLimit: 1})
	root, w, err := parseWithParser(limited, lang, valid)
	if err == nil {
		t.Fatal("stopped parse: got nil error, want ParseStoppedEarlyError")
	}
	var stopped *gts.ParseStoppedEarlyError
	if !errors.As(err, &stopped) {
		t.Fatalf("stopped parse: error = %v, want ParseStoppedEarlyError", err)
	}
	if stopped.Reason != gts.ParseStopIterationLimit {
		t.Fatalf("stopped parse: reason = %q, want %q", stopped.Reason, gts.ParseStopIterationLimit)
	}
	if !errors.Is(err, gts.ErrParseStoppedEarly) {
		t.Fatalf("stopped parse: error %v does not match ErrParseStoppedEarly", err)
	}
	if root != nil || w != nil {
		t.Fatalf("stopped parse: got root=%v walker=%v, want both nil", root, w)
	}

	// Valid source through the public entry point still parses cleanly.
	root, w, err = ParseWithLanguage(lang, valid)
	if err != nil {
		t.Fatalf("valid source: unexpected error: %v", err)
	}
	if root == nil || w == nil {
		t.Fatalf("valid source: got root=%v walker=%v, want both non-nil", root, w)
	}
	if root.HasError() {
		t.Fatalf("valid source: root has error, want clean tree")
	}

	// Ordinary syntax error on a completed parse is preserved: root and
	// walker are returned with a (non-stopped) syntax error.
	root, w, err = ParseWithLanguage(lang, []byte("package p\nvar x = \n"))
	if err == nil {
		t.Fatal("syntax error source: got nil error, want syntax error")
	}
	var stopped2 *gts.ParseStoppedEarlyError
	if errors.As(err, &stopped2) {
		t.Fatalf("syntax error source: error = %v, must not be a stopped-early error", err)
	}
	if root == nil || w == nil {
		t.Fatalf("syntax error source: got root=%v walker=%v, want both non-nil", root, w)
	}
}

// TestWalkNonStoppedFailureReturnsNilRoot checks that a non-stopped parse
// failure (here a nil language) returns a nil root and Walker with a
// non-stopped error, and that the v1 migration guide's taproot example
// tells callers to check root == nil before using the root.
func TestWalkNonStoppedFailureReturnsNilRoot(t *testing.T) {
	root, walker, err := ParseWithLanguage(nil, []byte("package p\nvar x = 1\n"))
	if err == nil {
		t.Fatal("nil language: got nil error, want ErrNoLanguage")
	}
	if root != nil || walker != nil {
		t.Fatalf("nil language: got root=%v walker=%v, want both nil", root, walker)
	}
	if !errors.Is(err, gts.ErrNoLanguage) {
		t.Fatalf("nil language: error %v does not match ErrNoLanguage", err)
	}
	if errors.Is(err, gts.ErrParseStoppedEarly) {
		t.Fatalf("nil language: error %v must not match ErrParseStoppedEarly", err)
	}

	data, readErr := os.ReadFile("../../docs/v1-migration.md")
	if readErr != nil {
		t.Fatalf("read migration doc: %v", readErr)
	}
	doc := string(data)
	start := strings.Index(doc, "### 7.")
	end := strings.Index(doc, "## Before and after examples")
	if start < 0 || end < 0 || end <= start {
		t.Fatalf("migration doc: section 7 markers start=%d end=%d, want both present in order", start, end)
	}
	if section := doc[start:end]; !strings.Contains(section, "root == nil") {
		t.Fatalf("migration doc section 7: got no %q check, want root == nil before using the root", "root == nil")
	}
}

func TestSyntaxErrorNilRoot(t *testing.T) {
	w := NewWalker(grammars.GoLanguage(), nil)
	err := w.SyntaxError(nil)
	if err == nil {
		t.Fatal("SyntaxError(nil): got nil error, want error")
	}
	if err.Error() != "syntax error" {
		t.Fatalf("SyntaxError(nil) = %q, want %q", err.Error(), "syntax error")
	}
}

func TestSyntaxErrorUTF8Truncation(t *testing.T) {
	lang := grammars.GoLanguage()
	// 40 emoji = 160 bytes / 40 runes; byte-wise truncation at 30 bytes
	// would split a rune, rune-wise truncation keeps 30 whole runes.
	src := []byte("package p\nvar x = " + strings.Repeat("\U0001F600", 40) + "\n")
	root, w, err := ParseWithLanguage(lang, src)
	if err == nil {
		t.Fatal("got nil error, want syntax error")
	}
	if root == nil || w == nil {
		t.Fatalf("got root=%v walker=%v, want both non-nil", root, w)
	}
	err = w.SyntaxError(root)
	if err == nil {
		t.Fatal("SyntaxError: got nil error, want error")
	}
	if !utf8.ValidString(err.Error()) {
		t.Fatalf("SyntaxError = %q, want valid UTF-8", err.Error())
	}
	wantNear := "\"" + strings.Repeat("\U0001F600", 30) + "…\""
	if !strings.Contains(err.Error(), wantNear) {
		t.Fatalf("SyntaxError = %q, want it to contain rune-truncated near %q", err.Error(), wantNear)
	}
}

func TestLanguageFromBlob_SameNameDifferentBlobIsolation(t *testing.T) {
	goBlob := grammars.BlobByName("go")
	if len(goBlob) == 0 {
		t.Fatal("expected non-empty go blob")
	}
	luaBlob := grammars.BlobByName("lua")
	if len(luaBlob) == 0 {
		t.Fatal("expected non-empty lua blob")
	}
	const name = "walk-samename-isolation-test"

	goLang, err := LanguageFromBlob(name, goBlob)
	if err != nil {
		t.Fatalf("LanguageFromBlob(go): %v", err)
	}
	if goLang == nil {
		t.Fatal("LanguageFromBlob(go): got nil language")
	}

	luaLang, err := LanguageFromBlob(name, luaBlob)
	if err != nil {
		t.Fatalf("LanguageFromBlob(lua) under same name: %v", err)
	}
	if luaLang == nil {
		t.Fatal("LanguageFromBlob(lua): got nil language")
	}
	if luaLang == goLang {
		t.Fatal("same name with different blob returned the cached go language, want distinct language")
	}

	// Reloading each blob under the same name returns its own cached language.
	goAgain, err := LanguageFromBlob(name, goBlob)
	if err != nil {
		t.Fatalf("LanguageFromBlob(go again): %v", err)
	}
	if goAgain != goLang {
		t.Error("reload go blob: got different pointer, want cached go language")
	}
	luaAgain, err := LanguageFromBlob(name, luaBlob)
	if err != nil {
		t.Fatalf("LanguageFromBlob(lua again): %v", err)
	}
	if luaAgain != luaLang {
		t.Error("reload lua blob: got different pointer, want cached lua language")
	}
}

func TestLanguageFromBlob_FailedLoadDoesNotPoison(t *testing.T) {
	goBlob := grammars.BlobByName("go")
	if len(goBlob) == 0 {
		t.Fatal("expected non-empty go blob")
	}

	// Empty blob failure must not poison a subsequent valid load.
	const emptyName = "walk-failed-empty-blob-test"
	lang, err := LanguageFromBlob(emptyName, nil)
	if err == nil {
		t.Fatal("empty blob: got nil error, want error")
	}
	if lang != nil {
		t.Fatalf("empty blob: got lang %v, want nil", lang)
	}
	lang, err = LanguageFromBlob(emptyName, goBlob)
	if err != nil {
		t.Fatalf("valid blob after empty failure: %v", err)
	}
	if lang == nil {
		t.Fatal("valid blob after empty failure: got nil language")
	}

	// Corrupt blob failure must not poison a subsequent valid load.
	const corruptName = "walk-failed-corrupt-blob-test"
	lang, err = LanguageFromBlob(corruptName, []byte("not a language blob"))
	if err == nil {
		t.Fatal("corrupt blob: got nil error, want error")
	}
	if lang != nil {
		t.Fatalf("corrupt blob: got lang %v, want nil", lang)
	}
	lang, err = LanguageFromBlob(corruptName, goBlob)
	if err != nil {
		t.Fatalf("valid blob after corrupt failure: %v", err)
	}
	if lang == nil {
		t.Fatal("valid blob after corrupt failure: got nil language")
	}
}
