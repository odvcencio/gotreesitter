package main

import (
	"strings"
	"testing"
	"time"
)

// RF-2063a item 3: incident and delay-rationale text must not render
// as Markdown links, images or HTML in the job summary. Rendering it
// inside a code span (summaryField strips backticks, so the text
// cannot break out) makes "[x](http://e)" and "<img>" inert.
func TestBuildSummaryRendersIncidentAndDelayAsCodeSpans(t *testing.T) {
	input := validationInput{
		Version:           "v1.0.0",
		CandidateSHA:      strings.Repeat("a", 40),
		ReleaseKind:       "urgent-patch",
		ReceiptURI:        "hypha-receipt:2026-08-01:release-1",
		Incident:          "[x](http://e) <img src=x onerror=alert(1)>",
		WhyWaitingIsWorse: "![img](http://e) <b>hi</b>",
	}
	out := buildSummary(input, time.Unix(0, 0).UTC(), time.Time{}, false, 0, policyFacts{}, receiptEvidence{Reason: receiptReasonMalformedID})
	if !strings.Contains(out, "- Incident: `[x](http://e) <img src=x onerror=alert(1)>`\n") {
		t.Fatalf("incident line is not a code span:\n%s", out)
	}
	if !strings.Contains(out, "- Delay rationale: `![img](http://e) <b>hi</b>`\n") {
		t.Fatalf("delay rationale line is not a code span:\n%s", out)
	}
	if strings.Contains(out, "- Incident: [x](") || strings.Contains(out, "- Delay rationale: ![") {
		t.Fatalf("markdown link/image rendered outside a code span:\n%s", out)
	}
}

func TestBuildSummaryRendersEmptyIncidentAsMissing(t *testing.T) {
	input := validationInput{
		Version:           "v1.0.0",
		CandidateSHA:      strings.Repeat("a", 40),
		ReleaseKind:       "urgent-patch",
		ReceiptURI:        "hypha-receipt:2026-08-01:release-1",
		Incident:          "",
		WhyWaitingIsWorse: "",
	}
	out := buildSummary(input, time.Unix(0, 0).UTC(), time.Time{}, false, 0, policyFacts{}, receiptEvidence{Reason: receiptReasonMalformedID})
	if !strings.Contains(out, "- Incident: `missing`\n") {
		t.Fatalf("empty incident line does not render as `missing`:\n%s", out)
	}
	if !strings.Contains(out, "- Delay rationale: `missing`\n") {
		t.Fatalf("empty delay rationale line does not render as `missing`:\n%s", out)
	}
	if strings.Contains(out, "- Incident: ``") {
		t.Fatalf("empty incident rendered as two backticks:\n%s", out)
	}
}
