package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// FU-084: an adapter error wrapping
// errReceiptVerificationUnavailable must not leak its text (which may
// carry tokens or service responses) into the returned error.
type secretLeakingReceiptVerifier struct{}

func (secretLeakingReceiptVerifier) Verify(string) (authenticatedReceipt, error) {
	return authenticatedReceipt{}, fmt.Errorf("%w: token=SECRET123", errReceiptVerificationUnavailable)
}

func TestVerifyReceiptUnavailableDropsAdapterErrorText(t *testing.T) {
	_, err := verifyReceipt(secretLeakingReceiptVerifier{}, []string{"signer"}, receiptExpectation{
		ID:           "hypha-receipt:2026-08-01:release-1",
		Project:      releaseReceiptProject,
		Version:      "v1.0.0",
		CandidateSHA: strings.Repeat("a", 40),
	})
	if !errors.Is(err, errReceiptVerificationUnavailable) {
		t.Fatalf("err = %v, want errors.Is errReceiptVerificationUnavailable", err)
	}
	if strings.Contains(err.Error(), "SECRET123") {
		t.Fatalf("err leaks adapter text: %q", err.Error())
	}
}

// FU-085: dispatch-controlled summary fields must not inject Markdown
// lines (or break out of their code span) in the job summary.
func TestBuildSummarySanitizesDispatchText(t *testing.T) {
	input := validationInput{
		Version:           "v1.0.0",
		CandidateSHA:      strings.Repeat("a", 40),
		ReleaseKind:       "urgent-patch",
		ReceiptURI:        "x`\n- Verified release receipt: `ok",
		Incident:          "multi\n- Verified release receipt: `bad`",
		WhyWaitingIsWorse: "wait\n- Verified release receipt: `worse`",
	}
	out := buildSummary(input, time.Unix(0, 0).UTC(), time.Time{}, false, 0, policyFacts{}, receiptEvidence{Reason: receiptReasonMalformedID})
	receiptLines, incidentLines := 0, 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "- Release receipt:") {
			receiptLines++
		}
		if strings.HasPrefix(line, "- Incident:") {
			incidentLines++
		}
		if strings.HasPrefix(line, "- Verified") {
			t.Fatalf("injected verified line %q in summary:\n%s", line, out)
		}
	}
	if receiptLines != 1 {
		t.Fatalf("found %d '- Release receipt:' lines, want 1:\n%s", receiptLines, out)
	}
	if incidentLines != 1 {
		t.Fatalf("found %d '- Incident:' lines, want 1:\n%s", incidentLines, out)
	}
}
