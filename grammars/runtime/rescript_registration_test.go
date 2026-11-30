//go:build !grammar_subset

package grammarruntime

import "testing"

// TestRescriptScannerIsRegisteredAndBindsThroughTheCore: the port was compared with the pinned
// C scanner call by call (cgo_harness scandiff, mode on, directly and behind one and two order
// adapters); this test pins the registration that follows from it.
func TestRescriptScannerIsRegisteredAndBindsThroughTheCore(t *testing.T) {
	checkRegisteredScanner(t, "rescript", RescriptExternalScanner{}, true, func(payload any) bool { return payload.(*rescriptState).On() })
}
