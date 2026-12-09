//go:build !grammar_subset

package grammars

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

func TestGoGenericMethodParsesClean(t *testing.T) {
	lang := GoLanguage()
	parser := gts.NewParser(lang)

	cases := []struct {
		name           string
		src            string
		wantName       string
		wantTypeParams bool
		wantBody       bool
	}{
		{
			name: "single_type_parameter",
			src: `package main

import "cmp"

type S struct{}

func (s *S) Sort[K cmp.Ordered](f func(K, K) bool) {}
`,
			wantName:       "Sort",
			wantTypeParams: true,
			wantBody:       true,
		},
		{
			name: "generic_receiver_multiple_params_and_union_constraint",
			src: `package main

type Map[K comparable, V any] struct{}

func (m *Map[K, V]) Transform[U any, W ~int | ~string](fn func(V) U) (W, error) {
	var z W
	return z, nil
}
`,
			wantName:       "Transform",
			wantTypeParams: true,
			wantBody:       true,
		},
		{
			name: "bodyless_generic_method",
			src: `package main

type S struct{}

func (s *S) Extern[T any](x T) T
`,
			wantName:       "Extern",
			wantTypeParams: true,
			wantBody:       false,
		},
		{
			name: "non_generic_method",
			src: `package main

type S struct{}

func (s *S) Len() int { return 0 }
`,
			wantName:       "Len",
			wantTypeParams: false,
			wantBody:       true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			tree, err := parser.Parse(src)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			defer tree.Release()

			root := tree.RootNode()
			if root.HasError() {
				t.Fatalf("expected clean parse, got errors in:\n%s", root.SExpr(lang))
			}

			var method *gts.Node
			for i := 0; i < root.NamedChildCount(); i++ {
				child := root.NamedChild(i)
				if child.Type(lang) == "method_declaration" {
					method = child
					break
				}
			}
			if method == nil {
				t.Fatalf("missing method_declaration in %s", root.SExpr(lang))
			}
			if recv := method.ChildByFieldName("receiver", lang); recv == nil || recv.Type(lang) != "parameter_list" {
				t.Fatalf("receiver = %v, want parameter_list", recv)
			}
			nameNode := method.ChildByFieldName("name", lang)
			if nameNode == nil || nameNode.Text(src) != tc.wantName {
				t.Fatalf("name = %v, want %q", nameNode, tc.wantName)
			}
			typeParams := method.ChildByFieldName("type_parameters", lang)
			if tc.wantTypeParams {
				if typeParams == nil || typeParams.Type(lang) != "type_parameter_list" {
					t.Fatalf("type_parameters = %v, want type_parameter_list in %s", typeParams, method.SExpr(lang))
				}
			} else if typeParams != nil {
				t.Fatalf("unexpected type_parameters %v in non-generic method", typeParams.SExpr(lang))
			}
			if params := method.ChildByFieldName("parameters", lang); params == nil || params.Type(lang) != "parameter_list" {
				t.Fatalf("parameters = %v, want parameter_list", params)
			}
			body := method.ChildByFieldName("body", lang)
			if tc.wantBody && (body == nil || body.Type(lang) != "block") {
				t.Fatalf("body = %v, want block", body)
			}
			if !tc.wantBody && body != nil {
				t.Fatalf("unexpected body %v on bodyless declaration", body.SExpr(lang))
			}
		})
	}

	t.Run("incremental_reuse_with_generic_methods", func(t *testing.T) {
		src := []byte(`package main

import "cmp"

type S struct{}

func (s *S) Sort[K cmp.Ordered](f func(K, K) bool) {
	_ = f
}

func helper() int {
	return 1
}
`)
		for _, receipt := range retiredDispatchRouteReceipts(t, lang, src) {
			if receipt.tree.RootNode().HasError() {
				t.Fatalf("%s returned error tree: %s", receipt.name, receipt.tree.RootNode().SExpr(lang))
			}
			if receipt.name == "incremental" {
				profile := receipt.incrementalProfile
				if !profile.OldTreeReuseRoute || profile.ReusedSubtrees == 0 || profile.ReusedBytes == 0 {
					t.Fatalf("incremental route did not reuse the old tree: %+v", profile)
				}
			}
		}
	})
}
