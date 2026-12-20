package grep

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestSubstituteTemplateRespectsIdentifierBoundary(t *testing.T) {
	captures := map[string]string{
		"X":    "alpha",
		"NAME": "foo",
	}
	if got, want := substituteTemplate("$X $XYZ $X_foo $X($NAME)", captures, true), "alpha $XYZ $X_foo alpha(foo)"; got != want {
		t.Fatalf("substituteTemplate = %q, want %q", got, want)
	}
}

func TestParseQueryRejectsTrailingGarbageAfterWhereReplace(t *testing.T) {
	_, err := ParseQuery(`go::fmt.Println($X) where { $X != "" } replace { log.Println($X) } trailing`)
	if err == nil || !strings.Contains(err.Error(), "unexpected content after replace block") {
		t.Fatalf("expected trailing content error, got %v", err)
	}
}

func TestRunQueryNilResolverReturnsError(t *testing.T) {
	_, err := RunQuery(`go::fmt.Println($X)`, []byte("package p\n"), nil)
	if err == nil || !strings.Contains(err.Error(), "nil language resolver") {
		t.Fatalf("expected nil resolver error, got %v", err)
	}
}

func TestCompilePatternCustomLanguageDoesNotPanicOnMissingPlaceholder(t *testing.T) {
	orig := grammars.SnippetContexts["custom_no_placeholder"]
	grammars.SnippetContexts["custom_no_placeholder"] = "no placeholder here"
	defer func() {
		if orig == "" {
			delete(grammars.SnippetContexts, "custom_no_placeholder")
		} else {
			grammars.SnippetContexts["custom_no_placeholder"] = orig
		}
	}()

	g := grammargen.NewGrammar("custom_no_placeholder")
	g.Define("doc", grammargen.Sym("ident"))
	g.Define("ident", grammargen.Pat(`[a-z]+`))
	lang, err := grammargen.GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage: %v", err)
	}
	if _, err := CompilePattern(lang, "hello"); err != nil {
		t.Fatalf("CompilePattern failed for custom language: %v", err)
	}
}
