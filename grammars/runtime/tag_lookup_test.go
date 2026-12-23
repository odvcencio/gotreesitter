//go:build !grammar_subset

package grammarruntime

import (
	"slices"
	"strings"
	"testing"
)

// TestTagLookupsFollowTheTables: tag_type_for_name of each tag.h goes through its table from the
// start. The lookups by name must give the same type for every name of the table, in both cases, and
// for names that only look like one.
func TestTagLookupsFollowTheTables(t *testing.T) {
	upper := htmlCTagNames[:]
	lower := strings.Fields(strings.ToLower(strings.Join(upper, " ")))
	names := []string{"", "X", "X-SLOT", "X-SLOT:", "X-SLOT:A", "É"}
	for _, n := range upper {
		names = append(names, n, n+"X", "X"+n, n[:len(n)-1])
	}
	for _, c := range []struct {
		scanner       string
		typeOf        func(name []byte) uint32
		table         []string
		endOfVoidTags int
		custom        uint32
		special       map[string]uint32
	}{
		{"html and vue", htmlCTypeForName, upper, 23, 126, nil},
		{"svelte", func(n []byte) uint32 { return svelteCTagForName(n).typ }, lower, 23, 126, nil},
		{"blade", bladeCTypeForName, upper, 23, 126, map[string]uint32{"X-SLOT": 127, "X-SLOT:A": 127}},
		{"angular", angularExactTypeForName, upper[:125], 23, 128, nil},
		{"astro", astroExactTypeForName, astroExactTagNames[:], 21, 126, map[string]uint32{"": 0}},
	} {
		found := 0
		for _, name := range append(slices.Clone(names), strings.Split(strings.ToLower(strings.Join(names, " ")), " ")...) {
			want, special := c.special[name]
			if i := slices.Index(c.table, name); i >= 0 {
				found++
				want = uint32(i)
				if i >= c.endOfVoidTags {
					want++
				}
			} else if !special {
				want = c.custom
			}
			if got := c.typeOf([]byte(name)); got != want {
				t.Errorf("%s: the type of %q is %d, want %d", c.scanner, name, got, want)
			}
		}
		if found < len(c.table) {
			t.Errorf("%s: %d of %d names tried", c.scanner, found, len(c.table))
		}
	}
	if tag := svelteCTagForName([]byte("custom")); string(tag.name) != "custom" {
		t.Errorf("svelte: a tag called custom has the name %q", tag.name)
	}
}

// TestContentRulesFollowC: tag_can_contain (tree-sitter-html tag.h:345-385, tree-sitter-angular
// tag.h:353-398, tree-sitter-astro tag.h:351-398) for every pair of types.
func TestContentRulesFollowC(t *testing.T) {
	refused := map[string]string{
		"LI": "LI", "DT": "DT DD", "DD": "DT DD", "RB": "RB RT RP", "RT": "RB RT RP", "RP": "RB RT RP",
		"OPTGROUP": "OPTGROUP", "TR": "TR", "TD": "TD TH TR", "TH": "TD TH TR",
		"P": "ADDRESS ARTICLE ASIDE BLOCKQUOTE DETAILS DIV DL FIELDSET FIGCAPTION FIGURE FOOTER FORM " +
			"H1 H2 H3 H4 H5 H6 HEADER HR MAIN NAV OL P PRE SECTION",
	}
	for _, c := range []struct {
		scanner       string
		canContain    func(parent, child *htmlCTag) bool
		table         []string
		endOfVoidTags int
		interpolation uint32 // fits everywhere
	}{
		{"html", htmlCCanContain, htmlCTagNames[:], 23, 1000},
		{"angular", angularExactCanContain, htmlCTagNames[:125], 23, 126},
		{"astro", astroExactCanContain, astroExactTagNames[:], 21, 124},
	} {
		nameOf := map[uint32]string{}
		for i, n := range c.table {
			if i >= c.endOfVoidTags {
				i++
			}
			nameOf[uint32(i)] = strings.ToUpper(n)
		}
		for parent := uint32(0); parent < 132; parent++ {
			for child := uint32(0); child < 132; child++ {
				want := !slices.Contains(strings.Fields(refused[nameOf[parent]]), nameOf[child])
				if nameOf[parent] == "COLGROUP" {
					want = nameOf[child] == "COL"
				}
				if child == c.interpolation {
					want = true
				}
				if got := c.canContain(&htmlCTag{typ: parent}, &htmlCTag{typ: child}); got != want {
					t.Errorf("%s: %s (%d) in %s (%d) is %v, want %v", c.scanner, nameOf[child], child, nameOf[parent], parent, got, want)
				}
			}
		}
	}
}

// TestRstCharacterTestsFollowTheLists: is_start_char and is_end_char go through the lists of
// punctuation_chars.h.
func TestRstCharacterTestsFollowTheLists(t *testing.T) {
	in := func(c rune, list []rune) bool {
		return slices.Contains(list, c) || slices.Contains(rstDelimChars[:], c) ||
			slices.ContainsFunc(rstDelimRanges, func(r [2]rune) bool { return r[0] <= c && c <= r[1] })
	}
	for c := rune(-2); c < 0x12500; c++ {
		if got, want := rstIsStartChar(c), in(c, rstStartChars[:]); got != want {
			t.Errorf("start character %q (%#x): %v, want %v", c, c, got, want)
		}
		if got, want := rstIsEndChar(c), in(c, rstEndChars[:]); got != want {
			t.Errorf("end character %q (%#x): %v, want %v", c, c, got, want)
		}
	}
}
