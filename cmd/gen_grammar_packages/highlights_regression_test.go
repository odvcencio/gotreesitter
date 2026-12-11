package main

import "testing"

func TestResolveHighlightQueriesUnterminatedString(t *testing.T) {
	entries := []rawHighlightEntry{
		{name: "parent", rawQuery: `(a) "abc`},
		{name: "child", rawQuery: `(child) @x`, inheritHighlights: "parent"},
	}
	got := resolveHighlightQueries(entries, nil, map[string][]string{"child": {"module_name"}})
	if got["parent"] == "" {
		t.Fatal("parent query missing from resolved map")
	}
}
