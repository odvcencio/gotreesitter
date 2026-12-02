package gotreesitter

import (
	"testing"
)

func TestActiveParseStopCheckReusesBoundMethod(t *testing.T) {
	parser := &Parser{parseBudgetDepth: 1}
	check := parser.activeParseStopCheck()
	if check == nil {
		t.Fatal("active parse stop check is nil")
	}

	parser.parseStoppedReason = ParseStopTimeout
	if got := check(); got != ParseStopTimeout {
		t.Fatalf("cached stop check returned %q, want %q", got, ParseStopTimeout)
	}

	allocs := testing.AllocsPerRun(100, func() {
		if parser.activeParseStopCheck() == nil {
			t.Fatal("cached active parse stop check is nil")
		}
	})
	if allocs != 0 {
		t.Fatalf("cached active parse stop check allocated %.2f objects per call", allocs)
	}
}

func TestActiveParseStopCheckSkipsUnbudgetedParser(t *testing.T) {
	parser := &Parser{}
	if check := parser.activeParseStopCheck(); check != nil {
		t.Fatal("unbudgeted active parse stop check is not nil")
	}

	var cancelled uint32
	parser.cancellationFlag = &cancelled
	if check := parser.activeParseStopCheck(); check == nil {
		t.Fatal("cancellable active parse stop check is nil")
	}
}

func TestParseStopReasonNowChecksCancellationBetweenBudgets(t *testing.T) {
	var cancelled uint32 = 1
	parser := &Parser{cancellationFlag: &cancelled}
	if got := parser.parseStopReasonNow(); got != ParseStopCancelled {
		t.Fatalf("parse stop reason = %q, want %q", got, ParseStopCancelled)
	}
}

func TestNewParserBindsActiveParseStopCheck(t *testing.T) {
	parser := NewParser(nil)
	if parser.activeParseStopCheckFn == nil {
		t.Fatal("new parser did not bind its active parse stop check")
	}
}
