package engine

import (
	"errors"
	"fmt"
	"testing"
)

func TestUTF16DispatchFallback_InvalidRangeNotRetried(t *testing.T) {
	source := []uint16{'a', 'b'}
	err := fmt.Errorf("utf16: byte offset too large: %w", ErrInvalidUTF16Range)
	tree := utf16DispatchFallback(source, err, nil)
	if tree == nil {
		t.Fatal("fallback returned nil tree")
	}
	if tree.utf16Map != nil || tree.sourceEncoding == InputEncodingUTF16 {
		t.Fatalf("invalid-range fallback attached UTF-16 source (encoding %v, map %v)", tree.sourceEncoding, tree.utf16Map)
	}
	if len(tree.Source()) != 0 {
		t.Fatalf("invalid-range fallback source = %q, want empty", tree.Source())
	}

	// Other parser errors keep the encoded UTF-16 view.
	tree = utf16DispatchFallback(source, errors.New("parse failed"), nil)
	if tree.utf16Map == nil || tree.sourceEncoding != InputEncodingUTF16 {
		t.Fatalf("fallback for other errors lost the UTF-16 view (encoding %v, map %v)", tree.sourceEncoding, tree.utf16Map)
	}
	if got := string(tree.Source()); got != "ab" {
		t.Fatalf("fallback source = %q, want %q", got, "ab")
	}
}
