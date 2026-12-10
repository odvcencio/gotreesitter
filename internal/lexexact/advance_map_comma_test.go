package lexexact

import (
	"fmt"
	"testing"
)

// ADVANCE_MAP pairs are comma separated, as in the pinned generated parser.c.
func TestAdvanceMapRequiresCommaBetweenPairs(t *testing.T) {
	body := "case 0:\n ADVANCE_MAP(%s);\n END_STATE();\n case 1:\n END_STATE();\n case 2:\n END_STATE();"
	for name, tc := range map[string]struct {
		pairs string
		ok    bool
	}{
		"separated":          {"'a', 1, 'b', 2", true},
		"trailing comma":     {"'a', 1,\n 'b', 2,\n", true},
		"single":             {"'a', 1", true},
		"missing separator":  {"'a', 1 'b', 2", false},
		"missing separator2": {"'a', 1\n 'b', 2,", false},
	} {
		_, err := parseInc(cfile("", fmt.Sprintf(body, tc.pairs)), StandardHeader)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", name, err, tc.ok)
		}
	}
}
