//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"
)

func TestGradCleanCHandlesChunkBoundaries(t *testing.T) {
	_, lang := ccoreLanguages(t, "json")
	ctx := &gradCtx{cLang: lang}
	// Start a three-byte rune at the final byte of the first 16 KiB chunk.
	prefix := `["` + strings.Repeat("a", (16<<10)-3) + "界" + strings.Repeat("b", 32<<10)
	for _, input := range []struct {
		name   string
		suffix string
		clean  bool
	}{
		{name: "complete", suffix: `"]`, clean: true},
		{name: "missing-bracket", suffix: `"`},
	} {
		t.Run(input.name, func(t *testing.T) {
			if got := gradCleanC(ctx, []byte(prefix+input.suffix)); got != input.clean {
				t.Fatalf("gradCleanC = %t, want %t", got, input.clean)
			}
		})
	}
}
