package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// releaseReceiptProject is the Hyphae project identity a release receipt
// must be bound to before it can authorize a candidate.
const releaseReceiptProject = "hypha://m31labs/gotreesitter"

// releaseReceiptSchema identifies the signed JSON receipt envelope verified
// by productionReceiptVerifier.
const releaseReceiptSchema = "gotreesitter-release-receipt/v1"

// evidenceReleaseReceiptBaseURL is the immutable public base URL on the
// repository's evidence release where signed release receipt JSON assets
// are published under receiptAssetFilename(id).
const evidenceReleaseReceiptBaseURL = "https://github.com/odvcencio/gotreesitter/releases/download/evidence"

// maxReceiptResponseBytes bounds receipt downloads so an unexpected asset
// cannot exhaust memory in releasegate.
const maxReceiptResponseBytes = 64 << 10

// productionAuthorizedSignerKeys pins the reviewed Hyphae Ed25519 public keys
// authorized to sign release receipts. This map lives exclusively in checked-in
// code and is never read from dispatch inputs or workflow environment variables.
var productionAuthorizedSignerKeys = map[string]string{
	"identity://m31labs/odvcencio": "ed25519:base64:l0tAqqqOqe8V5e1O6Ny1OPKxauA5qwj4r8L2FWXENQY=",
}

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

// signedReleaseReceipt is the wire JSON envelope stored as a GitHub evidence
// release asset and signed offline with a Hyphae Ed25519 identity key.
type signedReleaseReceipt struct {
	Schema       string `json:"schema"`
	ID           string `json:"id"`
	Signer       string `json:"signer"`
	Project      string `json:"project"`
	Version      string `json:"version"`
	CandidateSHA string `json:"candidate_sha"`
	IssuedAt     string `json:"issued_at"`
	KeyAlg       string `json:"key_alg"`
	Signature    string `json:"signature"`
}

// receiptVerifier resolves and authenticates a release receipt by ID. It
// receives only the receipt ID, never the expectation, so it cannot hand
// the expected values back as if they were the receipt's. An adapter must
// verify the receipt against the supported Hyphae receipt mechanism and
// return its authenticated fields; it must not trust an adjacent unsigned
// metadata file. Returning an error that wraps
// errReceiptVerificationUnavailable stops fact collection. Returning an
// error wrapping errReceiptNotFound, errReceiptInvalidSignature, or
// errReceiptUnauthorizedSigner records that reason code; any other error
// records verification-failed. Returned fields are ignored whenever the error
// is not nil.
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

// errReceiptInvalidSignature marks a receipt whose signature or envelope does
// not verify.
var errReceiptInvalidSignature = errors.New("receipt invalid signature")

// errReceiptUnauthorizedSigner marks a receipt signed by an identity not in
// the trusted signer key map.
var errReceiptUnauthorizedSigner = errors.New("receipt unauthorized signer")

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

// ed25519ReceiptVerifier downloads a signed receipt JSON asset by ID from a
// fixed base URL and verifies its Ed25519 signature against trustedKeys.
type ed25519ReceiptVerifier struct {
	baseURL     string
	client      *http.Client
	trustedKeys map[string]ed25519.PublicKey
}

func newEd25519ReceiptVerifier(baseURL string, client *http.Client, encodedKeys map[string]string) (*ed25519ReceiptVerifier, error) {
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmedBase == "" {
		return nil, errors.New("receipt verifier base URL is required")
	}
	if len(encodedKeys) == 0 {
		return nil, errors.New("at least one authorized signer key is required")
	}
	trusted := make(map[string]ed25519.PublicKey, len(encodedKeys))
	for signer, encoded := range encodedKeys {
		signer = strings.TrimSpace(signer)
		if signer == "" {
			return nil, errors.New("authorized signer identity must not be empty")
		}
		pub, err := parseEd25519PublicKey(encoded)
		if err != nil {
			return nil, fmt.Errorf("authorized signer %q: %w", signer, err)
		}
		trusted[signer] = pub
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &ed25519ReceiptVerifier{
		baseURL:     trimmedBase,
		client:      client,
		trustedKeys: trusted,
	}, nil
}

func (v *ed25519ReceiptVerifier) Verify(id string) (authenticatedReceipt, error) {
	if !validReceiptIDFormat(id) {
		return authenticatedReceipt{}, fmt.Errorf("%w: invalid receipt ID", errReceiptNotFound)
	}
	assetURL := v.baseURL + "/" + url.PathEscape(receiptAssetFilename(id))
	resp, err := v.client.Get(assetURL)
	if err != nil {
		return authenticatedReceipt{}, fmt.Errorf("%w: receipt fetch failed", errReceiptVerificationUnavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return authenticatedReceipt{}, fmt.Errorf("%w: receipt asset missing", errReceiptNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return authenticatedReceipt{}, fmt.Errorf("%w: receipt fetch HTTP %d", errReceiptVerificationUnavailable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReceiptResponseBytes+1))
	if err != nil {
		return authenticatedReceipt{}, fmt.Errorf("%w: receipt read failed", errReceiptVerificationUnavailable)
	}
	if len(body) > maxReceiptResponseBytes {
		return authenticatedReceipt{}, fmt.Errorf("%w: receipt exceeds size limit", errReceiptInvalidSignature)
	}
	return verifySignedReleaseReceipt(body, v.trustedKeys)
}

// productionAuthorizedReceiptSigners returns the trusted receipt signers
// configured in checked-in releasegate code.
func productionAuthorizedReceiptSigners() []string {
	signers := make([]string, 0, len(productionAuthorizedSignerKeys))
	for signer := range productionAuthorizedSignerKeys {
		signers = append(signers, signer)
	}
	sort.Strings(signers)
	return signers
}

// productionReceiptVerifier returns the production Ed25519 receipt verifier
// pinned to the repository's evidence release and checked-in Hyphae public
// keys. It fails closed to unavailableReceiptVerifier if initialization fails.
func productionReceiptVerifier() receiptVerifier {
	verifier, err := newEd25519ReceiptVerifier(evidenceReleaseReceiptBaseURL, nil, productionAuthorizedSignerKeys)
	if err != nil {
		return unavailableReceiptVerifier{reason: "production Ed25519 receipt verifier initialization failed"}
	}
	return verifier
}

// receiptAssetFilename maps a validated hypha-receipt:YYYY-MM-DD:<short-id>
// identifier to its GitHub release asset filename.
func receiptAssetFilename(id string) string {
	return strings.ReplaceAll(id, ":", "-") + ".json"
}

func parseEd25519PublicKey(encoded string) (ed25519.PublicKey, error) {
	const prefix = "ed25519:base64:"
	raw := strings.TrimSpace(encoded)
	if !strings.HasPrefix(raw, prefix) {
		return nil, errors.New("public key missing ed25519:base64: prefix")
	}
	decoded, err := base64.StdEncoding.DecodeString(raw[len(prefix):])
	if err != nil {
		return nil, fmt.Errorf("decode public key: %w", err)
	}
	if len(decoded) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("public key length %d, want %d", len(decoded), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(decoded), nil
}

func parseEd25519Signature(encoded string) ([]byte, error) {
	const prefix = "ed25519:base64:"
	raw := strings.TrimSpace(encoded)
	if !strings.HasPrefix(raw, prefix) {
		return nil, errors.New("signature missing ed25519:base64: prefix")
	}
	decoded, err := base64.StdEncoding.DecodeString(raw[len(prefix):])
	if err != nil {
		return nil, fmt.Errorf("decode signature: %w", err)
	}
	if len(decoded) != ed25519.SignatureSize {
		return nil, fmt.Errorf("signature length %d, want %d", len(decoded), ed25519.SignatureSize)
	}
	return decoded, nil
}

// loadHyphaePrivateKey reads a Hyphae Ed25519 private key sidecar (.key) and
// enforces exact 0600 file permissions, matching Hyphae's identity.LoadPrivate.
func loadHyphaePrivateKey(path string) (ed25519.PrivateKey, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat key file: %w", err)
	}
	if fi.Mode().Perm() != 0600 {
		return nil, fmt.Errorf("key file %s has permissions %o, want 600", path, fi.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	const prefix = "ed25519:"
	line := strings.TrimSpace(string(data))
	if !strings.HasPrefix(line, prefix) {
		return nil, errors.New("key file missing ed25519: prefix")
	}
	decoded, err := base64.StdEncoding.DecodeString(line[len(prefix):])
	if err != nil {
		return nil, fmt.Errorf("decode private key: %w", err)
	}
	if len(decoded) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("private key length %d, want %d", len(decoded), ed25519.PrivateKeySize)
	}
	return ed25519.PrivateKey(decoded), nil
}

func hasControlSeparator(value string) bool {
	return strings.ContainsAny(value, "\r\n\x00")
}

func canonicalReleaseReceiptPayload(r signedReleaseReceipt) ([]byte, error) {
	fields := []struct {
		name  string
		value string
	}{
		{name: "schema", value: r.Schema},
		{name: "id", value: r.ID},
		{name: "signer", value: r.Signer},
		{name: "project", value: r.Project},
		{name: "version", value: r.Version},
		{name: "candidate_sha", value: r.CandidateSHA},
		{name: "issued_at", value: r.IssuedAt},
	}
	for _, field := range fields {
		if field.value == "" {
			return nil, fmt.Errorf("receipt field %s is empty", field.name)
		}
		if hasControlSeparator(field.value) {
			return nil, fmt.Errorf("receipt field %s contains invalid control character", field.name)
		}
	}
	if r.Schema != releaseReceiptSchema {
		return nil, fmt.Errorf("unsupported receipt schema %q", r.Schema)
	}
	if _, err := time.Parse(time.RFC3339, r.IssuedAt); err != nil {
		return nil, fmt.Errorf("invalid receipt issued_at: %w", err)
	}
	var b strings.Builder
	b.WriteString(releaseReceiptSchema)
	b.WriteByte('\n')
	b.WriteString("id=")
	b.WriteString(r.ID)
	b.WriteByte('\n')
	b.WriteString("signer=")
	b.WriteString(r.Signer)
	b.WriteByte('\n')
	b.WriteString("project=")
	b.WriteString(r.Project)
	b.WriteByte('\n')
	b.WriteString("version=")
	b.WriteString(r.Version)
	b.WriteByte('\n')
	b.WriteString("candidate_sha=")
	b.WriteString(r.CandidateSHA)
	b.WriteByte('\n')
	b.WriteString("issued_at=")
	b.WriteString(r.IssuedAt)
	b.WriteByte('\n')
	return []byte(b.String()), nil
}

func signReleaseReceipt(r signedReleaseReceipt, priv ed25519.PrivateKey) (signedReleaseReceipt, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return signedReleaseReceipt{}, fmt.Errorf("private key length %d, want %d", len(priv), ed25519.PrivateKeySize)
	}
	r.Schema = releaseReceiptSchema
	r.KeyAlg = "ed25519"
	payload, err := canonicalReleaseReceiptPayload(r)
	if err != nil {
		return signedReleaseReceipt{}, err
	}
	sig := ed25519.Sign(priv, payload)
	r.Signature = "ed25519:base64:" + base64.StdEncoding.EncodeToString(sig)
	return r, nil
}

func verifySignedReleaseReceipt(data []byte, trustedKeys map[string]ed25519.PublicKey) (authenticatedReceipt, error) {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var rec signedReleaseReceipt
	if err := dec.Decode(&rec); err != nil {
		return authenticatedReceipt{}, fmt.Errorf("%w: decode receipt json", errReceiptInvalidSignature)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return authenticatedReceipt{}, fmt.Errorf("%w: trailing receipt json data", errReceiptInvalidSignature)
	}
	if rec.KeyAlg != "ed25519" || rec.Schema != releaseReceiptSchema {
		return authenticatedReceipt{}, fmt.Errorf("%w: unsupported receipt format", errReceiptInvalidSignature)
	}
	pub, ok := trustedKeys[rec.Signer]
	if !ok {
		return authenticatedReceipt{}, fmt.Errorf("%w: signer not trusted", errReceiptUnauthorizedSigner)
	}
	payload, err := canonicalReleaseReceiptPayload(rec)
	if err != nil {
		return authenticatedReceipt{}, fmt.Errorf("%w: invalid receipt payload", errReceiptInvalidSignature)
	}
	sig, err := parseEd25519Signature(rec.Signature)
	if err != nil {
		return authenticatedReceipt{}, fmt.Errorf("%w: invalid signature encoding", errReceiptInvalidSignature)
	}
	if !ed25519.Verify(pub, payload, sig) {
		return authenticatedReceipt{}, fmt.Errorf("%w: signature mismatch", errReceiptInvalidSignature)
	}
	return authenticatedReceipt{
		ID:           rec.ID,
		Signer:       rec.Signer,
		Project:      rec.Project,
		Version:      rec.Version,
		CandidateSHA: rec.CandidateSHA,
	}, nil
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
		case errors.Is(err, errReceiptUnauthorizedSigner):
			reason = receiptReasonUnauthorizedSigner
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
