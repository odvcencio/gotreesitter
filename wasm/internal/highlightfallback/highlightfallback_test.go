package highlightfallback

import (
	"errors"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestWithFallbackStrictSuccessSkipsFallback(t *testing.T) {
	want := []gotreesitter.HighlightRange{{StartByte: 0, EndByte: 3, Capture: "keyword"}}
	fallbackCalled := false
	got, tree, err := WithFallback(
		func([]byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
			return want, nil, nil
		},
		func([]byte) []gotreesitter.HighlightRange {
			fallbackCalled = true
			return nil
		},
		[]byte("foo"),
	)
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if tree != nil {
		t.Fatalf("tree = %v, want nil", tree)
	}
	if fallbackCalled {
		t.Fatal("fallback called on strict success")
	}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("got = %v, want %v", got, want)
	}
}

func TestWithFallbackAcceptedPrefixUsesFallback(t *testing.T) {
	want := []gotreesitter.HighlightRange{{StartByte: 1, EndByte: 4, Capture: "string"}}
	fallbackCalled := false
	got, tree, err := WithFallback(
		func([]byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
			return nil, nil, &gotreesitter.ParseStoppedEarlyError{Reason: gotreesitter.ParseStopAcceptedPrefix}
		},
		func([]byte) []gotreesitter.HighlightRange {
			fallbackCalled = true
			return want
		},
		[]byte("foo"),
	)
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if tree != nil {
		t.Fatalf("tree = %v, want nil", tree)
	}
	if !fallbackCalled {
		t.Fatal("expected fallback on accepted_prefix stop")
	}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("got = %v, want %v", got, want)
	}
}

func TestWithFallbackNonAcceptedPrefixErrorPropagates(t *testing.T) {
	sentinel := errors.New("other error")
	fallbackCalled := false
	_, _, err := WithFallback(
		func([]byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
			return nil, nil, sentinel
		},
		func([]byte) []gotreesitter.HighlightRange {
			fallbackCalled = true
			return nil
		},
		[]byte("foo"),
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	if fallbackCalled {
		t.Fatal("fallback called on non-accepted_prefix error")
	}

	budgetStop := &gotreesitter.ParseStoppedEarlyError{Reason: gotreesitter.ParseStopMemoryBudget}
	_, _, err = WithFallback(
		func([]byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
			return nil, nil, budgetStop
		},
		func([]byte) []gotreesitter.HighlightRange {
			fallbackCalled = true
			return nil
		},
		[]byte("foo"),
	)
	if !errors.Is(err, budgetStop) {
		t.Fatalf("err = %v, want %v", err, budgetStop)
	}
	if fallbackCalled {
		t.Fatal("fallback called on token_limit stop")
	}
}
