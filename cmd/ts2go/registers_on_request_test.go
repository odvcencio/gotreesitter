package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/lexexact"
)

// TestRegistersOnRequestMatchesLicenseAudit fails when registersOnRequest and
// the grammars that licenses/grammars.json marks copyleft differ. A copyleft
// grammar missing from the list would register its generated tables from init
// again, which links them into programs that never import that grammar.
func TestRegistersOnRequestMatchesLicenseAudit(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "licenses", "grammars.json"))
	if err != nil {
		t.Fatal(err)
	}
	var audit struct {
		Entries []struct {
			Name     string `json:"name"`
			Copyleft bool   `json:"copyleft"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(data, &audit); err != nil {
		t.Fatal(err)
	}
	var copyleft, listed []string
	for _, entry := range audit.Entries {
		if entry.Copyleft {
			copyleft = append(copyleft, entry.Name)
		}
	}
	if len(copyleft) == 0 {
		t.Fatal("licenses/grammars.json marks no grammar copyleft")
	}
	for name := range registersOnRequest {
		listed = append(listed, name)
	}
	sort.Strings(copyleft)
	sort.Strings(listed)
	if strings.Join(listed, ",") != strings.Join(copyleft, ",") {
		t.Fatalf("registersOnRequest lists %v; licenses/grammars.json marks %v copyleft", listed, copyleft)
	}
}

// TestCopyleftTablesRegisterOnRequest checks both generated runtime tables: a
// permissive grammar's registers from init, and a copyleft grammar's only from
// register<Name><Table>, which Register<Name>Support calls.
func TestCopyleftTablesRegisterOnRequest(t *testing.T) {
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
	lexExact := func(name string) string {
		return generateLexExactGo(name, name, &lexexact.Tables{Version: 1})
	}
	for _, tc := range []struct{ name, code, want string }{
		{"json", externalLexStates("json"), "func init() {\n\tRegisterExternalLexStates("},
		{"caddy", externalLexStates("caddy"), "func registerCaddyExternalLexStates() {\n\tRegisterExternalLexStates("},
		{"json", lexExact("json"), "func init() {\n\tlexexact.Register("},
		{"nim", lexExact("nim"), "func registerNimLexExact() {\n\tlexexact.Register("},
	} {
		if !strings.Contains(tc.code, tc.want) {
			t.Errorf("%s: generated code lacks %q:\n%s", tc.name, tc.want, tc.code)
		}
		if registersOnRequest[tc.name] && strings.Contains(tc.code, "func init()") {
			t.Errorf("%s: a copyleft grammar's table registers from init:\n%s", tc.name, tc.code)
		}
	}
}
