// Package frozenswift holds the Swift grammar blob and scanner that the
// repository shipped before the blob was built from tree-sitter-swift 0.7.4's
// grammar text by internal/tablebuild: tree-sitter-swift 00bbb0a2550f as the
// earlier grammar generator compiled it, bound to the earlier scanner port.
//
// Tests of the compact scheduler were written against that artifact (its state
// and symbol numbers, and its recovery behaviour), and the shipped blob is
// served by the certified core, so those tests load this one. Language returns
// it with the grants that the registry gave the shipped language (the "swift"
// runtime profile before the swap). The package is a test fixture: no
// production code imports it.
package frozenswift

import (
	"crypto/sha256"
	_ "embed"
	"fmt"

	gts "github.com/odvcencio/gotreesitter"
)

//go:embed swift.bin
var blob []byte

// SHA256 is the identity of the frozen blob.
const SHA256 = "33fd9742ec9024832c89e8d4539f633036cfe28286a07a9fbff6f947b9de6b18"

// Blob returns the frozen blob's bytes.
func Blob() []byte { return append([]byte(nil), blob...) }

// Language loads the frozen blob as the registry loaded it before the swap.
func Language() *gts.Language {
	if got := fmt.Sprintf("%x", sha256.Sum256(blob)); got != SHA256 {
		panic("frozenswift: blob identity changed: " + got)
	}
	lang, err := gts.LoadLanguage(blob)
	if err != nil {
		panic("frozenswift: " + err.Error())
	}
	lang.Name = "swift"
	lang.ExternalScanner = Scanner{symbols: swtDefaultSymTable}
	// The runtime profile of the frozen artifact.
	lang.CompactPackedGSSVersionOrderCertified = true
	lang.ExternalScannerFullParseRetryPolicy = gts.ExternalScannerFullParseRetrySkipRepeat
	lang.FullParseAcceptedErrorRetryProfile = gts.FullParseAcceptedErrorRetryProfile{
		SkipCompleteAcceptedErrorRetry:  true,
		SkipCompleteMaxEntryScratchPeak: 3 * 64 * 1024,
		SkipCompleteMinSourceBytes:      64 * 1024,
	}
	// The locked C ERROR lex row enables all external symbols: give ERROR its own row.
	if len(lang.LexModes) > 0 && len(lang.ExternalSymbols) > 0 {
		row := make([]bool, len(lang.ExternalSymbols))
		for i := range row {
			row[i] = true
		}
		lang.LexModes[0].ExternalLexState = uint16(len(lang.ExternalLexStates))
		lang.ExternalLexStates = append(lang.ExternalLexStates, row)
	}
	gts.CertifyCRecoveryCostCompetition(lang)
	return lang
}
