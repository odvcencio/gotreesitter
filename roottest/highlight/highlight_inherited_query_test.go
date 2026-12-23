package highlight_test

import (
	"strings"
	"testing"
)

// TestHighlightUsesParentQuery covers languages whose own query holds only what they add
// to another language. Without the query of that language nearly all of their text is plain.
func TestHighlightUsesParentQuery(t *testing.T) {
	for _, tc := range []struct{ language, source, want string }{
		{"arduino", `#include <Servo.h>
const int led = 13; // the pin
void setup() { pinMode(led, OUTPUT); }
`, "#include=keyword <Servo=string const=keyword int=type 13=number //=comment pinMode=function.builtin OUTPUT=constant.builtin"},
		{"scss", `// a note
@mixin box($w) { width: $w; }
.card { margin: 4px; &:hover { color: #fff } }
`, "//=comment @mixin=keyword width=property card=property 4px=number &=tag hover=attribute color=property fff=string.special"},
	} {
		h, _ := highlighterForEntry(t, tc.language)
		ranges := h.Highlight([]byte(tc.source))
		for _, pair := range strings.Fields(tc.want) {
			text, want, _ := strings.Cut(pair, "=")
			if got := captureAt(ranges, uint32(strings.Index(tc.source, text))); got != want {
				t.Errorf("%s: %q has capture %q, want %q", tc.language, text, got, want)
			}
		}
	}
}
