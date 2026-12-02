//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func compactT3ParseC(t *testing.T, language *sitter.Language, source []byte) *sitter.Tree {
	t.Helper()
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(language); err != nil {
		t.Fatalf("set C oracle language: %v", err)
	}
	tree := parser.Parse(source, nil)
	if tree == nil || tree.RootNode() == nil {
		t.Fatal("C oracle parse returned no root")
	}
	return tree
}

// compactT3StructuralDivergence is one node-level structural mismatch found
// while walking a Go tree against the pinned C oracle tree in lockstep.
type compactT3StructuralDivergence struct {
	Path     string
	Category string
	GoValue  string
	CValue   string
}

func compactT3FormatDivergence(d compactT3StructuralDivergence) string {
	return fmt.Sprintf("%s: %s go=%q c=%q", d.Path, d.Category, d.GoValue, d.CValue)
}

// compactT3StructuralDivergences walks goNode and cNode in lockstep and
// returns every divergence found, in tree order. A nil result means the two
// trees are structurally identical on every compared axis.
func compactT3StructuralDivergences(goNode *gotreesitter.Node, goLang *gotreesitter.Language, cNode *sitter.Node) []compactT3StructuralDivergence {
	var out []compactT3StructuralDivergence
	compactT3WalkStructuralDivergences(goNode, goLang, cNode, compactT3RootPath(goNode, goLang, cNode), &out)
	return out
}

func compactT3WalkStructuralDivergences(goNode *gotreesitter.Node, goLang *gotreesitter.Language, cNode *sitter.Node, path string, out *[]compactT3StructuralDivergence) {
	if goNode == nil || cNode == nil {
		if goNode != nil || cNode != nil {
			*out = append(*out, compactT3StructuralDivergence{
				Path: path, Category: "shape",
				GoValue: fmt.Sprintf("nil=%v", goNode == nil), CValue: fmt.Sprintf("nil=%v", cNode == nil),
			})
		}
		return
	}

	goType := compactT3GoNodeType(goNode, goLang)
	cType := cNode.Kind()
	if goType != cType {
		*out = append(*out, compactT3StructuralDivergence{Path: path, Category: "type", GoValue: goType, CValue: cType})
	}
	if goNode.IsNamed() != cNode.IsNamed() {
		*out = append(*out, compactT3StructuralDivergence{
			Path: path, Category: "named",
			GoValue: fmt.Sprintf("%v", goNode.IsNamed()), CValue: fmt.Sprintf("%v", cNode.IsNamed()),
		})
	}
	if goNode.IsExtra() != cNode.IsExtra() {
		*out = append(*out, compactT3StructuralDivergence{
			Path: path, Category: "extra",
			GoValue: fmt.Sprintf("%v", goNode.IsExtra()), CValue: fmt.Sprintf("%v", cNode.IsExtra()),
		})
	}
	if goNode.IsError() != cNode.IsError() {
		*out = append(*out, compactT3StructuralDivergence{
			Path: path, Category: "error",
			GoValue: fmt.Sprintf("%v", goNode.IsError()), CValue: fmt.Sprintf("%v", cNode.IsError()),
		})
	}
	if goNode.IsMissing() != cNode.IsMissing() {
		*out = append(*out, compactT3StructuralDivergence{
			Path: path, Category: "missing",
			GoValue: fmt.Sprintf("%v", goNode.IsMissing()), CValue: fmt.Sprintf("%v", cNode.IsMissing()),
		})
	}
	if goNode.HasError() != cNode.HasError() {
		*out = append(*out, compactT3StructuralDivergence{
			Path: path, Category: "has_error",
			GoValue: fmt.Sprintf("%v", goNode.HasError()), CValue: fmt.Sprintf("%v", cNode.HasError()),
		})
	}

	goStart, goEnd := goNode.StartPoint(), goNode.EndPoint()
	cStart, cEnd := cNode.StartPosition(), cNode.EndPosition()
	if goNode.StartByte() != uint32(cNode.StartByte()) || goNode.EndByte() != uint32(cNode.EndByte()) ||
		goStart.Row != uint32(cStart.Row) || goStart.Column != uint32(cStart.Column) ||
		goEnd.Row != uint32(cEnd.Row) || goEnd.Column != uint32(cEnd.Column) {
		*out = append(*out, compactT3StructuralDivergence{
			Path: path, Category: "span",
			GoValue: fmt.Sprintf("%d:%d-%d:%d @%d..%d", goStart.Row, goStart.Column, goEnd.Row, goEnd.Column, goNode.StartByte(), goNode.EndByte()),
			CValue:  fmt.Sprintf("%d:%d-%d:%d @%d..%d", cStart.Row, cStart.Column, cEnd.Row, cEnd.Column, cNode.StartByte(), cNode.EndByte()),
		})
	}

	goChildCount := goNode.ChildCount()
	cChildCount := int(cNode.ChildCount())
	if goChildCount != cChildCount {
		*out = append(*out, compactT3StructuralDivergence{
			Path: path, Category: "child_count",
			GoValue: fmt.Sprintf("%d", goChildCount), CValue: fmt.Sprintf("%d", cChildCount),
		})
		return
	}

	for i := 0; i < goChildCount; i++ {
		goChild := goNode.Child(i)
		cChild := cNode.Child(uint(i))
		nextPath := compactT3ChildPath(path, compactT3NodeTypeOrFallback(goChild, goLang, cChild), i)

		goField := goNode.FieldNameForChild(i, goLang)
		cField := cNode.FieldNameForChild(uint32(i))
		if goField != cField {
			*out = append(*out, compactT3StructuralDivergence{Path: nextPath, Category: "field", GoValue: goField, CValue: cField})
		}
		compactT3WalkStructuralDivergences(goChild, goLang, cChild, nextPath, out)
	}
}

func compactT3GoNodeType(node *gotreesitter.Node, lang *gotreesitter.Language) string {
	if node == nil || lang == nil {
		return ""
	}
	if typ := node.Type(lang); typ != "\\0" && typ != "\x00" {
		return typ
	}
	return ""
}

func compactT3NodeTypeOrFallback(goNode *gotreesitter.Node, goLang *gotreesitter.Language, cNode *sitter.Node) string {
	if goNode != nil && goLang != nil {
		if typ := compactT3GoNodeType(goNode, goLang); typ != "" {
			return typ
		}
	}
	if cNode != nil {
		if typ := cNode.Kind(); typ != "" {
			return typ
		}
	}
	return "?"
}

func compactT3RootPath(goNode *gotreesitter.Node, goLang *gotreesitter.Language, cNode *sitter.Node) string {
	return "/" + compactT3NodeTypeOrFallback(goNode, goLang, cNode)
}

func compactT3ChildPath(parentPath, typ string, index int) string {
	if typ == "" {
		typ = "?"
	}
	return fmt.Sprintf("%s/%s[%d]", parentPath, typ, index)
}
