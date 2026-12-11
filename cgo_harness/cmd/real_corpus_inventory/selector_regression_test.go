package main

import (
	"strings"
	"testing"
)

func TestSelectLanguageNamesUnknownSelectorEmptyStatuses(t *testing.T) {
	got, err := selectLanguageNames(nil, "bogus-selector")
	if err == nil {
		t.Fatalf("selectLanguageNames(nil, bogus) = %v, nil error; want unknown selector error", got)
	}
	if !strings.Contains(err.Error(), "bogus-selector") {
		t.Fatalf("error = %q, want it to name the unknown selector", err)
	}
}

func TestSelectLanguageNamesKnownSelectorEmptyStatuses(t *testing.T) {
	got, err := selectLanguageNames(nil, "all")
	if err != nil {
		t.Fatalf("selectLanguageNames(nil, all) error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got = %v, want empty", got)
	}
}
