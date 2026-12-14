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
	cases := []struct {
		name  string
		value string
	}{
		{"empty", ""},
		{"whitespace only", " \t\r\n "},
		{"backticks only", "```"},
		{"control characters only", "\x00\x01\x07\x1f\x7f"},
		{"backtick-space-backtick", "` `"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := validationInput{
				Version:           "v1.0.0",
				CandidateSHA:      strings.Repeat("a", 40),
				ReleaseKind:       "urgent-patch",
				ReceiptURI:        "hypha-receipt:2026-08-01:release-1",
				Incident:          tc.value,
				WhyWaitingIsWorse: tc.value,
			}
			out := buildSummary(input, time.Unix(0, 0).UTC(), time.Time{}, false, 0, policyFacts{}, receiptEvidence{Reason: receiptReasonMalformedID})
			if !strings.Contains(out, "- Incident: `missing`\n") {
				t.Fatalf("%s incident line does not render as `missing`:\n%s", tc.name, out)
			}
			if !strings.Contains(out, "- Delay rationale: `missing`\n") {
				t.Fatalf("%s delay rationale line does not render as `missing`:\n%s", tc.name, out)
			}
			if strings.Contains(out, "- Incident: ``") {
				t.Fatalf("%s incident rendered as two backticks:\n%s", tc.name, out)
			}
			if strings.Contains(out, "- Incident: ` `") {
				t.Fatalf("%s incident rendered as a one-space code span:\n%s", tc.name, out)
			}
		})
	}
}
