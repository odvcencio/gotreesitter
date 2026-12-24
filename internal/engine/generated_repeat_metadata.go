package engine

import "strings"

// isRepetitionSymbol reports whether the generator made symbol i for a repetition, as its name
// tells. Parsing does not need it: it is a bit of the grammar files and of the config hash.
func isRepetitionSymbol(metadata []SymbolMetadata, names []string, tokenCount uint32, i int) bool {
	meta := &metadata[i]
	if meta.Visible || meta.Named || meta.Supertype || uint32(i) < tokenCount {
		return false
	}
	name := meta.SymbolName
	if name == "" && i < len(names) {
		name = names[i]
	}
	idx := strings.LastIndex(name, "_repeat")
	if idx <= 0 {
		return false
	}
	digits := name[idx+len("_repeat"):]
	return digits != "" && strings.Trim(digits, "0123456789") == ""
}
