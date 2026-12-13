//go:build !grammar_subset

package grammars

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

// TestEvaluateParseSupportNilLanguage pins that a nil *Language (e.g. an
// extension whose GenerateLanguage failed, so its loader returns nil) is
// reported as unsupported instead of dereferencing the nil language.
func TestEvaluateParseSupportNilLanguage(t *testing.T) {
	report := EvaluateParseSupport(LangEntry{Name: "zz_nil_evaluate"}, nil)
	if report.Name != "zz_nil_evaluate" {
		t.Fatalf("Name = %q, want %q", report.Name, "zz_nil_evaluate")
	}
	if report.Backend != ParseBackendUnsupported {
		t.Fatalf("Backend = %q, want %q", report.Backend, ParseBackendUnsupported)
	}
	if !strings.Contains(report.Reason, "unavailable") {
		t.Fatalf("Reason = %q, want it to say the language is unavailable", report.Reason)
	}
}

// TestAuditParseSupportWithUnavailableExtensionLanguage registers an
// extension whose GenerateLanguage fails, then asserts AuditParseSupport
// reports it as unsupported without panicking, the pooled parse path returns
// an error, and markdown fence resolution reports no language. The registry
// state preserved by preserveRegistryState is restored on cleanup, which
// unregisters the temporary entry.
func TestAuditParseSupportWithUnavailableExtensionLanguage(t *testing.T) {
	preserveRegistryState(t)

	const name = "zz_nil_audit_lang"
	const ext = ".zz-nil-audit"
	preserveParserPool(t, name)

	RegisterExtension(ExtensionEntry{
		Name:           name,
		Extensions:     []string{ext},
		Aliases:        []string{"zz-nil-audit-alias"},
		HighlightQuery: "(identifier) @variable",
		GenerateLanguage: func() (*gotreesitter.Language, error) {
			return nil, errors.New("generate failed")
		},
	})

	// AuditParseSupport loads every registered language, so bound it with a
	// generous deadline instead of letting a wedged loader hang the test.
	auditDone := make(chan []ParseSupport, 1)
	go func() {
		auditDone <- AuditParseSupport()
	}()
	var reports []ParseSupport
	select {
	case reports = <-auditDone:
	case <-time.After(3 * time.Minute):
		t.Fatal("AuditParseSupport timed out")
	}

	var found *ParseSupport
	for i := range reports {
		if reports[i].Name == name {
			found = &reports[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("AuditParseSupport did not report %q", name)
	}
	if found.Backend != ParseBackendUnsupported {
		t.Fatalf("Backend = %q, want %q (reason %q)", found.Backend, ParseBackendUnsupported, found.Reason)
	}
	if !strings.Contains(found.Reason, "unavailable") {
		t.Fatalf("Reason = %q, want it to say the language is unavailable", found.Reason)
	}

	tree, err := ParseFilePooled("sample"+ext, []byte("hello\n"))
	if err == nil {
		if tree != nil {
			tree.Release()
		}
		t.Fatalf("ParseFilePooled with unavailable language: want error, got nil")
	}
	if tree != nil {
		t.Fatalf("ParseFilePooled with unavailable language: tree = %v, want nil", tree)
	}

	lang, query, _, ok := resolveMarkdownFenceLanguage(name)
	if ok || lang != nil || query != "" {
		t.Fatalf("resolveMarkdownFenceLanguage(%q) = (%v, %q, ok=%v), want no language", name, lang, query, ok)
	}
}

// TestParseFilePooledAndFenceWithNilLanguageFunc registers an entry whose
// Language loader func itself is nil. Registration normalizes that to a
// loader returning nil, so the pooled path must return an error (instead of
// panicking on a nil func call) and fence resolution must report no
// language.
func TestParseFilePooledAndFenceWithNilLanguageFunc(t *testing.T) {
	preserveRegistryState(t)

	const name = "zz_nil_func_lang"
	const ext = ".zz-nil-func"
	preserveParserPool(t, name)

	Register(LangEntry{
		Name:           name,
		Extensions:     []string{ext},
		HighlightQuery: "(identifier) @variable",
		// Language is intentionally nil: a nil loader func.
	})

	tree, err := ParseFilePooled("sample"+ext, []byte("hello\n"))
	if err == nil {
		if tree != nil {
			tree.Release()
		}
		t.Fatal("ParseFilePooled with nil Language func: want error, got nil")
	}
	if tree != nil {
		t.Fatalf("ParseFilePooled with nil Language func: tree = %v, want nil", tree)
	}

	entry := DetectLanguage("sample" + ext)
	if entry == nil {
		t.Fatalf("DetectLanguage did not return registered entry %q", name)
	}
	if entry.Language == nil {
		t.Fatal("registered entry has nil Language func, want callable loader returning nil")
	}
	report := EvaluateParseSupport(*entry, entry.Language())
	if report.Backend != ParseBackendUnsupported || !strings.Contains(report.Reason, "unavailable") {
		t.Fatalf("EvaluateParseSupport = (%q, %q), want unsupported/unavailable", report.Backend, report.Reason)
	}

	lang, query, _, ok := resolveMarkdownFenceLanguage(name)
	if ok || lang != nil || query != "" {
		t.Fatalf("resolveMarkdownFenceLanguage(%q) = (%v, %q, ok=%v), want no language", name, lang, query, ok)
	}
}
