package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// releaseReceiptProject is the Hyphae project identity a release receipt
// must be bound to before it can authorize a candidate.
const releaseReceiptProject = "hypha://m31labs/gotreesitter"

var receiptIDPattern = regexp.MustCompile(`^hypha-receipt:([0-9]{4}-[0-9]{2}-[0-9]{2}):([a-z0-9][a-z0-9-]*)$`)

// receiptExpectation is the release a receipt must be bound to: the
// immutable receipt identifier, the project, the exact release version,
// and the full candidate SHA.
type receiptExpectation struct {
	ID           string
	Project      string
	Version      string
	CandidateSHA string
}

// receiptVerifier authenticates a resolved release receipt against an
// expectation. A correct implementation must verify cryptographically
// authenticated fields (immutable identifier, authorized signer, project,
// exact version, and full candidate SHA) from the supported Hyphae
// receipt mechanism; it must not trust an adjacent unsigned metadata
// file. Returning an error that wraps
// errReceiptVerificationUnavailable stops fact collection; any other
// error (invalid signature, unauthorized signer, missing receipt, or a
// project/version/candidate mismatch) is a denied release fact.
type receiptVerifier interface {
	Verify(receiptExpectation) error
}

// errReceiptVerificationUnavailable marks receipt-verification failures
// (unavailable service, unreadable evidence, or missing verifier
// configuration) that must stop fact collection with an error instead of
// producing policy facts.
var errReceiptVerificationUnavailable = errors.New("receipt verification unavailable")

// unavailableReceiptVerifier fails closed when no trusted receipt
// verifier is configured.
type unavailableReceiptVerifier struct {
	reason string
}

func (v unavailableReceiptVerifier) Verify(receiptExpectation) error {
	reason := strings.TrimSpace(v.reason)
	if reason == "" {
		reason = "trusted receipt verifier is not configured"
	}
	return fmt.Errorf("%w: %s", errReceiptVerificationUnavailable, reason)
}

// productionReceiptVerifier returns the verifier used by the production
// collector entry point.
//
// No supported Hyphae receipt-export or verification mechanism and no
// trusted signer configuration are present in this repository or its
// workflows yet, so the production verifier fails closed: fact
// collection returns an error and publication is blocked instead of
// treating receipt-ID syntax as authentication. Establishing that
// mechanism from the project's actual deployment and returning an
// adapter for it here is the remaining production-integration step; it
// must not be replaced by a locally trusted boolean, a
// dispatch-controlled flag, or an unchecked JSON value.
func productionReceiptVerifier() receiptVerifier {
	return unavailableReceiptVerifier{
		reason: "no trusted Hyphae receipt verifier is configured; establish the supported verifier and trusted signer configuration before dispatching a release",
	}
}

// validReceiptIDFormat reports whether value has the
// hypha-receipt:YYYY-MM-DD:<short-id> shape with a real calendar date.
// It is input validation only; a well-formed ID is not proof that a
// signed receipt exists or is bound to this release.
func validReceiptIDFormat(value string) bool {
	match := receiptIDPattern.FindStringSubmatch(value)
	if match == nil {
		return false
	}
	_, err := time.Parse("2006-01-02", match[1])
	return err == nil
}

// verifyReceipt checks format first (the verifier is not called for a
// malformed ID), then requires successful authentication and binding by
// verifier. An invalid or mismatched receipt yields valid=false with no
// error; an unavailable or unconfigured verifier yields an error.
func verifyReceipt(verifier receiptVerifier, expectation receiptExpectation) (bool, error) {
	if !validReceiptIDFormat(expectation.ID) {
		return false, nil
	}
	if verifier == nil {
		return false, fmt.Errorf("%w: no receipt verifier configured", errReceiptVerificationUnavailable)
	}
	if err := verifier.Verify(expectation); err != nil {
		if errors.Is(err, errReceiptVerificationUnavailable) {
			return false, err
		}
		return false, nil
	}
	return true, nil
}

// receiptEvidence records the verified receipt identity and its binding
// in the release evidence artifact. It carries no secret material.
type receiptEvidence struct {
	ID           string `json:"id"`
	Project      string `json:"project"`
	Version      string `json:"version"`
	CandidateSHA string `json:"candidate_sha"`
	Valid        bool   `json:"valid"`
}
