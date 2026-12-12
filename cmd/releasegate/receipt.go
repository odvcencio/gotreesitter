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

// Receipt rejection reason codes recorded in receipt evidence and the
// summary. These are defined by releasegate, never copied from an
// adapter's error text, which may carry URLs, tokens or service responses
// that must not reach the public release artifacts.
const (
	receiptReasonMalformedID        = "malformed-id"
	receiptReasonNotFound           = "not-found"
	receiptReasonInvalidSignature   = "invalid-signature"
	receiptReasonUnauthorizedSigner = "unauthorized-signer"
	receiptReasonIDMismatch         = "id-mismatch"
	receiptReasonProjectMismatch    = "project-mismatch"
	receiptReasonVersionMismatch    = "version-mismatch"
	receiptReasonCandidateMismatch  = "candidate-mismatch"
	receiptReasonVerificationFailed = "verification-failed"
)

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

// authenticatedReceipt holds the cryptographically authenticated fields of
// a resolved release receipt: its immutable identifier, its signer, the
// project, the exact release version, and the full candidate SHA. A
// receiptVerifier returns these fields; binding them to the expected
// release is releasegate's own check in verifyReceipt.
type authenticatedReceipt struct {
	ID           string
	Signer       string
	Project      string
	Version      string
	CandidateSHA string
}

// receiptVerifier resolves and authenticates a release receipt by ID. It
// receives only the receipt ID, never the expectation, so it cannot hand
// the expected values back as if they were the receipt's. An adapter must
// verify the receipt against the supported Hyphae receipt mechanism and
// return its authenticated fields; it must not trust an adjacent unsigned
// metadata file. Returning an error that wraps
// errReceiptVerificationUnavailable stops fact collection. Returning an
// error wrapping errReceiptNotFound or errReceiptInvalidSignature records
// that reason code; any other error records verification-failed. Returned
// fields are ignored whenever the error is not nil.
type receiptVerifier interface {
	Verify(id string) (authenticatedReceipt, error)
}

// errReceiptVerificationUnavailable marks receipt-verification failures
// (unavailable service, unreadable evidence, or missing verifier
// configuration) that must stop fact collection with an error instead of
// producing policy facts.
var errReceiptVerificationUnavailable = errors.New("receipt verification unavailable")

// errReceiptNotFound marks a receipt ID that resolves to no receipt.
var errReceiptNotFound = errors.New("receipt not found")

// errReceiptInvalidSignature marks a receipt whose signature does not
// verify.
var errReceiptInvalidSignature = errors.New("receipt invalid signature")

// unavailableReceiptVerifier fails closed when no trusted receipt
// verifier is configured.
type unavailableReceiptVerifier struct {
	reason string
}

func (v unavailableReceiptVerifier) Verify(string) (authenticatedReceipt, error) {
	reason := strings.TrimSpace(v.reason)
	if reason == "" {
		reason = "trusted receipt verifier is not configured"
	}
	return authenticatedReceipt{}, fmt.Errorf("%w: %s", errReceiptVerificationUnavailable, reason)
}

// productionAuthorizedReceiptSigners returns the trusted receipt signers
// configured in releasegate code. The list lives here, in reviewed
// checked-in code, never in a dispatch input or a workflow environment
// variable. No supported Hyphae receipt-export mechanism or trusted
// signer configuration is established in this repository yet, so the list
// is empty; verifyReceipt treats an empty list as unavailable and stops
// collection.
func productionAuthorizedReceiptSigners() []string {
	return nil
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

// receiptVerificationResult is the outcome of verifyReceipt. Reason is a
// releasegate-defined code (see the receiptReason* constants) and is set
// exactly when Valid is false for a receipt that reached a decision;
// Authenticated is populated only when Valid is true.
type receiptVerificationResult struct {
	Valid         bool
	Reason        string
	Authenticated authenticatedReceipt
}

// verifyReceipt checks format first (the verifier is not called for a
// malformed ID), then requires successful authentication by the verifier
// and binds the authenticated fields to the expectation here in
// releasegate: the receipt ID, an authorized signer from
// authorizedSigners, the project, the exact version, and the full
// candidate SHA. An empty authorizedSigners list is a missing
// configuration and stops collection with
// errReceiptVerificationUnavailable; it never accepts every signer. A
// rejected receipt yields Valid=false with a reason code and no error; an
// unavailable or unconfigured verifier yields an error.
func verifyReceipt(verifier receiptVerifier, authorizedSigners []string, expectation receiptExpectation) (receiptVerificationResult, error) {
	if !validReceiptIDFormat(expectation.ID) {
		return receiptVerificationResult{Valid: false, Reason: receiptReasonMalformedID}, nil
	}
	if verifier == nil {
		return receiptVerificationResult{}, fmt.Errorf("%w: no receipt verifier configured", errReceiptVerificationUnavailable)
	}
	if len(authorizedSigners) == 0 {
		return receiptVerificationResult{}, fmt.Errorf("%w: no authorized receipt signer configured", errReceiptVerificationUnavailable)
	}
	authenticated, err := verifier.Verify(expectation.ID)
	if err != nil {
		if errors.Is(err, errReceiptVerificationUnavailable) {
			// Drop the adapter's error text: it may carry service
			// responses or credentials that must not reach logs.
			return receiptVerificationResult{}, fmt.Errorf("%w: receipt verification service unavailable", errReceiptVerificationUnavailable)
		}
		reason := receiptReasonVerificationFailed
		switch {
		case errors.Is(err, errReceiptNotFound):
			reason = receiptReasonNotFound
		case errors.Is(err, errReceiptInvalidSignature):
			reason = receiptReasonInvalidSignature
		}
		return receiptVerificationResult{Valid: false, Reason: reason}, nil
	}
	if authenticated.ID != expectation.ID {
		return receiptVerificationResult{Valid: false, Reason: receiptReasonIDMismatch}, nil
	}
	if authenticated.Signer == "" || !containsString(authorizedSigners, authenticated.Signer) {
		return receiptVerificationResult{Valid: false, Reason: receiptReasonUnauthorizedSigner}, nil
	}
	if authenticated.Project != expectation.Project {
		return receiptVerificationResult{Valid: false, Reason: receiptReasonProjectMismatch}, nil
	}
	if authenticated.Version != expectation.Version {
		return receiptVerificationResult{Valid: false, Reason: receiptReasonVersionMismatch}, nil
	}
	if authenticated.CandidateSHA != expectation.CandidateSHA {
		return receiptVerificationResult{Valid: false, Reason: receiptReasonCandidateMismatch}, nil
	}
	return receiptVerificationResult{Valid: true, Authenticated: authenticated}, nil
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// receiptEvidence records the expected (dispatched) receipt binding, the
// verified signer when the receipt verified, its validity, and the
// releasegate-defined rejection reason code when it did not. The
// expected_* fields name the dispatch values that were required, not the
// receipt's own fields; only Signer comes from the authenticated receipt
// and is recorded only on a verified receipt. It carries no secret
// material and no adapter error text.
type receiptEvidence struct {
	ExpectedID           string `json:"expected_id"`
	ExpectedProject      string `json:"expected_project"`
	ExpectedVersion      string `json:"expected_version"`
	ExpectedCandidateSHA string `json:"expected_candidate_sha"`
	Signer               string `json:"signer,omitempty"`
	Valid                bool   `json:"valid"`
	Reason               string `json:"reason,omitempty"`
}
