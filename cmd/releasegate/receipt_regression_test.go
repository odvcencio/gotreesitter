package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// recordingReceiptSource is a plain data source for regression tests: it
// returns canned authenticated fields (or a canned error) and performs no
// comparisons of its own. Any binding check must therefore happen in
// releasegate.
type recordingReceiptSource struct {
	got     []string
	receipt authenticatedReceipt
	err     error
}

func (v *recordingReceiptSource) Verify(id string) (authenticatedReceipt, error) {
	v.got = append(v.got, id)
	if v.err != nil {
		return authenticatedReceipt{}, v.err
	}
	return v.receipt, nil
}

const regressionSigner = "identity://m31labs/odvcencio"

func regressionBoundSource() *recordingReceiptSource {
	return &recordingReceiptSource{receipt: authenticatedReceipt{
		ID:           "hypha-receipt:2026-08-01:v048-release",
		Signer:       regressionSigner,
		Project:      releaseReceiptProject,
		Version:      "v0.48.0",
		CandidateSHA: strings.Repeat("a", 40),
	}}
}

func TestReceiptBindingCheckedByReleasegate(t *testing.T) {
	now := time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		mutate     func(*recordingReceiptSource)
		wantReason string
	}{
		{
			name: "wrong candidate SHA",
			mutate: func(v *recordingReceiptSource) {
				v.receipt.CandidateSHA = strings.Repeat("b", 40)
			},
			wantReason: "candidate-mismatch",
		},
		{
			name: "wrong project",
			mutate: func(v *recordingReceiptSource) {
				v.receipt.Project = "hypha://example/other-project"
			},
			wantReason: "project-mismatch",
		},
		{
			name: "wrong version",
			mutate: func(v *recordingReceiptSource) {
				v.receipt.Version = "v0.47.0"
			},
			wantReason: "version-mismatch",
		},
		{
			name: "wrong ID",
			mutate: func(v *recordingReceiptSource) {
				v.receipt.ID = "hypha-receipt:2026-08-01:other-release"
			},
			wantReason: "id-mismatch",
		},
		{
			name: "unauthorized signer",
			mutate: func(v *recordingReceiptSource) {
				v.receipt.Signer = "identity://example/attacker"
			},
			wantReason: "unauthorized-signer",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := plannedInput(t, now)
			source := regressionBoundSource()
			test.mutate(source)
			result, err := collectReleaseEvidenceWithVerifier(input, source, []string{regressionSigner})
			if err != nil {
				t.Fatalf("collect release evidence: %v", err)
			}
			if result.PolicyFacts.Evidence.ReceiptValid {
				t.Fatalf("%s produced receipt_valid=true", test.name)
			}
			if result.Receipt.Reason != test.wantReason {
				t.Fatalf("receipt reason = %q, want %q", result.Receipt.Reason, test.wantReason)
			}
			if len(source.got) != 1 || source.got[0] != expectedPlannedExpectation().ID {
				t.Fatalf("verifier IDs = %v, want [%s]", source.got, expectedPlannedExpectation().ID)
			}
		})
	}

	t.Run("valid bound receipt", func(t *testing.T) {
		input := plannedInput(t, now)
		source := regressionBoundSource()
		result, err := collectReleaseEvidenceWithVerifier(input, source, []string{regressionSigner})
		if err != nil {
			t.Fatalf("collect release evidence: %v", err)
		}
		if !result.PolicyFacts.Evidence.ReceiptValid {
			t.Fatal("valid bound receipt produced receipt_valid=false")
		}
		if result.Receipt.Reason != "" {
			t.Fatalf("valid receipt reason = %q, want empty", result.Receipt.Reason)
		}
	})

	t.Run("empty signer list stops collection", func(t *testing.T) {
		input := plannedInput(t, now)
		source := regressionBoundSource()
		if _, err := collectReleaseEvidenceWithVerifier(input, source, nil); err == nil {
			t.Fatal("empty signer list produced no collector error")
		} else if !errors.Is(err, errReceiptVerificationUnavailable) {
			t.Fatalf("empty signer list error = %v, want unavailable", err)
		}
	})
}

func TestReceiptRejectionReasonRecorded(t *testing.T) {
	now := time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC)

	t.Run("wrong candidate SHA reason in summary and receipt json", func(t *testing.T) {
		input := plannedInput(t, now)
		source := regressionBoundSource()
		source.receipt.CandidateSHA = strings.Repeat("b", 40)
		result, err := collectReleaseEvidenceWithVerifier(input, source, []string{regressionSigner})
		if err != nil {
			t.Fatalf("collect release evidence: %v", err)
		}
		if result.Receipt.Reason != "candidate-mismatch" {
			t.Fatalf("receipt reason = %q, want candidate-mismatch", result.Receipt.Reason)
		}
		if !strings.Contains(result.Summary, "candidate-mismatch") {
			t.Fatalf("summary does not contain rejection reason:\n%s", result.Summary)
		}
		directory := t.TempDir()
		if err := writeResult(directory, result); err != nil {
			t.Fatalf("write result: %v", err)
		}
		content, err := os.ReadFile(filepath.Join(directory, "receipt.json"))
		if err != nil {
			t.Fatal(err)
		}
		text := string(content)
		if strings.Contains(text, `"candidate_sha"`) {
			t.Fatalf("receipt.json presents dispatched SHA as receipt candidate:\n%s", text)
		}
		if !strings.Contains(text, `"expected_candidate_sha": "`+strings.Repeat("a", 40)+`"`) {
			t.Fatalf("receipt.json does not record expected candidate:\n%s", text)
		}
		if !strings.Contains(text, `"reason": "candidate-mismatch"`) {
			t.Fatalf("receipt.json does not record reason:\n%s", text)
		}
	})

	t.Run("malformed ID reason and verifier not called", func(t *testing.T) {
		input := plannedInput(t, now)
		input.ReceiptURI = "hypha-receipt:2026-02-30:v048-release"
		source := regressionBoundSource()
		result, err := collectReleaseEvidenceWithVerifier(input, source, []string{regressionSigner})
		if err != nil {
			t.Fatalf("collect release evidence: %v", err)
		}
		if result.Receipt.Reason != "malformed-id" {
			t.Fatalf("receipt reason = %q, want malformed-id", result.Receipt.Reason)
		}
		if len(source.got) != 0 {
			t.Fatalf("verifier called %d times for malformed ID, want 0", len(source.got))
		}
		if !strings.Contains(result.Summary, "malformed-id") {
			t.Fatalf("summary does not contain rejection reason:\n%s", result.Summary)
		}
	})

	t.Run("adapter error text is not recorded", func(t *testing.T) {
		input := plannedInput(t, now)
		source := regressionBoundSource()
		source.err = fmt.Errorf("%w: token=fake-secret-12345", errReceiptInvalidSignature)
		result, err := collectReleaseEvidenceWithVerifier(input, source, []string{regressionSigner})
		if err != nil {
			t.Fatalf("collect release evidence: %v", err)
		}
		if result.Receipt.Reason != "invalid-signature" {
			t.Fatalf("receipt reason = %q, want invalid-signature", result.Receipt.Reason)
		}
		directory := t.TempDir()
		if err := writeResult(directory, result); err != nil {
			t.Fatalf("write result: %v", err)
		}
		for _, name := range []string{"receipt.json", "summary.md"} {
			content, err := os.ReadFile(filepath.Join(directory, name))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(content), "fake-secret-12345") {
				t.Fatalf("%s contains adapter error text:\n%s", name, content)
			}
		}
		if strings.Contains(result.Summary, "fake-secret-12345") {
			t.Fatalf("summary contains adapter error text:\n%s", result.Summary)
		}
	})
}
