package grammarruntime

import (
	"encoding/binary"
	gotreesitter "github.com/odvcencio/gotreesitter"
	"slices"
	"strings"
	"sync"
)

// ExternalScannerSourceFile identifies an upstream scanner-facing source file.
// The hash is SHA-256 over the exact file bytes at ExternalScannerSpec.UpstreamCommit.
type ExternalScannerSourceFile struct {
	Path   string
	SHA256 string
}

func scannerConfigEqual(aSymbols, bSymbols []gotreesitter.Symbol, aTokens, bTokens []int) bool {
	return slices.Equal(aSymbols, bSymbols) && slices.Equal(aTokens, bTokens)
}

// ExternalScannerSpec records the source contract for a hand-written external
// scanner port. It lets updater tooling distinguish grammar-only changes from
// external token or scanner-source changes that require scanner review.
type ExternalScannerSpec struct {
	Language       string
	UpstreamRepo   string
	UpstreamCommit string
	SourceFiles    []ExternalScannerSourceFile
	Externals      []string
}

var externalScannerSpecRegistry = struct {
	sync.RWMutex
	byName map[string]ExternalScannerSpec
}{
	byName: map[string]ExternalScannerSpec{},
}

// RegisterExternalScannerSpec records scanner-source metadata for a language.
func RegisterExternalScannerSpec(spec ExternalScannerSpec) {
	name := normalizeExternalScannerSpecName(spec.Language)
	if name == "" {
		return
	}
	spec.Language = name
	externalScannerSpecRegistry.Lock()
	defer externalScannerSpecRegistry.Unlock()
	externalScannerSpecRegistry.byName[name] = cloneExternalScannerSpec(spec)
}

// LookupExternalScannerSpec returns scanner-source metadata for a language.
func LookupExternalScannerSpec(name string) (ExternalScannerSpec, bool) {
	name = normalizeExternalScannerSpecName(name)
	if name == "" {
		return ExternalScannerSpec{}, false
	}
	externalScannerSpecRegistry.RLock()
	defer externalScannerSpecRegistry.RUnlock()
	spec, ok := externalScannerSpecRegistry.byName[name]
	if !ok {
		return ExternalScannerSpec{}, false
	}
	return cloneExternalScannerSpec(spec), true
}

func cloneExternalScannerSpec(spec ExternalScannerSpec) ExternalScannerSpec {
	if len(spec.SourceFiles) > 0 {
		spec.SourceFiles = append([]ExternalScannerSourceFile(nil), spec.SourceFiles...)
	}
	if len(spec.Externals) > 0 {
		spec.Externals = append([]string(nil), spec.Externals...)
	}
	return spec
}

func normalizeExternalScannerSpecName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// scannerKey encodes both scanner tables with their lengths. Certificates hold a
// checksum of it, so it describes the mapping and not how a scanner stores it: a
// nil externalToToken has the key of the identity list that it stands for.
func scannerKey(symbols []gotreesitter.Symbol, externalToToken []int) []byte {
	b := binary.AppendUvarint(nil, uint64(len(symbols)))
	for _, symbol := range symbols {
		b = binary.AppendUvarint(b, uint64(symbol))
	}
	if externalToToken == nil {
		b = binary.AppendUvarint(b, uint64(len(symbols)))
		for token := range symbols {
			b = binary.AppendVarint(b, int64(token))
		}
		return b
	}
	b = binary.AppendUvarint(b, uint64(len(externalToToken)))
	for _, token := range externalToToken {
		b = binary.AppendVarint(b, int64(token))
	}
	return b
}
