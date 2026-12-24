package ref

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"reflect"
	"slices"
	"sort"

	"github.com/odvcencio/gotreesitter/internal/engine"
)

// L6Ignored lists the exported Language fields that the L6 records leave out,
// each with the reason. Everything else is compared.
var L6Ignored = map[string]string{
	"ExternalScanner": "a Go value the grammar registry attaches; not table data and not in a blob",
}

// l6Skipped holds the struct indices of the Language fields that L6Ignored
// names, so the records skip a field by its index.
var l6Skipped = func() map[int]bool {
	skipped := map[int]bool{}
	for field := range L6Ignored {
		skipped[languageField(field)] = true
	}
	return skipped
}()

// languageField is the struct index of a field of the Language.
func languageField(name string) int {
	sf, ok := reflect.TypeOf((*engine.LanguageFields)(nil)).Elem().FieldByName(name)
	if !ok {
		panic("ref: no Language field " + name)
	}
	return sf.Index[0]
}

// languageRecords writes one L6 record per exported field of the Language, in
// struct order: the field name and the digest of a canonical text of its
// value (see writeValue). The text has symbol names and lexer transitions as a
// grammar file does (see fileName and engine.LexState.PlainTransitions). The
// stored references name the language's name Name and have no LexerEndStates,
// so that field has a record only in a language with such states.
func languageRecords(lang *engine.LanguageFields) []string {
	names, metadata := slices.Clone(lang.SymbolNames), slices.Clone(lang.SymbolMetadata)
	for i := range names {
		names[i] = fileName(names[i])
	}
	for i := range metadata {
		metadata[i].SymbolName = fileName(metadata[i].SymbolName)
	}
	plain := func(states []engine.LexState) reflect.Value {
		states = slices.Clone(states)
		for i := range states {
			states[i].Transitions = states[i].PlainTransitions()
		}
		return reflect.ValueOf(states)
	}
	inFile := map[int]reflect.Value{
		languageField("SymbolNames"):      reflect.ValueOf(names),
		languageField("SymbolMetadata"):   reflect.ValueOf(metadata),
		languageField("LexStates"):        plain(lang.LexStates),
		languageField("KeywordLexStates"): plain(lang.KeywordLexStates),
	}
	v := reflect.ValueOf(lang).Elem()
	t := v.Type()
	var out []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() || l6Skipped[i] {
			continue
		}
		value, ok := inFile[i]
		if !ok {
			value = v.Field(i)
		}
		name := f.Name
		if i == languageField("LanguageName") {
			name = "Name"
		}
		if i == languageField("LexerEndStates") && value.Len() == 0 {
			continue
		}
		h := sha256.New()
		writeValue(h, value)
		out = append(out, line("L6", "field", name, hex.EncodeToString(h.Sum(nil)[:8])))
	}
	return out
}

// writeValue writes a canonical text of v: a nil slice or map equals an empty
// one (gob decodes empty slices as nil), map keys are sorted, pointers are
// followed, and an interface is written by its dynamic type only.
func writeValue(w io.Writer, v reflect.Value) {
	switch v.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
		fmt.Fprintf(w, "%v,", v.Interface())
	case reflect.String:
		fmt.Fprintf(w, "%q,", v.String())
	case reflect.Slice, reflect.Array:
		fmt.Fprintf(w, "[%d:", v.Len())
		for i := 0; i < v.Len(); i++ {
			writeValue(w, v.Index(i))
		}
		io.WriteString(w, "]")
	case reflect.Map:
		keys := v.MapKeys()
		sort.Slice(keys, func(a, b int) bool { return fmt.Sprint(keys[a].Interface()) < fmt.Sprint(keys[b].Interface()) })
		fmt.Fprintf(w, "{%d:", len(keys))
		for _, k := range keys {
			writeValue(w, k)
			writeValue(w, v.MapIndex(k))
		}
		io.WriteString(w, "}")
	case reflect.Pointer:
		if v.IsNil() {
			io.WriteString(w, "nil,")
			return
		}
		io.WriteString(w, "&")
		writeValue(w, v.Elem())
	case reflect.Interface:
		if v.IsNil() {
			io.WriteString(w, "nil,")
			return
		}
		fmt.Fprintf(w, "<%s>,", v.Elem().Type())
	case reflect.Struct:
		io.WriteString(w, "(")
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			if t.Field(i).IsExported() {
				writeValue(w, v.Field(i))
			}
		}
		io.WriteString(w, ")")
	default:
		fmt.Fprintf(w, "<%s>,", v.Kind())
	}
}
