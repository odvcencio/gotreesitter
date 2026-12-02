package parse_test

import (
	"os"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestForestTrailingExtraRetained locks the max-coverage accept fix. A file
// ending in a single MULTI-token extra (e.g. one lua `-- comment` at EOF, which
// is `--`+content reduced via a synthetic EOF) produces two accept candidates:
// the bare root, and a node ABOVE it that also consumed the trailing comment.
// Taking the last-seen accept dropped the comment; preferring the candidate that
// consumed the most input keeps it. (Two trailing comments already worked — the
// bug was specific to a single one.) Verified against the production parser.
func TestForestTrailingExtraRetained(t *testing.T) {
	lua := grammars.LuaLanguage

	t.Run("minimal_single_trailing_comment", func(t *testing.T) {
		src := []byte("x = 1\n-- c\n")
		ft, err := gts.NewParser(lua()).Parse(src)
		if err != nil || ft == nil {
			t.Fatalf("default parse failed: %v", err)
		}
		defer ft.Release()
		prodParser := gts.NewParser(lua())
		prodParser.SetAdmissionCandidateRoute(false)
		pt, _ := prodParser.Parse(src)
		defer pt.Release()
		if got, want := ft.RootNode().EndByte(), pt.RootNode().EndByte(); got != want {
			t.Fatalf("trailing comment dropped: default end=%d production end=%d", got, want)
		}
		if got, want := ft.RootNode().ChildCount(), pt.RootNode().ChildCount(); got != want {
			t.Fatalf("default root ChildCount=%d != production %d", got, want)
		}
	})

	t.Run("corpus_lua_functions_matches_production", func(t *testing.T) {
		src, err := os.ReadFile("../../cgo_harness/corpus_real/lua/small__functions.lua")
		if err != nil {
			t.Skip("corpus absent")
		}
		ft, err := gts.NewParser(lua()).Parse(src)
		if err != nil || ft == nil {
			t.Fatalf("default parse failed: %v", err)
		}
		defer ft.Release()
		prodParser := gts.NewParser(lua())
		prodParser.SetAdmissionCandidateRoute(false)
		pt, _ := prodParser.Parse(src)
		defer pt.Release()
		if ft.RootNode().EndByte() != pt.RootNode().EndByte() || ft.RootNode().ChildCount() != pt.RootNode().ChildCount() {
			t.Fatalf("default (end=%d children=%d) != production (end=%d children=%d)",
				ft.RootNode().EndByte(), ft.RootNode().ChildCount(), pt.RootNode().EndByte(), pt.RootNode().ChildCount())
		}
	})
}

func TestForestOmitsZeroWidthRootExtraLikeProduction(t *testing.T) {
	source := []byte("echo \"hello\"\n")
	lang := grammars.NimLanguage()

	productionParser := gts.NewParser(lang)
	productionParser.SetAdmissionCandidateRoute(false)
	production, err := productionParser.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	defer production.Release()

	tree, err := gts.NewParser(lang).Parse(source)
	if err != nil || tree == nil {
		t.Fatalf("default parse failed: %v", err)
	}
	defer tree.Release()

	if got, want := tree.RootNode().SExpr(lang), production.RootNode().SExpr(lang); got != want {
		t.Fatalf("default shape=%s, want production %s", got, want)
	}
	if got, want := tree.RootNode().ChildCount(), production.RootNode().ChildCount(); got != want {
		t.Fatalf("default root children=%d, want %d", got, want)
	}
}
