package engine_test

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// commentReuseInterval is one controlled reuse event: the symbol reused and
// the byte interval it covered in the old source.
type commentReuseInterval struct {
	symbol     string
	start, end uint32
}

// occurrenceReused reports whether events prove the occurrence at
// [start,end) with the given symbol was reused, either directly (an event for
// the symbol over exactly that interval) or as part of a reused ancestor
// whose interval strictly contains it. A disjoint or partially overlapping
// event, such as a reused unrelated declaration, does not prove it.
func occurrenceReused(events []commentReuseInterval, start, end uint32, symbol string) bool {
	for _, e := range events {
		if e.start > start || e.end < end {
			continue
		}
		if e.symbol == symbol && e.start == start && e.end == end {
			return true
		}
		if e.start < start || e.end > end {
			return true // reused ancestor containing the occurrence
		}
	}
	return false
}

func commentReuseSymbolSeen(msgs []string, symbols map[string]bool) bool {
	for _, m := range msgs {
		if strings.HasPrefix(m, "reuse_node symbol:") && symbols[strings.TrimPrefix(m, "reuse_node symbol:")] {
			return true
		}
	}
	return false
}

// TestCommentReuseRequiresOccurrence proves the unchanged "// keep" comment
// itself was reused in the same-symbol-dirty edit, not merely that some
// other subtree was reused (the aggregate ReusedSubtrees count alone cannot
// distinguish those). The comment leaf is inline, so an equal encoded handle
// by itself is not proof: the test also requires a reuse event (C/parser.c:753
// ts_parser__reuse_node, logged as reuse_node) for the comment symbol or
// one of its ancestors, at the same location, with the retained handle.
func TestCommentReuseRequiresOccurrence(t *testing.T) {
	// Controlled events: an unrelated declaration must not satisfy the check;
	// a direct comment event and a containing ancestor must.
	const keepStart, keepEnd = uint32(27), uint32(34)
	for _, tc := range []struct {
		name   string
		events []commentReuseInterval
		want   bool
	}{
		{"unrelated declaration only", []commentReuseInterval{{symbol: "var_declaration", start: 17, end: 26}}, false},
		{"direct comment event", []commentReuseInterval{{symbol: "comment", start: keepStart, end: keepEnd}}, true},
		{"reused ancestor", []commentReuseInterval{{symbol: "source_file", start: 0, end: 43}}, true},
		{"partial overlap", []commentReuseInterval{{symbol: "comment", start: 30, end: 40}}, false},
		{"no events", nil, false},
	} {
		if got := occurrenceReused(tc.events, keepStart, keepEnd, "comment"); got != tc.want {
			t.Errorf("%s: occurrenceReused = %t, want %t", tc.name, got, tc.want)
		}
	}

	before := "package p\n// old\nvar x = 1\n// keep\nvar y = 2\n"
	after := "package p\n// new\nvar x = 1\n// keep\nvar y = 2\n"
	lang := grammars.DetectLanguageByName("go").Language()
	parser := gts.NewParser(lang)
	old, err := parser.Parse([]byte(before))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Release()
	findComment := func(root *gts.Node, text string, src []byte) *gts.Node {
		var visit func(*gts.Node) *gts.Node
		visit = func(n *gts.Node) *gts.Node {
			if n == nil {
				return nil
			}
			if n.IsExtra() && n.Text(src) == text {
				return n
			}
			for i := 0; i < n.ChildCount(); i++ {
				if found := visit(n.Child(i)); found != nil {
					return found
				}
			}
			return nil
		}
		return visit(root)
	}
	beforeKeep := findComment(old.RootNode(), "// keep", []byte(before))
	if beforeKeep == nil {
		t.Fatal("missing original unchanged comment")
	}
	beforeHandle, _, beforeOK := CcoreTestNodeCoreHandle(beforeKeep)
	if !beforeOK {
		t.Fatal("original unchanged comment has no core handle")
	}
	ancestorSymbols := map[string]bool{beforeKeep.Type(lang): true}
	for p := beforeKeep.Parent(); p != nil; p = p.Parent() {
		ancestorSymbols[p.Type(lang)] = true
	}
	// "// old" -> "// new" at bytes 13..16, length preserving, so the
	// unchanged comment keeps its offset.
	edit := gts.InputEdit{StartByte: 13, OldEndByte: 16, NewEndByte: 16,
		StartPoint: gts.Point{Row: 1, Column: 3}, OldEndPoint: gts.Point{Row: 1, Column: 6}, NewEndPoint: gts.Point{Row: 1, Column: 6}}
	old.Edit(edit)
	var logs []string
	parser.SetLogger(func(kind gts.ParserLogType, msg string) {
		logs = append(logs, msg)
	})
	next, profile, err := parser.ParseIncrementalProfiled([]byte(after), old)
	parser.SetLogger(nil)
	if err != nil {
		t.Fatal(err)
	}
	if next != old {
		defer next.Release()
	}
	fresh, err := gts.NewParser(lang).Parse([]byte(after))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Release()
	if next.RootNode().SExpr(lang) != fresh.RootNode().SExpr(lang) {
		t.Fatal("incremental result differs from fresh")
	}
	afterKeep := findComment(next.RootNode(), "// keep", []byte(after))
	if afterKeep == nil {
		t.Fatal("unchanged comment missing after edit")
	}
	afterHandle, _, afterOK := CcoreTestNodeCoreHandle(afterKeep)
	if !afterOK {
		t.Fatal("reparsed unchanged comment has no core handle")
	}
	if afterHandle != beforeHandle || afterKeep.StartByte() != beforeKeep.StartByte() || afterKeep.EndByte() != beforeKeep.EndByte() {
		t.Fatalf("unchanged comment occurrence changed: handle %x->%x span [%d,%d)->[%d,%d)",
			beforeHandle, afterHandle, beforeKeep.StartByte(), beforeKeep.EndByte(), afterKeep.StartByte(), afterKeep.EndByte())
	}
	if !commentReuseSymbolSeen(logs, ancestorSymbols) {
		t.Fatalf("no reuse event for the unchanged comment or an ancestor %v; logs=%v", ancestorSymbols, logs)
	}
	// The aggregate count is kept as a separate, weaker assertion.
	if profile.ReusedSubtrees == 0 {
		t.Fatal("unchanged comment subtree was not reused")
	}
	t.Logf("reused_subtrees=%d reused_bytes=%d handle=%x", profile.ReusedSubtrees, profile.ReusedBytes, afterHandle)
}
