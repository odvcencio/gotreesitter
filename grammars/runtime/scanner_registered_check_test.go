//go:build !grammar_subset

package grammarruntime

import (
	"reflect"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// checkRegisteredScanner checks one scanner registered with internal/scanmode:
// the registration exists, the registered payload type matches Create, and the
// core binds the language through the real registration behind zero, one, and
// two order adapters and runs a scan without panicking.
func checkRegisteredScanner(t *testing.T, lang string, scanner gotreesitter.ExternalScanner) {
	t.Helper()
	reg, ok := scanmode.Lookup(scanner)
	if !ok {
		t.Fatalf("%s: registration not found", lang)
	}
	payload := scanner.Create()
	if reg.Payload != reflect.TypeOf(payload) {
		t.Errorf("%s: registered payload type %v, Create returns %T", lang, reg.Payload, payload)
	}
	scanner.Destroy(payload)
	for layers := 0; layers <= 2; layers++ {
		core, l := wrappedCoreScanner(t, lang, layers)
		valid := make([]bool, len(l.ExternalSymbols))
		for i := range valid {
			valid[i] = true
		}
		var out ccore.ExtScan
		core.Scan([]byte("a b\n"), 0, 0, 0, nil, valid, make([]byte, 1024), &out) // must not panic
	}
}
