package python_test

import (
	"reflect"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	standalonepython "github.com/odvcencio/gotreesitter/grammars/python"
)

func TestRuntimeProfileMatchesAggregatePython(t *testing.T) {
	standalone := standalonepython.Language()
	aggregate := grammars.PythonLanguage()
	if standalone.Name != aggregate.Name {
		t.Fatalf("standalone name = %q, aggregate name = %q", standalone.Name, aggregate.Name)
	}
	if !reflect.DeepEqual(standalone.ExternalLexStates, aggregate.ExternalLexStates) {
		t.Fatal("standalone external lex states differ from aggregate Python")
	}
}
