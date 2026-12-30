//go:build gotreesitter_no_legacy_gob

package engine

import "errors"

var errLegacyGobBlobsDisabled = errors.New("legacy gob grammar blobs are disabled (built with -tags gotreesitter_no_legacy_gob)")

func unwrapLanguageBlobEnvelope(data []byte) (compressed []byte, expectsGotos bool, err error) {
	return nil, false, errLegacyGobBlobsDisabled
}

func decodeGobLanguage(raw []byte, expectsGotos bool) (*LanguageFields, error) {
	return nil, errLegacyGobBlobsDisabled
}
