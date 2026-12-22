package engine

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

// TestConfigHashCoversEveryTable changes one value of a language at a time and wants
// another configuration hash each time, except in the fields that the core does not read.
func TestConfigHashCoversEveryTable(t *testing.T) {
	notRead := []string{
		"GeneratedByGrammargen", // chooses the shape of the derived rows, which are hashed
		"HiddenChoicePassthroughSymbols", "LanguageName", "LanguageVersion", "Metadata",
		"NonTerminalAliasMap", "PrimaryStateIDs", "ProductionSignatures",
	}
	hash := func(f *LanguageFields) [32]byte {
		sum, err := ccoreConfigHash(NewLanguage(f))
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	want := hash(buildRichTestLanguageFields())
	if again := hash(buildRichTestLanguageFields()); again != want {
		t.Fatal("two equal languages have different hashes")
	}

	changes := 0
	typ := reflect.TypeFor[LanguageFields]()
	for i := range typ.NumField() {
		field := typ.Field(i)
		if !field.IsExported() || field.Type.Kind() == reflect.Interface || field.Type.Kind() == reflect.Func {
			continue
		}
		// Each round changes the next value of the field in a fresh copy.
		covered := 0
		for n := 0; ; n++ {
			fields := buildRichTestLanguageFields()
			left := n
			path := changeValue(reflect.ValueOf(fields).Elem().Field(i), field.Name, &left)
			if path == "" {
				if n == 0 {
					t.Errorf("the test language has no value in %s", field.Name)
				}
				break
			}
			changes++
			if hash(fields) != want {
				covered++
			} else if !slices.Contains(notRead, field.Name) {
				t.Errorf("a change of %s does not change the hash", path)
			}
		}
		if covered > 0 && slices.Contains(notRead, field.Name) && field.Name != "GeneratedByGrammargen" {
			t.Errorf("%s changes the hash: take it off the list of fields that do not", field.Name)
		}
	}
	if changes < 300 {
		t.Fatalf("the test made only %d changes", changes)
	}
}

// changeValue changes value number *left below v and returns its path, or "" if v has
// fewer values. The length of a slice is a value of its own.
func changeValue(v reflect.Value, path string, left *int) string {
	take := func() bool { *left--; return *left == -1 }
	switch v.Kind() {
	case reflect.Bool:
		if take() {
			v.SetBool(!v.Bool())
			return path
		}
	case reflect.Int, reflect.Int16, reflect.Int32:
		if take() {
			v.SetInt(v.Int() + 1)
			return path
		}
	case reflect.Uint8, reflect.Uint16, reflect.Uint32:
		if take() {
			v.SetUint(v.Uint() ^ 1)
			return path
		}
	case reflect.String:
		if take() {
			v.SetString(v.String() + "x")
			return path
		}
	case reflect.Slice:
		if v.Len() > 0 && take() {
			v.SetLen(v.Len() - 1)
			return "len(" + path + ")"
		}
		fallthrough
	case reflect.Array:
		for i := range v.Len() {
			if p := changeValue(v.Index(i), fmt.Sprintf("%s[%d]", path, i), left); p != "" {
				return p
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if p := changeValue(v.Field(i), path+"."+v.Type().Field(i).Name, left); p != "" {
				return p
			}
		}
	case reflect.Map:
		for _, key := range v.MapKeys() {
			if take() {
				v.SetMapIndex(key, reflect.Value{})
				return path + " without a key"
			}
		}
	default:
		panic("no change for " + path + " of type " + v.Type().String())
	}
	return ""
}
