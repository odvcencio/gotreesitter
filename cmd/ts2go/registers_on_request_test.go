package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGeneratedTablesRegisterOnRequest checks every generated runtime table
// kind (external lex states and reserved words): all grammars register from
// register<Name><Table>, which Register<Name>Support calls, and
// never from init.
func TestGeneratedTablesRegisterOnRequest(t *testing.T) {
	externalLexStates := func(name string) string {
		dir := t.TempDir()
		if err := writeExternalLexStatesSidecar(dir, "grammars", name, "fixture", [][]bool{{false}, {true}}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, safeFileBase(name)+"_external_lex_states_gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	reservedWords := func(name string) string {
		dir := t.TempDir()
		g := &ExtractedGrammar{
			ReservedWords:          []uint16{1},
			MaxReservedWordSetSize: 1,
			SymbolNames:            []string{"end", "if"},
		}
		if err := writeReservedWordsSidecar(dir, "grammars", name, "fixture", g); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, safeFileBase(name)+"_reserved_words_gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, tc := range []struct{ name, code, want string }{
		{"json", externalLexStates("json"), "func registerJsonExternalLexStates() {\n\tRegisterExternalLexStates("},
		{"caddy", externalLexStates("caddy"), "func registerCaddyExternalLexStates() {\n\tRegisterExternalLexStates("},
		{"c_sharp", externalLexStates("c_sharp"), "func registerCSharpExternalLexStates() {\n\tRegisterExternalLexStates("},
		{"python", reservedWords("python"), "func registerPythonReservedWords() {\n\tRegisterReservedWords("},
	} {
		if !strings.Contains(tc.code, tc.want) {
			t.Errorf("%s: generated code lacks %q:\n%s", tc.name, tc.want, tc.code)
		}
		if strings.Contains(tc.code, "func init()") {
			t.Errorf("%s: generated runtime table registers from init:\n%s", tc.name, tc.code)
		}
	}
}
