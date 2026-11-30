//go:build !grammar_subset || grammar_subset_go

package grammars

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"

	"github.com/odvcencio/gotreesitter"
)

// The pinned DFA can recover a hidden missing terminator after a complete Go
// declaration at EOF. The Go token source emits the implicit semicolon at
// its original zero-width position, including after a trailing line comment.
func retryGoFinalDeclaration(ctx context.Context, src []byte, tree *gotreesitter.Tree, parse func([]byte, gotreesitter.TokenSource) (*gotreesitter.Tree, error)) (*gotreesitter.Tree, error) {
	if len(src) == 0 || src[len(src)-1] == '\n' || tree == nil || !tree.RootNode().HasError() || tree.ParseStopReason() != gotreesitter.ParseStopAccepted {
		return tree, nil
	}
	root := tree.RootNode()
	if root.Type(tree.Language()) != "source_file" || root.EndByte() != uint32(len(src)) {
		return tree, nil
	}
	for i := 0; i < root.ChildCount(); i++ {
		if root.Child(i).HasError() {
			return tree, nil
		}
	}
	positions := token.NewFileSet()
	file, err := parser.ParseFile(positions, "", src, parser.SkipObjectResolution)
	if err != nil || len(file.Decls) == 0 {
		return tree, nil
	}
	last, ok := file.Decls[len(file.Decls)-1].(*ast.GenDecl)
	if !ok || last.Tok == token.IMPORT {
		return tree, nil
	}
	// A physical newline after the declaration has already supplied its semicolon.
	end := positions.PositionFor(last.End(), false).Offset
	if bytes.IndexByte(src[end:], '\n') >= 0 {
		return tree, nil
	}
	if err := ctx.Err(); err != nil {
		return tree, err
	}
	ts, err := NewGoTokenSource(src, tree.Language())
	if err != nil {
		return tree, nil
	}
	retry, err := parse(src, ts)
	if retry != nil && retry.ParseStopReason() == gotreesitter.ParseStopCancelled {
		tree.Release()
		return retry, err
	}
	if err != nil || retry == nil || retry.ParseStoppedEarly() || retry.RootNode().HasErrorOrMissing() || retry.RootNode().EndByte() != uint32(len(src)) {
		retry.Release()
		return tree, nil
	}
	tree.Release()
	return retry, nil
}
