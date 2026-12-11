package corpuscheck

import (
	"strings"
	"testing"
)

func TestRunCaseRecovered_PanicIncludesStack(t *testing.T) {
	// A nil languageParser makes lp.parse panic, which runCaseRecovered
	// must record with its stack rather than only the panic value.
	var lp *languageParser
	tc := TestCase{Name: "boom", Line: 1, Input: []byte("x"), Expected: "(root)"}
	out := runCaseRecovered(lp, "f.txt", tc)
	if out.kind != caseFail || out.result.Reason != "panic" {
		t.Fatalf("outcome = %+v, want a panic failure", out)
	}
	if !strings.Contains(out.result.Detail, "goroutine") && !strings.Contains(out.result.Detail, "runCaseRecovered") {
		t.Fatalf("Detail = %q, want a stack trace mentioning goroutine/runCaseRecovered", out.result.Detail)
	}
	if !strings.Contains(out.result.Detail, "nil") && !strings.Contains(out.result.Detail, "panic") && !strings.Contains(out.result.Detail, "runtime error") {
		t.Fatalf("Detail = %q, want the panic value", out.result.Detail)
	}
}
