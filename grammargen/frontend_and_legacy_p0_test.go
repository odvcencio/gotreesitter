package grammargen

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

func TestImportGrammarJSONKeyOrderLargeObjectAndDedup(t *testing.T) {
	// Build a JSON object well past json.Decoder's internal 512-byte buffer so
	// jsonReaderImpl.Read hits EOF on a refill; returning a non-io.EOF error
	// previously truncated extractKeyOrder silently.
	var sb strings.Builder
	sb.WriteByte('{')
	const n = 60
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `"rule_%02d":{"type":"STRING","value":"tok_%02d"}`, i, i)
	}
	// Duplicate key should not appear twice.
	sb.WriteString(`,"rule_00":{"type":"STRING","value":"tok_00"}`)
	sb.WriteByte('}')

	keys := extractKeyOrder(json.RawMessage(sb.String()))
	if len(keys) != n {
		t.Fatalf("extractKeyOrder len = %d, want %d", len(keys), n)
	}
	for i := 0; i < n; i++ {
		want := fmt.Sprintf("rule_%02d", i)
		if keys[i] != want {
			t.Fatalf("keys[%d] = %q, want %q", i, keys[i], want)
		}
	}
}

func TestEmitGrammarGoPreservesCR(t *testing.T) {
	g := NewGrammar("cr_pattern_test")
	g.Define("root", Pat("[^\r]+"))

	srcBytes, err := EmitGrammarGo(g, "grammargen", "CRPatternGrammar")
	if err != nil {
		t.Fatalf("EmitGrammarGo: %v", err)
	}
	src := string(srcBytes)
	if strings.Contains(src, "`[^\r]+`") {
		t.Fatalf("EmitGrammarGo emitted raw backtick string containing literal CR, which Go strips:\n%s", src)
	}
	if !strings.Contains(src, `Pat("[^\r]+")`) {
		t.Fatalf("EmitGrammarGo did not quote CR pattern with strconv.Quote:\n%s", src)
	}
}

func TestRunTestsUsesTreeErrorStateNotSExprSubstring(t *testing.T) {
	g := NewGrammar("error_named_rule")
	g.Define("source_file", Sym("ERROR_STATEMENT"))
	g.Define("ERROR_STATEMENT", Str("ok"))
	g.Tests = []TestCase{
		{Name: "valid_error_named_rule", Input: "ok", Expected: "(source_file (ERROR_STATEMENT))"},
		{Name: "invalid_input", Input: "bad", ExpectError: true},
	}

	if err := RunTests(g); err != nil {
		t.Fatalf("RunTests failed on valid grammar with rule named ERROR_STATEMENT: %v", err)
	}
}

func TestGeneratePropagatesValidationAndCancellation(t *testing.T) {
	g := NewGrammar("tb_validate_cancel")
	g.Define("source_file", Str("ok"))
	g.Define("unused_rule", Str("never"))

	report, err := GenerateWithReport(g)
	if err != nil {
		t.Fatalf("GenerateWithReport: %v", err)
	}
	if len(report.Warnings) == 0 {
		t.Fatalf("GenerateWithReport returned 0 warnings, want unused_rule warning")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := GenerateLanguageWithContext(ctx, g); err == nil {
		t.Fatal("GenerateLanguageWithContext ignored cancelled context")
	}

	// A deadline that passes during the build ends it with that error.
	if _, _, err := GenerateLanguageAndBlobWithContext(&expiringContext{Context: context.Background(), asks: 5}, g); err != context.DeadlineExceeded {
		t.Fatalf("GenerateLanguageAndBlobWithContext with a deadline that passes during the build: %v", err)
	}

	// A deadline that passes during the build ends it with that error.
	if _, _, err := GenerateLanguageAndBlobWithContext(&expiringContext{Context: context.Background(), asks: 5}, g); err != context.DeadlineExceeded {
		t.Fatalf("GenerateLanguageAndBlobWithContext(TableBuilderTreeSitter) with a deadline that passes during the build: %v", err)
	}
}

// expiringContext passes its deadline after it was asked for its error asks times.
type expiringContext struct {
	context.Context
	asks int
}

func (c *expiringContext) Err() error {
	if c.asks--; c.asks < 0 {
		return context.DeadlineExceeded
	}
	return nil
}

func TestNegatedPropertyInCharClass(t *testing.T) {
	// [\P{L}] inside a character class must match non-letters (e.g. digits)
	// and reject letters.
	g := NewGrammar("negated_prop_class")
	g.Define("source_file", Sym("non_letter"))
	g.Define("non_letter", Pat(`[\P{L}]+`))
	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage: %v", err)
	}

	okTree, err := gotreesitter.NewParser(lang).Parse([]byte("12345"))
	if err != nil {
		t.Fatalf("Parse digits: %v", err)
	}
	defer okTree.Release()
	if okTree.RootNode().HasError() {
		t.Fatalf("expected digits to match [\\P{L}]+, got %s", okTree.RootNode().SExpr(lang))
	}

	badTree, err := gotreesitter.NewParser(lang).Parse([]byte("abc"))
	if err != nil {
		t.Fatalf("Parse letters: %v", err)
	}
	defer badTree.Release()
	if !badTree.RootNode().HasError() {
		t.Fatalf("expected letters to be rejected by [\\P{L}]+, got %s", badTree.RootNode().SExpr(lang))
	}
}

func TestAssembleNeverEmitsSoloShiftRepeat(t *testing.T) {
	// Only a shift that shares its action group with a reduction may be marked
	// as a repetition.
	g := NewGrammar("solo_shift_repeat")
	g.SetExtras(Pat(`\s`))
	g.Define("source_file", Repeat1(Sym("item")))
	g.Define("item", Seq(Str("a"), Optional(Str("b"))))

	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage: %v", err)
	}
	for idx, entry := range langtables.Fields(lang).ParseActions {
		hasReduce := false
		for _, a := range entry.Actions {
			if a.Type == engine.ParseActionReduce {
				hasReduce = true
				break
			}
		}
		if hasReduce {
			continue
		}
		for _, a := range entry.Actions {
			if a.Type == engine.ParseActionShift && a.Repetition {
				t.Fatalf("ParseActions[%d] has solo SHIFT_REPEAT without paired REDUCE: %+v", idx, entry.Actions)
			}
		}
	}
}
