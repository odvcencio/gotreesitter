package grammars

import "testing"

// TestNewScannerPayload: a payload that has not seen any text cannot have lost state. The core
// asks at the end of every parse, also when the text had no token of the scanner, and a wrong
// answer makes each edit of such a text a parse of all of it.
func TestNewScannerPayload(t *testing.T) {
	asked := 0
	for _, entry := range AllLanguages() {
		lang := entry.Language()
		if lang == nil || lang.ExternalScanner == nil {
			continue
		}
		payload := lang.ExternalScanner.Create()
		if p, ok := payload.(interface{ CheckpointIncomplete() bool }); ok {
			asked++
			if p.CheckpointIncomplete() {
				t.Errorf("%s: a new payload reports lost state", entry.Name)
			}
		}
		lang.ExternalScanner.Destroy(payload)
	}
	if asked < 40 {
		t.Errorf("%d scanners can report lost state, want at least 40", asked)
	}
}
