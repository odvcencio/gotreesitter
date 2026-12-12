package parse_test

import (
	"fmt"
	"os"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// trailingExtraChild is the span/type/extras fact the independent
// trailing-extra witnesses below check. It is extracted from a real tree so
// the witnesses can also be exercised on synthetic complete and deficient
// child sequences.
type trailingExtraChild struct {
	Type      string
	StartByte uint32
	EndByte   uint32
	IsExtra   bool
}

func collectTrailingExtraFacts(node *gts.Node, lang *gts.Language) []trailingExtraChild {
	var out []trailingExtraChild
	var visit func(*gts.Node)
	visit = func(n *gts.Node) {
		if n == nil {
			return
		}
		out = append(out, trailingExtraChild{Type: n.Type(lang), StartByte: n.StartByte(), EndByte: n.EndByte(), IsExtra: n.IsExtra()})
		for i := 0; i < n.ChildCount(); i++ {
			visit(n.Child(i))
		}
	}
	visit(node)
	return out
}

func directTrailingExtraFacts(node *gts.Node, lang *gts.Language) []trailingExtraChild {
	if node == nil {
		return nil
	}
	out := make([]trailingExtraChild, 0, node.ChildCount())
	for i := 0; i < node.ChildCount(); i++ {
		child := node.Child(i)
		out = append(out, trailingExtraChild{Type: child.Type(lang), StartByte: child.StartByte(), EndByte: child.EndByte(), IsExtra: child.IsExtra()})
	}
	return out
}

// luaTrailingCommentProblem is the independent witness for the Lua
// trailing-comment regression: the root must cover all of src and contain
// the comment at [6,10) for "x = 1\n-- c\n". It returns "" when satisfied.
func luaTrailingCommentProblem(children []trailingExtraChild, rootEnd uint32, srcLen int) string {
	if int(rootEnd) != srcLen {
		return fmt.Sprintf("root ends at byte %d of %d (trailing comment dropped)", rootEnd, srcLen)
	}
	for _, child := range children {
		if child.Type == "comment" && child.StartByte == 6 && child.EndByte == 10 {
			return ""
		}
	}
	return "trailing comment at [6,10) missing from parse tree"
}

// zeroWidthRootExtraProblem rejects a zero-width extra among root children.
func zeroWidthRootExtraProblem(children []trailingExtraChild) string {
	for _, child := range children {
		if child.IsExtra && child.StartByte == child.EndByte {
			return fmt.Sprintf("zero-width root extra %s at [%d,%d)", child.Type, child.StartByte, child.EndByte)
		}
	}
	return ""
}

// TestTrailingExtraWitnessRejectsDroppedComment pins the independent
// trailing-extra witnesses above: a parse that drops the Lua trailing
// comment (or truncates the root) must be rejected, and a zero-width root
// extra must be rejected, even though comparing two parses built the same
// way would accept both.
func TestTrailingExtraWitnessRejectsDroppedComment(t *testing.T) {
	comment := trailingExtraChild{Type: "comment", StartByte: 6, EndByte: 10, IsExtra: true}
	assignment := trailingExtraChild{Type: "assignment_statement", StartByte: 0, EndByte: 5}

	if problem := luaTrailingCommentProblem([]trailingExtraChild{assignment, comment}, 11, len("x = 1\n-- c\n")); problem != "" {
		t.Fatalf("complete child sequence rejected: %s", problem)
	}
	for name, tc := range map[string]struct {
		children []trailingExtraChild
		rootEnd  uint32
	}{
		"dropped comment":    {children: []trailingExtraChild{assignment}, rootEnd: 11},
		"wrong comment span": {children: []trailingExtraChild{assignment, {Type: "comment", StartByte: 6, EndByte: 9, IsExtra: true}}, rootEnd: 11},
		"truncated root":     {children: []trailingExtraChild{assignment, comment}, rootEnd: 5},
	} {
		if problem := luaTrailingCommentProblem(tc.children, tc.rootEnd, len("x = 1\n-- c\n")); problem == "" {
			t.Fatalf("%s: deficient child sequence accepted", name)
		}
	}

	visible := []trailingExtraChild{{Type: "call", StartByte: 0, EndByte: 12}}
	if problem := zeroWidthRootExtraProblem(visible); problem != "" {
		t.Fatalf("visible child sequence rejected: %s", problem)
	}
	withZeroWidth := append(append([]trailingExtraChild{}, visible...), trailingExtraChild{Type: "comment", StartByte: 13, EndByte: 13, IsExtra: true})
	if problem := zeroWidthRootExtraProblem(withZeroWidth); problem == "" {
		t.Fatalf("zero-width root extra accepted")
	}
}

// TestForestTrailingExtraRetained locks the max-coverage accept fix. A file
// ending in a single MULTI-token extra (e.g. one lua `-- comment` at EOF, which
// is `--`+content reduced via a synthetic EOF) produces two accept candidates:
// the bare root, and a node ABOVE it that also consumed the trailing comment.
// Taking the last-seen accept dropped the comment; preferring the candidate that
// consumed the most input keeps it. (Two trailing comments already worked — the
// bug was specific to a single one.) The expectations below are independent of
// any second parse: the comment must be present at [6,10) and the root must
// cover all 11 bytes.
func TestForestTrailingExtraRetained(t *testing.T) {
	lua := grammars.LuaLanguage

	t.Run("minimal_single_trailing_comment", func(t *testing.T) {
		src := []byte("x = 1\n-- c\n")
		lang := lua()
		ft, err := gts.NewParser(lang).Parse(src)
		if err != nil || ft == nil {
			t.Fatalf("parse failed: %v", err)
		}
		defer ft.Release()
		root := ft.RootNode()
		if problem := luaTrailingCommentProblem(collectTrailingExtraFacts(root, lang), root.EndByte(), len(src)); problem != "" {
			t.Fatalf("%s: %s", problem, root.SExpr(lang))
		}
	})

	t.Run("corpus_lua_functions_covers_input", func(t *testing.T) {
		src, err := os.ReadFile("../../cgo_harness/corpus_real/lua/small__functions.lua")
		if err != nil {
			t.Skip("corpus absent")
		}
		lang := lua()
		ft, err := gts.NewParser(lang).Parse(src)
		if err != nil || ft == nil {
			t.Fatalf("parse failed: %v", err)
		}
		defer ft.Release()
		if got := ft.RootNode().EndByte(); int(got) != len(src) {
			t.Fatalf("corpus root ends at byte %d of %d", got, len(src))
		}
	})
}

func TestForestOmitsZeroWidthRootExtraLikeProduction(t *testing.T) {
	source := []byte("echo \"hello\"\n")
	lang := grammars.NimLanguage()

	tree, err := gts.NewParser(lang).Parse(source)
	if err != nil || tree == nil {
		t.Fatalf("parse failed: %v", err)
	}
	defer tree.Release()

	root := tree.RootNode()
	// Independent expectation: one visible call child and no other root
	// children, in particular no zero-width extra.
	const wantSExpr = "(source_file (call (identifier) (argument_list (interpreted_string_literal (string_content)))))"
	if got := root.SExpr(lang); got != wantSExpr {
		t.Fatalf("shape=%s, want %s", got, wantSExpr)
	}
	children := directTrailingExtraFacts(root, lang)
	if problem := zeroWidthRootExtraProblem(children); problem != "" {
		t.Fatalf("%s: %s", problem, root.SExpr(lang))
	}
	if len(children) != 1 || children[0].Type != "call" || children[0].StartByte != 0 || children[0].EndByte != 12 {
		t.Fatalf("root children=%+v, want single call at [0,12)", children)
	}
	if got := root.EndByte(); int(got) != len(source) {
		t.Fatalf("root ends at byte %d of %d", got, len(source))
	}
}
