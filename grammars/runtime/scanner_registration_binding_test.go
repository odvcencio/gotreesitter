//go:build !grammar_subset

package grammarruntime

import (
	"reflect"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// TestRegisteredScannersBindThroughTheRealRegistration verifies that each
// scanner (python, javascript, typescript, tsx) is registered, its payload type
// matches Create, and the core binds it directly and behind one and two order
// adapters and produces C-faithful scan output.
func TestRegisteredScannersBindThroughTheRealRegistration(t *testing.T) {
	cases := []struct {
		lang     string
		scanner  gotreesitter.ExternalScanner
		external string // the external symbol that is the only one valid
		src      string
		pos      int
	}{
		// scanner.c:133-135: an automatic semicolon is accepted at byte 0.
		{"javascript", JavaScriptExternalScanner{}, "_automatic_semicolon", "a", 0},
		// scanner.h:90-101: "}" returns at once, with no JSX veto.
		{"typescript", TypeScriptExternalScanner{}, "_automatic_semicolon", "c}</", 1},
		{"tsx", TsxExternalScanner{}, "_automatic_semicolon", "c}</", 1},
	}
	for _, c := range cases {
		reg, ok := scanmode.Lookup(c.scanner)
		if !ok {
			t.Errorf("%s: registration not found", c.lang)
		}
		payload := c.scanner.Create()
		if reg.Payload != reflect.TypeOf(payload) {
			t.Errorf("%s: registered payload type %v, Create returns %T", c.lang, reg.Payload, payload)
		}
		c.scanner.Destroy(payload)
		for layers := 0; layers <= 2; layers++ {
			core, lang := wrappedCoreScanner(t, c.lang, layers)
			valid := make([]bool, len(lang.ExternalSymbols))
			valid[externalIndex(t, lang, c.external)] = true
			var out ccore.ExtScan
			if !core.Scan([]byte(c.src), c.pos, 0, uint32(c.pos), nil, valid, make([]byte, 1024), &out) {
				t.Errorf("%s, %d layers: the core declined an input that C accepts", c.lang, layers)
			}
		}
	}
	// python: the saved state has C's layout.
	reg, ok := scanmode.Lookup(PythonExternalScanner{})
	if !ok {
		t.Errorf("python: registration not found")
	}
	payload := PythonExternalScanner{}.Create()
	if reg.Payload != reflect.TypeOf(payload) {
		t.Errorf("python: registered payload type %v, Create returns %T", reg.Payload, payload)
	}
	PythonExternalScanner{}.Destroy(payload)
	for layers := 0; layers <= 2; layers++ {
		core, lang := wrappedCoreScanner(t, "python", layers)
		valid := make([]bool, len(lang.ExternalSymbols))
		valid[externalIndex(t, lang, "_indent")] = true
		var out ccore.ExtScan
		buf := make([]byte, 1024)
		if !core.Scan([]byte("\n    x"), 0, 0, 0, nil, valid, buf, &out) {
			t.Fatalf("python, %d layers: scan returned false", layers)
		}
		if got := string(buf[:out.StateLen]); got != string([]byte{0, 0, 4, 0}) {
			t.Errorf("python, %d layers: state %v, want C's {0 0 4 0}", layers, []byte(got))
		}
	}
}
