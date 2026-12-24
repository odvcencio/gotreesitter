package engine

import (
	"slices"
	"strings"
)

// DefaultBlobGeneratorVersion is the generator identity EncodeLanguageBlob
// stamps on every blob it writes. Callers that want their own tool identity
// recorded (e.g. "ts2go" or "grammargen", each with its own version string)
// should use EncodeLanguageBlobWithGenerator instead.
const DefaultBlobGeneratorVersion = "gotreesitter"

// A grammar file spells a question mark in a symbol name as \?, as tree-sitter's
// generator writes it into parser.c. In memory a Language has the names that C
// reports, so the encoders write the stored spelling and the decoders undo it.
// A bare question mark in a file is read as it is.

func storedSymbolName(name string) string { return strings.ReplaceAll(name, "?", `\?`) }

func loadedSymbolName(stored string) string { return strings.ReplaceAll(stored, `\?`, "?") }

// storedSymbolNames returns names and metadata with the names as a grammar file
// spells them. The arguments stay as they are.
func storedSymbolNames(names []string, metadata []SymbolMetadata) ([]string, []SymbolMetadata) {
	names, metadata = slices.Clone(names), slices.Clone(metadata)
	for i, name := range names {
		names[i] = storedSymbolName(name)
	}
	for i := range metadata {
		metadata[i].SymbolName = storedSymbolName(metadata[i].SymbolName)
	}
	return names, metadata
}

// restoreSymbolNames undoes storedSymbolNames in place.
func restoreSymbolNames(names []string, metadata []SymbolMetadata) {
	for i, name := range names {
		names[i] = loadedSymbolName(name)
	}
	for i := range metadata {
		metadata[i].SymbolName = loadedSymbolName(metadata[i].SymbolName)
	}
}

// EncodeLanguageBlob writes lang as a grammar file, for LoadLanguage. The file
// names DefaultBlobGeneratorVersion as the program that made it. The scanner is
// not in it: set ExternalScanner again after loading.
//
// Versions before v1.0.0-rc.3 cannot read the file.
func EncodeLanguageBlob(lang *Language) ([]byte, error) {
	return EncodeLanguageBlobWithGenerator(lang, DefaultBlobGeneratorVersion)
}

// EncodeLanguageBlobWithGenerator is EncodeLanguageBlob for a program that puts
// its own name into the file, which Language.BlobInfo returns.
func EncodeLanguageBlobWithGenerator(lang *Language, generatorVersion string) ([]byte, error) {
	return EncodeLanguageBlobWithCompressor(lang, generatorVersion, nil)
}
