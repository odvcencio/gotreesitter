package engine

import (
	"strings"
	"testing"
	"time"
)

func TestLanguageSymbolDomainBounds(t *testing.T) {
	mkNames := func(n int) []string {
		names := make([]string, n)
		for i := range names {
			names[i] = "s"
		}
		return names
	}
	cases := []struct {
		name        string
		lang        *Language
		valid       bool
		mustContain []string
	}{
		{
			name:  "symbol count at max ordinary domain",
			lang:  NewLanguage(&LanguageFields{SymbolCount: 65534, TokenCount: 1}),
			valid: true,
		},
		{
			name:  "symbol count at error symbol",
			lang:  NewLanguage(&LanguageFields{SymbolCount: 65535, TokenCount: 1}),
			valid: false,
		},
		{
			name:  "symbol count beyond uint16 domain",
			lang:  NewLanguage(&LanguageFields{SymbolCount: 65536, TokenCount: 1}),
			valid: false,
		},
		{
			name:  "token count beyond domain",
			lang:  NewLanguage(&LanguageFields{SymbolCount: 2, TokenCount: 65535, SymbolNames: []string{"end", "a"}}),
			valid: false,
		},
		{
			name:        "token count beyond domain with zero symbol count",
			lang:        NewLanguage(&LanguageFields{SymbolCount: 0, TokenCount: 65535}),
			valid:       false,
			mustContain: []string{"TokenCount", "65534"},
		},
		{
			name:  "small symbol count with oversized name table",
			lang:  NewLanguage(&LanguageFields{SymbolCount: 2, TokenCount: 1, SymbolNames: mkNames(65535)}),
			valid: false,
		},
		{
			name:  "small symbol count with oversized metadata table",
			lang:  NewLanguage(&LanguageFields{SymbolCount: 2, TokenCount: 1, SymbolNames: []string{"end", "a"}, SymbolMetadata: make([]SymbolMetadata, 65536)}),
			valid: false,
		},
		{
			name: "virtual alias beyond SymbolCount within domain",
			lang: NewLanguage(&LanguageFields{
				SymbolCount:    3,
				TokenCount:     1,
				SymbolNames:    []string{"end", "a", "b", "alias_a", "alias_b"},
				SymbolMetadata: make([]SymbolMetadata, 5),
				AliasSequences: [][]Symbol{{3, 4}},
			}),
			valid: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDecodedLanguage(tc.lang)
			if tc.valid && err != nil {
				t.Fatalf("validateDecodedLanguage rejected a representable language: %v", err)
			}
			if !tc.valid {
				if err == nil {
					t.Fatal("validateDecodedLanguage accepted an unrepresentable symbol domain")
				}
				if tc.mustContain != nil {
					for _, want := range tc.mustContain {
						if !strings.Contains(err.Error(), want) {
							t.Fatalf("validateDecodedLanguage error %q does not contain %q", err.Error(), want)
						}
					}
				} else if !strings.Contains(err.Error(), "65534") && !strings.Contains(err.Error(), "symbol") && !strings.Contains(err.Error(), "Symbol") && !strings.Contains(err.Error(), "Token") {
					t.Fatalf("validateDecodedLanguage error does not describe the symbol domain: %v", err)
				}
			}
		})
	}

	// The decoded path must reject through LoadLanguage as well.
	lang := NewLanguage(&LanguageFields{SymbolCount: 65535, TokenCount: 1})
	blob := gobGzipBlob(t, lang)
	if _, err := LoadLanguage(blob); err == nil {
		t.Fatal("LoadLanguage accepted SymbolCount 65535")
	} else if !strings.Contains(err.Error(), "65534") {
		t.Fatalf("LoadLanguage error does not mention the 65534 ordinary-symbol limit: %v", err)
	}
}

func TestQueryAnalysisSymbolIterationTerminates(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		StateCount:   1,
		TokenCount:   1,
		SymbolCount:  65536,
		ParseTable:   [][]uint16{{0}},
		ParseActions: []ParseActionEntry{{}},
	})
	done := make(chan *languageChildAnalysis, 1)
	go func() { done <- buildLanguageChildAnalysis(lang) }()
	select {
	case a := <-done:
		if a == nil {
			t.Fatal("buildLanguageChildAnalysis returned nil")
		}
		if a.ok {
			t.Fatal("buildLanguageChildAnalysis reported ok for an unrepresentable symbol domain")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("buildLanguageChildAnalysis did not terminate for SymbolCount=65536")
	}
}
