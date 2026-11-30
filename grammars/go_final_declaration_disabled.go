//go:build grammar_subset && !grammar_subset_go

package grammars

import (
	"context"
	"github.com/odvcencio/gotreesitter"
)

func retryGoFinalDeclaration(ctx context.Context, src []byte, tree *gotreesitter.Tree, parse func([]byte, gotreesitter.TokenSource) (*gotreesitter.Tree, error)) (*gotreesitter.Tree, error) {
	return tree, nil
}
