package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

const testAuthorizedSigner = "identity://m31labs/odvcencio"

func testAuthorizedSigners() []string {
	return []string{testAuthorizedSigner}
}

// stubReceiptVerifier is a plain data-source test verifier. It records
// every receipt ID it is asked to resolve and returns canned
// authenticated fields (or a canned error) with no comparisons of its
// own, so binding checks exercised through it are releasegate's.
type stubReceiptVerifier struct {
	got []string

	// receipt is the authenticated content returned on success.
	receipt authenticatedReceipt
	// err, when set, is returned instead of receipt.
	err error
	// unavailable reports a verification-service failure.
	unavailable bool
}

func (v *stubReceiptVerifier) Verify(id string) (authenticatedReceipt, error) {
	v.got = append(v.got, id)
	if v.unavailable {
		return authenticatedReceipt{}, fmt.Errorf("%w: stub verification service unavailable", errReceiptVerificationUnavailable)
	}
	if v.err != nil {
		return authenticatedReceipt{}, v.err
	}
	return v.receipt, nil
}

// acceptingReceiptVerifier stands in for a correctly signed receipt bound
// to whatever candidate a test submits, so unrelated fact tests do not
// depend on receipt binding.
type acceptingReceiptVerifier struct {
	receipt authenticatedReceipt
}

func (v acceptingReceiptVerifier) Verify(string) (authenticatedReceipt, error) {
	return v.receipt, nil
}

func acceptingVerifierFor(input validationInput) acceptingReceiptVerifier {
	return acceptingReceiptVerifier{receipt: authenticatedReceipt{
		ID:           strings.TrimSpace(input.ReceiptURI),
		Signer:       testAuthorizedSigner,
		Project:      releaseReceiptProject,
		Version:      input.Version,
		CandidateSHA: input.CandidateSHA,
	}}
}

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

func expectedAuthenticatedReceipt() authenticatedReceipt {
	return authenticatedReceipt{
		ID:           expectedPlannedExpectation().ID,
		Signer:       testAuthorizedSigner,
		Project:      releaseReceiptProject,
		Version:      "v0.48.0",
		CandidateSHA: strings.Repeat("a", 40),
	}
}

func TestReceiptFactRequiresVerifiedCandidate(t *testing.T) {
	bound := func() *stubReceiptVerifier {
		return &stubReceiptVerifier{receipt: expectedAuthenticatedReceipt()}
	}

	t.Run("valid bound and authorized receipt", func(t *testing.T) {
		input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
		// The verifier must receive the normalized (trimmed) ID.
		input.ReceiptURI = "  " + expectedPlannedExpectation().ID + "  "
		verifier := bound()
		result, err := collectReleaseEvidenceWithVerifier(input, verifier, testAuthorizedSigners())
		if err != nil {
			t.Fatalf("collect release evidence: %v", err)
		}
		if !result.PolicyFacts.Evidence.ReceiptValid {
			t.Fatal("verified bound receipt produced receipt_valid=false")
		}
		if len(verifier.got) != 1 || verifier.got[0] != expectedPlannedExpectation().ID {
			t.Fatalf("verifier IDs = %v, want [%s]", verifier.got, expectedPlannedExpectation().ID)
		}
		wantEvidence := receiptEvidence{
			ExpectedID:           expectedPlannedExpectation().ID,
			ExpectedProject:      releaseReceiptProject,
			ExpectedVersion:      "v0.48.0",
			ExpectedCandidateSHA: strings.Repeat("a", 40),
			Signer:               testAuthorizedSigner,
			Valid:                true,
		}
		if result.Receipt != wantEvidence {
			t.Fatalf("receipt evidence = %+v, want %+v", result.Receipt, wantEvidence)
		}
		if !strings.Contains(result.Summary, "Verified release receipt: `"+expectedPlannedExpectation().ID+"`") {
			t.Fatalf("summary does not record the verified receipt:\n%s", result.Summary)
		}
	})

	denied := []struct {
		name       string
		receipt    string
		wantReason string
		mutate     func(*stubReceiptVerifier)
	}{
		{
			name:       "valid-looking absent ID",
			receipt:    "hypha-receipt:2026-08-01:absent-release",
			wantReason: "not-found",
			mutate: func(v *stubReceiptVerifier) {
				v.err = fmt.Errorf("%w: stub absent receipt", errReceiptNotFound)
			},
		},
		{
			name:       "invalid signature",
			wantReason: "invalid-signature",
			mutate: func(v *stubReceiptVerifier) {
				v.err = fmt.Errorf("%w: stub bad signature", errReceiptInvalidSignature)
			},
		},
		{
			name:       "unauthorized signer",
			wantReason: "unauthorized-signer",
			mutate: func(v *stubReceiptVerifier) {
				v.receipt.Signer = "identity://example/attacker"
			},
		},
		{
			name:       "wrong ID",
			wantReason: "id-mismatch",
			mutate: func(v *stubReceiptVerifier) {
				v.receipt.ID = "hypha-receipt:2026-08-01:other-release"
			},
		},
		{
			name:       "wrong project",
			wantReason: "project-mismatch",
			mutate: func(v *stubReceiptVerifier) {
				v.receipt.Project = "hypha://example/other-project"
			},
		},
		{
			name:       "wrong version",
			wantReason: "version-mismatch",
			mutate: func(v *stubReceiptVerifier) {
				v.receipt.Version = "v0.47.0"
			},
		},
		{
			name:       "wrong candidate SHA",
			wantReason: "candidate-mismatch",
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
			result, err := collectReleaseEvidenceWithVerifier(input, verifier, testAuthorizedSigners())
			if err != nil {
				t.Fatalf("collect release evidence: %v", err)
			}
			if result.PolicyFacts.Evidence.ReceiptValid {
				t.Fatalf("%s produced receipt_valid=true", test.name)
			}
			if result.Receipt.Valid {
				t.Fatalf("%s produced valid receipt evidence: %+v", test.name, result.Receipt)
			}
			if result.Receipt.Reason != test.wantReason {
				t.Fatalf("%s receipt reason = %q, want %q", test.name, result.Receipt.Reason, test.wantReason)
			}
			if !strings.Contains(result.Summary, test.wantReason) {
				t.Fatalf("%s summary does not contain reason %q:\n%s", test.name, test.wantReason, result.Summary)
			}
			if result.Receipt.Signer != "" {
				t.Fatalf("%s recorded signer %q for an unverified receipt", test.name, result.Receipt.Signer)
			}
		})
	}

	t.Run("invalid calendar date", func(t *testing.T) {
		input := plannedInput(t, time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC))
		input.ReceiptURI = "hypha-receipt:2026-02-30:v048-release"
		verifier := bound()
		result, err := collectReleaseEvidenceWithVerifier(input, verifier, testAuthorizedSigners())
		if err != nil {
			t.Fatalf("collect release evidence: %v", err)
		}
		if result.PolicyFacts.Evidence.ReceiptValid {
			t.Fatal("invalid calendar date produced receipt_valid=true")
		}
		if len(verifier.got) != 0 {
			t.Fatalf("verifier called %d times for a malformed ID, want 0", len(verifier.got))
		}
		if result.Receipt.Reason != "malformed-id" {
			t.Fatalf("receipt reason = %q, want malformed-id", result.Receipt.Reason)
		}
	})
}

func TestReceiptVerifierFailsClosed(t *testing.T) {
	now := time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC)

	t.Run("missing verifier", func(t *testing.T) {
		input := plannedInput(t, now)
		if _, err := collectReleaseEvidenceWithVerifier(input, nil, testAuthorizedSigners()); err == nil {
			t.Fatal("missing verifier produced no collector error")
		} else if !errors.Is(err, errReceiptVerificationUnavailable) {
			t.Fatalf("missing verifier error = %v, want unavailable", err)
		}
	})

	t.Run("verification unavailable", func(t *testing.T) {
		input := plannedInput(t, now)
		verifier := &stubReceiptVerifier{unavailable: true}
		if _, err := collectReleaseEvidenceWithVerifier(input, verifier, testAuthorizedSigners()); err == nil {
			t.Fatal("unavailable verification produced no collector error")
		} else if !errors.Is(err, errReceiptVerificationUnavailable) {
			t.Fatalf("unavailable verification error = %v, want unavailable", err)
		}
	})

	t.Run("empty authorized signer list", func(t *testing.T) {
		input := plannedInput(t, now)
		verifier := &stubReceiptVerifier{receipt: expectedAuthenticatedReceipt()}
		if _, err := collectReleaseEvidenceWithVerifier(input, verifier, nil); err == nil {
			t.Fatal("empty signer list produced no collector error")
		} else if !errors.Is(err, errReceiptVerificationUnavailable) {
			t.Fatalf("empty signer list error = %v, want unavailable", err)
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
		verifyStage := &stubReceiptVerifier{receipt: expectedAuthenticatedReceipt()}
		first, err := collectReleaseEvidenceWithVerifier(input, verifyStage, testAuthorizedSigners())
		if err != nil {
			t.Fatalf("verify stage: %v", err)
		}
		if !first.PolicyFacts.Evidence.ReceiptValid {
			t.Fatal("verify stage produced receipt_valid=false for a bound receipt")
		}

		// Publication re-runs the collector; a receipt whose authenticated
		// binding no longer matches this candidate must be denied there.
		publishStage := &stubReceiptVerifier{receipt: expectedAuthenticatedReceipt()}
		publishStage.receipt.CandidateSHA = strings.Repeat("b", 40)
		second, err := collectReleaseEvidenceWithVerifier(input, publishStage, testAuthorizedSigners())
		if err != nil {
			t.Fatalf("publish stage: %v", err)
		}
		if second.PolicyFacts.Evidence.ReceiptValid {
			t.Fatal("publish stage accepted a changed receipt")
		}
		if second.Receipt.Reason != "candidate-mismatch" {
			t.Fatalf("publish stage reason = %q, want candidate-mismatch", second.Receipt.Reason)
		}
	})
}
