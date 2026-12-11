package main

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/cmd/scannercert/internal/scannercert"
)

// A report that is not transparent only because a parse stopped early with
// the recorder installed must not say the parse differs in 0 sources.
func TestUnreliableNamesStopMismatchSources_Scenario(t *testing.T) {
	report := &scannercert.Report{
		Verdict: scannercert.VerdictNotTransparent,
		Parses:  scannercert.ParseInfo{Sources: 3, StoppedEarly: 1, Transparent: true, Divergent: 1},
	}
	err := unreliable(report)
	if err == nil {
		t.Fatal("unreliable = nil, want an error for a not-transparent report")
	}
	if strings.Contains(err.Error(), " 0 of ") || !strings.Contains(err.Error(), "1 of 3") {
		t.Fatalf("err = %v, want it to name the 1 of 3 sources that changed", err)
	}
}
