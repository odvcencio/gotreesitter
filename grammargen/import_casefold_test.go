package grammargen

import "testing"

// TestMakeCaseInsensitivePatternClassIntersection pins the case-folding of
// character-class intersections (`&&[...]`). The nested class must be folded
// on its own, keeping a leading `^`: `[a-z&&[^aeiou]]/i` matches consonants,
// and folding that escaped the nested `^` (as `\\^`) turned the subtraction
// into a literal set of vowels. Folded text is asserted exactly, and the
// folded pattern is compiled with parseRegex to assert membership.
func TestMakeCaseInsensitivePatternClassIntersection(t *testing.T) {
	cases := []struct {
		pattern    string
		wantFolded string
		mustMatch  []rune
		mustNotHas []rune
	}{
		{
			pattern:    `[a-z&&[^aeiou]]`,
			wantFolded: `[a-zA-Z&&[^aAeEiIoOuU]]`,
			mustMatch:  []rune{'b', 'B', 'z', 'Z'},
			mustNotHas: []rune{'a', 'A', 'e', 'E', '0', '_'},
		},
		{
			pattern:    `[a-z&&[b-d]]`,
			wantFolded: `[a-zA-Z&&[b-dB-D]]`,
			mustMatch:  []rune{'b', 'B', 'c', 'C', 'd'},
			mustNotHas: []rune{'a', 'A', 'e', 'E'},
		},
		{
			pattern:    `[a-z&&[^aeiou]&&[^x]]`,
			wantFolded: `[a-zA-Z&&[^aAeEiIoOuU]&&[^xX]]`,
			mustMatch:  []rune{'b', 'B'},
			mustNotHas: []rune{'a', 'x', 'X'},
		},
		{
			pattern:    `[^a-z&&[^aeiou]]`,
			wantFolded: `[^a-zA-Z&&[^aAeEiIoOuU]]`,
			mustMatch:  []rune{'a', 'A', '0'},
			mustNotHas: []rune{'b', 'B', 'z'},
		},
		{
			// Real intersection from tree-sitter-swift's identifier pattern
			// (see grammargen/swift_grammar.go): the negated nested class
			// subtracts digits and keycap components. Folding must leave
			// this pattern unchanged.
			pattern:    `[_\p{XID_Start}\p{Emoji}&&[^0-9#*]]`,
			wantFolded: `[_\p{XID_Start}\p{Emoji}&&[^0-9#*]]`,
			mustMatch:  []rune{'_', 'a', 'A'},
			mustNotHas: []rune{'5', '#', '*'},
		},
		{
			// Real intersection from tree-sitter-nim's identifier pattern
			// (grammar.json): a large Unicode negation set. Folding must
			// leave this pattern unchanged.
			pattern:    `[a-zA-Z&&[^∙∘×★⊗⊘⊙⊛⊠⊡∩∧⊓±⊕⊖⊞⊟∪∨⊔]]`,
			wantFolded: `[a-zA-ZA-Z&&[^∙∘×★⊗⊘⊙⊛⊠⊡∩∧⊓±⊕⊖⊞⊟∪∨⊔]]`,
			mustMatch:  []rune{'b', 'B', 'z'},
			mustNotHas: []rune{'∙', '×', '0'},
		},
		{
			// Members after a nested intersection still need their case
			// partners: B-D after [b] must also contribute b-d.
			pattern:    `[a-z&&[b]B-D]`,
			wantFolded: `[a-zA-Z&&[bB]B-Db-d]`,
			mustMatch:  []rune{'b', 'B', 'c', 'C', 'd', 'D'},
			mustNotHas: []rune{'a', 'A', 'e', 'E', 'z'},
		},
		{
			pattern:    `[a-z&&[b]b-d]`,
			wantFolded: `[a-zA-Z&&[bB]b-dB-D]`,
			mustMatch:  []rune{'b', 'B', 'c', 'C', 'd', 'D'},
			mustNotHas: []rune{'a', 'A', 'e', 'E', 'z'},
		},
		{
			pattern:    `[A-Z&&[B]b-d]`,
			wantFolded: `[A-Za-z&&[bB]b-dB-D]`,
			mustMatch:  []rune{'b', 'B', 'c', 'C', 'd', 'D'},
			mustNotHas: []rune{'a', 'A', 'e', 'E', 'z', 'Z'},
		},
	}
	for _, tc := range cases {
		t.Run(tc.pattern, func(t *testing.T) {
			folded := makeCaseInsensitivePattern(tc.pattern)
			if folded != tc.wantFolded {
				t.Fatalf("makeCaseInsensitivePattern(%q) = %q, want %q", tc.pattern, folded, tc.wantFolded)
			}
			node, err := parseRegex(folded)
			if err != nil {
				t.Fatalf("parseRegex(folded %q from %q): %v", folded, tc.pattern, err)
			}
			for _, r := range tc.mustMatch {
				if !classContainsRune(t, node, r) {
					t.Errorf("pattern %q folded to %q: %q (%U) must match, but does not", tc.pattern, folded, string(r), r)
				}
			}
			for _, r := range tc.mustNotHas {
				if classContainsRune(t, node, r) {
					t.Errorf("pattern %q folded to %q: %q (%U) must not match, but does", tc.pattern, folded, string(r), r)
				}
			}
		})
	}
}

// TestMakeCaseInsensitivePatternRawHyphenRangeLowEndpoint pins the folding
// of `[Z-a--/]`: after the one-letter shifted intervals (`zA`) appended for
// the `Z-a` range, the following range's raw `-` low endpoint must be
// escaped (`\\-`), or the folded pattern contains the invalid range `A--`.
func TestMakeCaseInsensitivePatternRawHyphenRangeLowEndpoint(t *testing.T) {
	const pattern = `[Z-a--/]`
	const wantFolded = `[Z-azA\--/]`
	folded := makeCaseInsensitivePattern(pattern)
	if folded != wantFolded {
		t.Fatalf("makeCaseInsensitivePattern(%q) = %q, want %q", pattern, folded, wantFolded)
	}
	node, err := parseRegex(folded)
	if err != nil {
		t.Fatalf("parseRegex(folded %q): %v", folded, err)
	}
	for _, r := range []rune{'Z', 'a', 'z', 'A', '-', '.', '/'} {
		if !classContainsRune(t, node, r) {
			t.Errorf("folded %q: %q (%U) must match, but does not", folded, string(r), r)
		}
	}
	for _, r := range []rune{'b', 'B', '0'} {
		if classContainsRune(t, node, r) {
			t.Errorf("folded %q: %q (%U) must not match, but does", folded, string(r), r)
		}
	}
}
