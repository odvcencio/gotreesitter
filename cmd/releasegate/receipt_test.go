package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// stubReceiptVerifier is a deterministic test verifier. It records every
// expectation it is asked to verify and, like a real verifier, only
// succeeds when the authenticated receipt it resolved is bound to the
// expectation and its signature checks out.
type stubReceiptVerifier struct {
	got []receiptExpectation

	// receipt is the bound content of the resolved signed receipt.
	receipt receiptExpectation
	// signer is the authenticated signer identity, checked against
	// authorizedSigner when set.
	signer           string
	authorizedSigner string
	// err, when set, is returned before any binding check (absent
	// receipt, invalid signature, unauthorized signer, ...).
	err error
	// unavailable reports a verification-service failure.
	unavailable bool
}

func (v *stubReceiptVerifier) Verify(expectation receiptExpectation) error {
	v.got = append(v.got, expectation)
	if v.unavailable {
		return fmt.Errorf("%w: stub verification service unavailable", errReceiptVerificationUnavailable)
	}
	if v.err != nil {
		return v.err
	}
	if v.authorizedSigner != "" && v.signer != v.authorizedSigner {
		return fmt.Errorf("unauthorized signer %q", v.signer)
	}
	if expectation.ID != v.receipt.ID {
		return fmt.Errorf("receipt ID mismatch: got %q, want %q", expectation.ID, v.receipt.ID)
	}
	if expectation.Project != v.receipt.Project {
		return fmt.Errorf("receipt project mismatch: got %q, want %q", expectation.Project, v.receipt.Project)
	}
	if expectation.Version != v.receipt.Version {
		return fmt.Errorf("receipt version mismatch: got %q, want %q", expectation.Version, v.receipt.Version)
	}
	if expectation.CandidateSHA != v.receipt.CandidateSHA {
		return fmt.Errorf("receipt candidate mismatch: got %q, want %q", expectation.CandidateSHA, v.receipt.CandidateSHA)
	}
	return nil
}

// acceptingReceiptVerifier stands in for a correctly signed receipt bound
// to whatever candidate a test submits, so unrelated fact tests do not
// depend on receipt binding.
type acceptingReceiptVerifier struct{}

func (acceptingReceiptVerifier) Verify(receiptExpectation) error { return nil }

func TestReceiptIDFormat(t *testing.T) {
	tests := []struct {
		name    string
		receipt string
		want    bool
	}{
		{name: "signed spore receipt", receipt: "hypha-receipt:2026-08-01:v048-release", want: true},
		{name: "well-formed absent receipt", receipt: "hypha-receipt:2026-08-01:absent-release", want: true},
		{name: "legacy Hyphae URI", receipt: "hypha://m31labs/gotreesitter/release/v0.48.0", want: false},
		{name: "invalid receipt date", receipt: "hypha-receipt:2026-02-30:v048-release", want: false},
		{name: "missing short ID", receipt: "hypha-receipt:2026-08-01:", want: false},
		{name: "non-spore receipt", receipt: "hypha-receipt:graft:2026-08-01:7f3a", want: false},
		{name: "empty", receipt: "", want: false},
		{name: "uppercase short ID", receipt: "hypha-receipt:2026-08-01:V048-Release", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := validReceiptIDFormat(test.receipt); got != test.want {
				t.Fatalf("validReceiptIDFormat(%q) = %t, want %t", test.receipt, got, test.want)
			}
		})
	}
}

func expectedPlannedExpectation() receiptExpectation {
	return receiptExpectation{
		ID:           "hypha-receipt:2026-08-01:v048-release",
		Project:      releaseReceiptProject,
		Version:      "v0.48.0",
		CandidateSHA: strings.Repeat("a", 40),
	}
}

func TestReceiptFactRequiresVerifiedCandidate(t *testing.T) {
	bound := func() *stubReceiptVerifier {
		return &stubReceiptVerifier{
			receipt:          expectedPlannedExpectation(),
			signer:           "identity://m31labs/odvcencio",
			authorizedSigner: "identity://m31labs/odvcencio",
		}
	}

	t.Run("valid bound and authorized receipt", func(t *testing.T) {
		input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
		// The verifier must receive the normalized (trimmed) ID.
		input.ReceiptURI = "  " + expectedPlannedExpectation().ID + "  "
		verifier := bound()
		result, err := collectReleaseEvidenceWithVerifier(input, verifier)
		if err != nil {
			t.Fatalf("collect release evidence: %v", err)
		}
		if !result.PolicyFacts.Evidence.ReceiptValid {
			t.Fatal("verified bound receipt produced receipt_valid=false")
		}
		if len(verifier.got) != 1 {
			t.Fatalf("verifier called %d times, want 1", len(verifier.got))
		}
		if got := verifier.got[0]; got != expectedPlannedExpectation() {
			t.Fatalf("verifier expectation = %+v, want %+v", got, expectedPlannedExpectation())
		}
		wantEvidence := receiptEvidence{
			ID:           expectedPlannedExpectation().ID,
			Project:      releaseReceiptProject,
			Version:      "v0.48.0",
			CandidateSHA: strings.Repeat("a", 40),
			Valid:        true,
		}
		if result.Receipt != wantEvidence {
			t.Fatalf("receipt evidence = %+v, want %+v", result.Receipt, wantEvidence)
		}
		if !strings.Contains(result.Summary, "Verified release receipt: `"+expectedPlannedExpectation().ID+"`") {
			t.Fatalf("summary does not record the verified receipt:\n%s", result.Summary)
		}
	})

	denied := []struct {
		name    string
		receipt string
		mutate  func(*stubReceiptVerifier)
	}{
		{
			name:    "valid-looking absent ID",
			receipt: "hypha-receipt:2026-08-01:absent-release",
			mutate: func(v *stubReceiptVerifier) {
				v.err = errors.New("receipt not found")
			},
		},
		{
			name: "invalid signature",
			mutate: func(v *stubReceiptVerifier) {
				v.err = errors.New("invalid signature")
			},
		},
		{
			name: "unauthorized signer",
			mutate: func(v *stubReceiptVerifier) {
				v.signer = "identity://example/attacker"
			},
		},
		{
			name: "wrong project",
			mutate: func(v *stubReceiptVerifier) {
				v.receipt.Project = "hypha://example/other-project"
			},
		},
		{
			name: "wrong version",
			mutate: func(v *stubReceiptVerifier) {
				v.receipt.Version = "v0.47.0"
			},
		},
		{
			name: "wrong candidate SHA",
			mutate: func(v *stubReceiptVerifier) {
				v.receipt.CandidateSHA = strings.Repeat("b", 40)
			},
		},
	}
	for _, test := range denied {
		t.Run(test.name, func(t *testing.T) {
			input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
			if test.receipt != "" {
				input.ReceiptURI = test.receipt
			}
			verifier := bound()
			test.mutate(verifier)
			result, err := collectReleaseEvidenceWithVerifier(input, verifier)
			if err != nil {
				t.Fatalf("collect release evidence: %v", err)
			}
			if result.PolicyFacts.Evidence.ReceiptValid {
				t.Fatalf("%s produced receipt_valid=true", test.name)
			}
			if result.Receipt.Valid {
				t.Fatalf("%s produced valid receipt evidence: %+v", test.name, result.Receipt)
			}
		})
	}

	t.Run("invalid calendar date", func(t *testing.T) {
		input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
		input.ReceiptURI = "hypha-receipt:2026-02-30:v048-release"
		verifier := bound()
		result, err := collectReleaseEvidenceWithVerifier(input, verifier)
		if err != nil {
			t.Fatalf("collect release evidence: %v", err)
		}
		if result.PolicyFacts.Evidence.ReceiptValid {
			t.Fatal("invalid calendar date produced receipt_valid=true")
		}
		if len(verifier.got) != 0 {
			t.Fatalf("verifier called %d times for a malformed ID, want 0", len(verifier.got))
		}
	})
}

func TestReceiptVerifierFailsClosed(t *testing.T) {
	now := time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC)

	t.Run("missing verifier", func(t *testing.T) {
		input := plannedInput(t, now)
		if _, err := collectReleaseEvidenceWithVerifier(input, nil); err == nil {
			t.Fatal("missing verifier produced no collector error")
		} else if !errors.Is(err, errReceiptVerificationUnavailable) {
			t.Fatalf("missing verifier error = %v, want unavailable", err)
		}
	})

	t.Run("verification unavailable", func(t *testing.T) {
		input := plannedInput(t, now)
		verifier := &stubReceiptVerifier{unavailable: true}
		if _, err := collectReleaseEvidenceWithVerifier(input, verifier); err == nil {
			t.Fatal("unavailable verification produced no collector error")
		} else if !errors.Is(err, errReceiptVerificationUnavailable) {
			t.Fatalf("unavailable verification error = %v, want unavailable", err)
		}
	})

	t.Run("production entry point without trusted configuration", func(t *testing.T) {
		input := plannedInput(t, now)
		if _, err := collectReleaseEvidence(input); err == nil {
			t.Fatal("production collection succeeded without a trusted receipt verifier")
		} else if !errors.Is(err, errReceiptVerificationUnavailable) {
			t.Fatalf("production collection error = %v, want unavailable", err)
		}
	})

	t.Run("receipt changed between verify and publish", func(t *testing.T) {
		input := plannedInput(t, now)
		verifyStage := &stubReceiptVerifier{receipt: expectedPlannedExpectation()}
		first, err := collectReleaseEvidenceWithVerifier(input, verifyStage)
		if err != nil {
			t.Fatalf("verify stage: %v", err)
		}
		if !first.PolicyFacts.Evidence.ReceiptValid {
			t.Fatal("verify stage produced receipt_valid=false for a bound receipt")
		}

		// Publication re-runs the collector; a receipt whose authenticated
		// binding no longer matches this candidate must be denied there.
		publishStage := &stubReceiptVerifier{receipt: expectedPlannedExpectation()}
		publishStage.receipt.CandidateSHA = strings.Repeat("b", 40)
		second, err := collectReleaseEvidenceWithVerifier(input, publishStage)
		if err != nil {
			t.Fatalf("publish stage: %v", err)
		}
		if second.PolicyFacts.Evidence.ReceiptValid {
			t.Fatal("publish stage accepted a changed receipt")
		}
	})
}
