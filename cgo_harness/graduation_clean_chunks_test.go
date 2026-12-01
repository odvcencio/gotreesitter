//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
)

func TestGradCleanCHandlesChunkBoundaries(t *testing.T) {
	_, lang := ccoreLanguages(t, "json")
	ctx := &gradCtx{cLang: lang}
	// Start a three-byte rune at the final byte of 512-byte and 16 KiB boundaries.
	for _, boundary := range []int{512, 16 << 10} {
		prefix := `["` + strings.Repeat("a", boundary-3) + "界" + strings.Repeat("b", 2*boundary)
		for _, input := range []struct {
			name   string
			suffix string
			clean  bool
		}{
			{name: "complete", suffix: `"]`, clean: true},
			{name: "missing-bracket", suffix: `"`},
		} {
			t.Run(fmt.Sprintf("%d/%s", boundary, input.name), func(t *testing.T) {
				if got := gradCleanC(ctx, []byte(prefix+input.suffix)); got != input.clean {
					t.Fatalf("boundary=%d gradCleanC = %t, want %t", boundary, got, input.clean)
				}
			})
		}
	}
	for _, tc := range []struct {
		name  string
		text  string
		clean bool
	}{
		{name: "leading-padding-with-syntax", text: "   [1, 2]\n", clean: true},
		{name: "whitespace-only-rejected", text: "      \n", clean: false},
		{name: "leading-garbage-rejected", text: "@@@ [1, 2]\n", clean: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gradCleanC(ctx, []byte(tc.text)); got != tc.clean {
				t.Fatalf("gradCleanC(%q) = %t, want %t", tc.text, got, tc.clean)
			}
		})
	}
}

func TestGradCleanSessionIncrementalAcceptAndReject(t *testing.T) {
	_, lang := ccoreLanguages(t, "json")
	if got := corecords.NewCleanSession(lang, []byte(`{"a":`)); got != nil {
		got.Close()
		t.Fatal("NewCleanSession accepted an invalid JSON document")
	}
	initial := []byte("{\"a\": 1}\n")
	sess := corecords.NewCleanSession(lang, initial)
	if sess == nil {
		t.Fatal("NewCleanSession rejected valid JSON")
	}
	defer sess.Close()
	// Rejected edit must return false and leave the prior clean tree intact.
	broken := []byte("{\"a\": }\n")
	if sess.TryEdit(corecords.CleanEdit{
		StartByte: 6, OldEndByte: 7, NewEndByte: 6,
		StartRow: 0, StartCol: 6, OldEndRow: 0, OldEndCol: 7, NewEndRow: 0, NewEndCol: 6,
	}, broken) {
		t.Fatal("TryEdit accepted a broken JSON edit")
	}
	// Valid edit applied to the preserved initial tree must succeed.
	valid := []byte("{\"a\": 1} \n")
	if !sess.TryEdit(corecords.CleanEdit{
		StartByte: 8, OldEndByte: 8, NewEndByte: 9,
		StartRow: 0, StartCol: 8, OldEndRow: 0, OldEndCol: 8, NewEndRow: 0, NewEndCol: 9,
	}, valid) {
		t.Fatal("TryEdit rejected a valid JSON edit after a failed candidate")
	}
}
