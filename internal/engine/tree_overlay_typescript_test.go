package engine_test

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestOverlayTypeScriptLookahead(t *testing.T) {
	src := []byte("a\n\nb\n")
	lang := grammars.TypescriptLanguage()
	check := func(t *testing.T, edit gts.InputEdit) {
		t.Helper()
		changed := func(overlay bool) bool {
			tree, err := gts.NewParser(lang).Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			root := tree.RootNode()
			first := root.Child(0)
			if root.HasError() || first == nil || first.Type(lang) != "expression_statement" || first.EndByte() != 1 {
				t.Fatal("expected a statement ending at byte 1")
			}
			if overlay {
				root.Edit(edit)
			} else {
				tree.Edit(edit)
			}
			return root.Child(0).HasChanges()
		}
		if want, got := changed(false), changed(true); !want || got != want {
			t.Fatalf("statement changed: ordinary=%t overlay=%t, want both true", want, got)
		}
	}
	t.Run("insert", func(t *testing.T) {
		check(t, gts.InputEdit{StartByte: 2, OldEndByte: 2, NewEndByte: 3,
			StartPoint: gts.Point{Row: 1}, OldEndPoint: gts.Point{Row: 1}, NewEndPoint: gts.Point{Row: 2}})
	})
	t.Run("delete", func(t *testing.T) {
		check(t, gts.InputEdit{StartByte: 2, OldEndByte: 3, NewEndByte: 2,
			StartPoint: gts.Point{Row: 1}, OldEndPoint: gts.Point{Row: 2}, NewEndPoint: gts.Point{Row: 1}})
	})
}
