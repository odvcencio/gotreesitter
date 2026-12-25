package engine

import "strings"

// InferGeneratedRepeatAuxMetadata sets GeneratedRepeatAux of the symbols that
// the generator made for a repetition, as their names tell.
func InferGeneratedRepeatAuxMetadata(f *LanguageFields) {
	for i := range f.SymbolMetadata {
		meta := &f.SymbolMetadata[i]
		if meta.GeneratedRepeatAux || meta.Visible || meta.Named || meta.Supertype || uint32(i) < f.TokenCount {
			continue
		}
		name := meta.SymbolName
		if name == "" && i < len(f.SymbolNames) {
			name = f.SymbolNames[i]
		}
		meta.GeneratedRepeatAux = isGeneratedRepeatAuxSymbolName(name)
	}
}

func isGeneratedRepeatAuxSymbolName(name string) bool {
	idx := strings.LastIndex(name, "_repeat")
	if idx <= 0 {
		return false
	}
	digits := name[idx+len("_repeat"):]
	if digits == "" {
		return false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}
