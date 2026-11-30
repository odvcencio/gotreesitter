package parse_test

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestTokenInvariantJuliaLineComments(t *testing.T) {
	for _, source := range []string{"# This is 1\nx = 1\n", "x = 1 # This is 1\n"} {
		testJuliaInvariantComment(t, source, strings.Index(source, "This"), []byte{'U', 'T', 'U'}, true)
		testJuliaInvariantComment(t, source, strings.Index(source, "is 1")+3, []byte{'2', '1', '2'}, true)
	}
}

func TestTokenInvariantJuliaCommentBoundaries(t *testing.T) {
	testJuliaInvariantComment(t, "# This\nx = 1\n", 0, []byte{'x'}, false)
	testJuliaInvariantComment(t, "# This\nx = 1\n", 1, []byte{'='}, false)
	source := "function f()\n # This\n 1\nend\n"
	testJuliaInvariantComment(t, source, strings.Index(source, "This"), []byte{'U'}, false)
}

func testJuliaInvariantComment(t *testing.T, initial string, offset int, replacements []byte, positive bool) {
	t.Helper()
	t.Run("legacy/"+initial, func(t *testing.T) {
		language := grammars.JuliaLanguage()
		parser := gts.NewParser(language)
		parser.SetAdmissionCandidateRoute(false)
		source := []byte(initial)
		old, err := parser.Parse(source)
		if err != nil || old == nil {
			t.Fatalf("initial parse: %v", err)
		}
		defer func() { old.Release() }()
		if old.RootNode().HasError() {
			t.Fatal("initial fixture is malformed")
		}
		for _, replacement := range replacements {
			edited := append([]byte(nil), source...)
			edited[offset] = replacement
			edit := gts.InputEdit{StartByte: uint32(offset), OldEndByte: uint32(offset + 1), NewEndByte: uint32(offset + 1), StartPoint: pointForOffset(source, offset), OldEndPoint: pointForOffset(source, offset+1), NewEndPoint: pointForOffset(edited, offset+1)}
			old.Edit(edit)
			next, profile, err := parser.ParseIncrementalProfiled(edited, old)
			if err != nil || next == nil {
				t.Fatalf("incremental parse: %v", err)
			}
			if next != old {
				old.Release()
			}
			old = next
			freshParser := gts.NewParser(language)
			freshParser.SetAdmissionCandidateRoute(false)
			fresh, err := freshParser.Parse(edited)
			if err != nil || fresh == nil {
				t.Fatalf("fresh parse: %v", err)
			}
			func() {
				defer fresh.Release()
				requireForestFallbackNodeIdentity(t, "root", next.RootNode(), fresh.RootNode(), language)
			}()
			if positive && (profile.TokenInvariantDependencyChecks == 0 || profile.ReparseNanos != 0 || profile.NewNodesAllocated != 0 || profile.ReusedSubtrees == 0) {
				t.Fatalf("line comment lost dependency-proven shortcut: %+v", profile)
			}
			if !positive && profile.ReparseNanos == 0 && profile.NewNodesAllocated == 0 {
				t.Fatalf("boundary/nested edit took shortcut: %+v", profile)
			}
			source = edited
		}
	})
}
