//go:build js && wasm

package main

import (
	"reflect"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// TestHighlightWithFallbackGen mirrors the wasm/runtime stub test for the
// identical copy in main.go: only an accepted_prefix stop falls back; a
// real safety stop is returned as-is with zero fallback calls.
func TestHighlightWithFallbackGen(t *testing.T) {
	src := []byte("name: [\n")
	fallbackRanges := []gotreesitter.HighlightRange{{StartByte: 0, EndByte: 4, Capture: "fallback"}}

	t.Run("iteration limit stop does not fall back", func(t *testing.T) {
		stopErr := &gotreesitter.ParseStoppedEarlyError{Reason: gotreesitter.ParseStopIterationLimit}
		fallbackCalls := 0
		strict := func(source []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
			return nil, nil, stopErr
		}
		fallback := func(source []byte) []gotreesitter.HighlightRange {
			fallbackCalls++
			return fallbackRanges
		}
		ranges, tree, err := highlightWithFallback(strict, fallback, src)
		if err != stopErr {
			t.Fatalf("err = %v, want the strict stop error %v", err, stopErr)
		}
		if tree != nil || ranges != nil {
			t.Fatalf("tree=%v ranges=%v, want nil, nil", tree, ranges)
		}
		if fallbackCalls != 0 {
			t.Fatalf("fallback calls = %d, want 0 for a real safety stop", fallbackCalls)
		}
	})

	t.Run("accepted prefix falls back once", func(t *testing.T) {
		strict := func(source []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
			return nil, nil, &gotreesitter.ParseStoppedEarlyError{Reason: gotreesitter.ParseStopAcceptedPrefix}
		}
		fallbackCalls := 0
		fallback := func(source []byte) []gotreesitter.HighlightRange {
			fallbackCalls++
			return fallbackRanges
		}
		ranges, tree, err := highlightWithFallback(strict, fallback, src)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if tree != nil {
			t.Fatalf("tree = %v, want nil", tree)
		}
		if !reflect.DeepEqual(ranges, fallbackRanges) {
			t.Fatalf("ranges = %v, want fallback ranges %v", ranges, fallbackRanges)
		}
		if fallbackCalls != 1 {
			t.Fatalf("fallback calls = %d, want exactly 1", fallbackCalls)
		}
	})

	t.Run("success passes through", func(t *testing.T) {
		strictRanges := []gotreesitter.HighlightRange{{StartByte: 1, EndByte: 2, Capture: "strict"}}
		strict := func(source []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
			return strictRanges, nil, nil
		}
		fallback := func(source []byte) []gotreesitter.HighlightRange {
			t.Fatal("fallback must not be called on success")
			return nil
		}
		ranges, tree, err := highlightWithFallback(strict, fallback, src)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if tree != nil {
			t.Fatalf("tree = %v, want nil", tree)
		}
		if !reflect.DeepEqual(ranges, strictRanges) {
			t.Fatalf("ranges = %v, want strict ranges %v", ranges, strictRanges)
		}
	})
}
