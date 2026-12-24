package grammargen

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

// The rows of YAML's aliases and inherited fields are in the order of the
// pinned parser.c.
func TestYAMLProductionMetadata(t *testing.T) {
	b, err := Generate(YAMLGrammar())
	if err != nil {
		t.Fatal(err)
	}
	l, err := gts.LoadLanguage(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(langtables.Fields(l).FieldMapSlices) != 12 || len(langtables.Fields(l).AliasSequences) != 12 {
		t.Fatalf("metadata rows: %d fields, %d aliases", len(langtables.Fields(l).FieldMapSlices), len(langtables.Fields(l).AliasSequences))
	}
	for revision, want := range map[int]string{6: "flow_pair", 7: "flow_pair", 8: "document"} {
		alias := langtables.Fields(l).AliasSequences[revision]
		if len(alias) == 0 || int(alias[0]) >= len(l.SymbolNames) || l.SymbolNames[alias[0]] != want {
			t.Fatalf("production %d aliases %v, want child 0 %q", revision, alias, want)
		}
	}
	row := langtables.Fields(l).FieldMapSlices[1]
	if row[1] != 2 {
		t.Fatalf("first inherited field row: %v", row)
	}
	for i, name := range []string{"key", "value"} {
		f := langtables.Fields(l).FieldMapEntries[int(row[0])+i]
		if !f.Inherited || f.ChildIndex != 0 || l.FieldNames[f.FieldID] != name {
			t.Fatalf("first inherited field row entry %d: %+v", i, f)
		}
	}
}
