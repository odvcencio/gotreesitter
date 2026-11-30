package gotreesitter

func (p *Parser) recordLegacyParserEntry() {}

func (p *Parser) attemptCompactIncrementalParse(_ []byte, _ *Tree, _ *incrementalParseTiming) (*Tree, string, bool) {
	return nil, "", false
}

func (p *Parser) attemptCompactIncrementalRecoveryFullParse(_ []byte, _ *Tree, _ string, _ bool, _ *incrementalParseTiming) *Tree {
	return nil
}

// tryCompactFullParseRoute is the fail-closed stub for the retired compact
// candidate route. Every eligible full parse declines loudly and falls back to
// the production route while keeping the public admission switch API and
// counters intact until v1.0.
func (p *Parser) tryCompactFullParseRoute(_ []byte) (*Tree, bool, string) {
	return nil, false, "compact candidate route retired (compiled out)"
}

// DiagnosticEnableDropCohortCertificateAdmissionForTest is inert now that the
// compact parser has been retired.
func (p *Parser) DiagnosticEnableDropCohortCertificateAdmissionForTest() func() {
	return func() {}
}

// admissionCandidateCompactStorageBytes returns 0 now that the compact engine
// has been retired.
func admissionCandidateCompactStorageBytes(_ *Parser) uint64 {
	return 0
}

// admissionCandidateCompactFootprintBytes returns 0 now that the compact engine
// has been retired.
func admissionCandidateCompactFootprintBytes(_ *Parser) uint64 {
	return 0
}
