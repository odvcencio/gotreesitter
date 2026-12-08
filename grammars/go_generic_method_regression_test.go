package grammars

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

func TestGoGenericMethodParsesClean(t *testing.T) {
	src := []byte(`package main

import "cmp"

type S struct{}

func (s *S) Sort[K cmp.Ordered](f func(K, K) bool) {}
`)
	lang := GoLanguage()
	parser := gts.NewParser(lang)
	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if tree.RootNode().HasError() {
		t.Errorf("expected clean parse, got errors in:\n%s", tree.RootNode().SExpr(lang))
	}
}
