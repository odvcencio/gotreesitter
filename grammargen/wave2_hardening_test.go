package grammargen

import (
	"testing"
)

func TestWave2RegexHardening(t *testing.T) {
	for _, pat := range []string{
		`\x{110000}`,
		`\u{110000}`,
		`(?i)abc`,
		`(?=a)b`,
		`a{5000}`,
		`a{1,5000}`,
	} {
		if _, err := parseRegex(pat); err == nil {
			t.Errorf("parseRegex(%q) succeeded, want error", pat)
		}
	}

	if _, err := parseRegex(`(?:abc)`); err != nil {
		t.Errorf("parseRegex non-capturing group failed: %v", err)
	}

	// Overlapping unsorted inputs must merge cleanly before subtract/intersect.
	sub := subtractRuneRanges(
		[]runeRange{{10, 20}, {5, 12}},
		[]runeRange{{8, 15}, {14, 18}},
	)
	if len(sub) != 2 || sub[0] != (runeRange{5, 7}) || sub[1] != (runeRange{19, 20}) {
		t.Fatalf("subtractRuneRanges overlapping = %v, want [{5 7} {19 20}]", sub)
	}

	inter := intersectRuneRanges(
		[]runeRange{{1, 10}, {5, 15}},
		[]runeRange{{8, 12}, {11, 20}},
	)
	if len(inter) != 1 || inter[0] != (runeRange{8, 15}) {
		t.Fatalf("intersectRuneRanges overlapping = %v, want [{8 15}]", inter)
	}
}

func TestWave2ComplementRangesMaxRuneNoOverflow(t *testing.T) {
	got := complementRanges([]runeRange{{0, maxSupportedRune}})
	if len(got) != 0 {
		t.Fatalf("complement of full range = %v, want empty", got)
	}
	got2 := complementRanges([]runeRange{{1, 3}, {maxSupportedRune, maxSupportedRune}})
	if len(got2) != 2 || got2[0] != (runeRange{0, 0}) || got2[1] != (runeRange{4, maxSupportedRune - 1}) {
		t.Fatalf("complement near MaxRune = %v", got2)
	}
}
