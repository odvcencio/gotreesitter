package grammars

import (
	"sort"

	"github.com/odvcencio/gotreesitter"
)

// ParseQuality summarizes how trustworthy a grammar's parse output is.
type ParseQuality string

const (
	ParseQualityFull    ParseQuality = "full"    // token_source or dfa with scanner
	ParseQualityPartial ParseQuality = "partial" // dfa-partial (missing ext scanner)
	ParseQualityNone    ParseQuality = "none"    // cannot parse
)

// ParseBackend describes how a language can be parsed in this runtime.
type ParseBackend string

const (
	ParseBackendUnsupported ParseBackend = "unsupported"
	ParseBackendDFA         ParseBackend = "dfa"
	ParseBackendDFAPartial  ParseBackend = "dfa-partial"
	ParseBackendTokenSource ParseBackend = "token_source"
)

// ParseSupport summarizes parser support status for one registered language.
type ParseSupport struct {
	Name                    string
	LanguageVersion         uint32
	VersionCompatible       bool
	Backend                 ParseBackend
	Reason                  string
	HasTokenSourceFactory   bool
	HasDFALexer             bool
	RequiresExternalScanner bool
	HasExternalScanner      bool
}

// EvaluateParseSupport reports whether a language can parse using either the
// built-in DFA lexer or a registered custom token source factory.
func EvaluateParseSupport(entry LangEntry, lang *gotreesitter.Language) ParseSupport {
	if lang == nil {
		// A registry entry whose language failed to generate (see
		// RegisterExtension in registry.go) has a loader that returns nil.
		// Report it as unsupported instead of dereferencing the nil language.
		return ParseSupport{
			Name:                  entry.Name,
			Backend:               ParseBackendUnsupported,
			Reason:                "language is unavailable",
			HasTokenSourceFactory: entry.TokenSourceFactory != nil,
		}
	}
	report := ParseSupport{
		Name:                    entry.Name,
		LanguageVersion:         lang.Version(),
		VersionCompatible:       lang.CompatibleWithRuntime(),
		HasTokenSourceFactory:   entry.TokenSourceFactory != nil,
		HasDFALexer:             len(lang.LexStates) > 0,
		RequiresExternalScanner: lang.ExternalTokenCount > 0,
		HasExternalScanner:      lang.ExternalScanner != nil,
		Backend:                 ParseBackendUnsupported,
	}

	if !report.VersionCompatible {
		report.Reason = "language version is incompatible with runtime"
		return report
	}

	if report.HasTokenSourceFactory {
		report.Backend = ParseBackendTokenSource
		report.Reason = "custom token source factory"
		return report
	}

	if !report.HasDFALexer {
		report.Reason = "missing DFA lexer tables (LexStates)"
		return report
	}

	if report.RequiresExternalScanner && !report.HasExternalScanner {
		report.Backend = ParseBackendDFAPartial
		report.Reason = "requires external scanner, but none is registered"
		return report
	}

	report.Backend = ParseBackendDFA
	report.Reason = "dfa lexer"
	return report
}

// ParseSupportFor evaluates one registered language without loading the rest
// of the grammar fleet. It returns false when name is not a canonical registry
// name or the language loader returns nil.
func ParseSupportFor(name string) (ParseSupport, bool) {
	for _, entry := range AllLanguages() {
		if entry.Name != name || entry.Language == nil || entry.languageLoaderAbsent {
			continue
		}
		lang := entry.Language()
		if lang == nil {
			return ParseSupport{}, false
		}
		return EvaluateParseSupport(entry, lang), true
	}
	return ParseSupport{}, false
}

// AuditParseSupport evaluates parse support for all registered languages.
func AuditParseSupport() []ParseSupport {
	entries := AllLanguages()
	reports := make([]ParseSupport, 0, len(entries))
	for _, entry := range entries {
		if entry.Language == nil || entry.languageLoaderAbsent {
			reports = append(reports, EvaluateParseSupport(entry, nil))
			continue
		}
		lang := entry.Language()
		reports = append(reports, EvaluateParseSupport(entry, lang))
	}
	sort.Slice(reports, func(i, j int) bool {
		return reports[i].Name < reports[j].Name
	})
	return reports
}
