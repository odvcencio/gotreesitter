package engine

import "strings"

// InferGeneratedRepeatAuxMetadata fills GeneratedRepeatAux for older language
// blobs that predate the explicit metadata bit.
func InferGeneratedRepeatAuxMetadata(lang *Language) {
	if lang == nil {
		return
	}
	for i := range lang.symbolMetadata() {
		meta := &lang.symbolMetadata()[i]
		if meta.GeneratedRepeatAux || meta.Visible || meta.Named || meta.Supertype {
			continue
		}
		if lang.tokenCount() > 0 && uint32(i) < lang.tokenCount() {
			continue
		}
		name := meta.SymbolName
		if name == "" && i < len(lang.symbolNames()) {
			name = lang.symbolNames()[i]
		}
		if isGeneratedRepeatAuxSymbolName(name) {
			meta.GeneratedRepeatAux = true
		}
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
