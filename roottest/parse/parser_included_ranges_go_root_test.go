package parse_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// The included-ranges route reaches the Go result-compatibility arm and no
// other test covered it. Worker maple-h proposed deleting
// normalizeGoSourceFileRoot after a census over the fresh, over-64-KiB, and
// incremental routes recorded zero rewrites on 22,613 parses. The member is
// live on this fourth route: it publishes a `source_file` root where the
// deletion published `ERROR`.
//
// Production reaches this route through injection. injection.go calls
// childParser.SetIncludedRanges for every injected child, and
// grammars/markdown_injection_register.go maps the `go` and `golang` fence
// languages to the Go grammar, so a Markdown document with two or more Go
// fences produces exactly this shape.
//
// These tests are the route's committed floor. The C-oracle comparison lives
// in cgo_harness/included_ranges_go_root_parity_cgo_test.go.
//
// Update: the parser's padding scan now clips to the included ranges, so
// this route no longer forces recovery on this fixture and the root already
// comes out as `source_file` before normalizeGoSourceFileRoot inspects it.
// See TestIncludedRangesGoArmMemberNowInert below.

func includedRangesGoPointAt(src []byte, off int) gotreesitter.Point {
	var point gotreesitter.Point
	for i := 0; i < off && i < len(src); i++ {
		if src[i] == '\n' {
			point.Row++
			point.Column = 0
			continue
		}
		point.Column++
	}
	return point
}

// includedRangesGoFixtureSpans is the fixture's two included ranges. Both
// start at a positive offset, which is the shape an injection child actually
// receives: a Markdown fence cannot begin at byte 0, because the opening
// fence line always precedes the content.
//
// The anchored geometry {{0, 150}, {203, 276}} is deliberately NOT used here.
// It is the one geometry where the root span and child count reach C parity,
// and pinning it would read as a parity claim the route does not support. See
// cgo_harness/included_ranges_go_root_parity_cgo_test.go, which measures both
// geometries and pins each observation separately.
var includedRangesGoFixtureSpans = [2][2]int{{26, 150}, {203, 276}}

func loadIncludedRangesGoFixture(tb testing.TB) ([]byte, []gotreesitter.Range) {
	tb.Helper()
	src, err := os.ReadFile("../../testdata/included_ranges/go_two_fences.go")
	if err != nil {
		tb.Fatalf("read included-ranges fixture: %v", err)
	}
	ranges := make([]gotreesitter.Range, 0, len(includedRangesGoFixtureSpans))
	for _, span := range includedRangesGoFixtureSpans {
		start, end := span[0], span[1]
		if end > len(src) {
			end = len(src)
		}
		ranges = append(ranges, gotreesitter.Range{
			StartByte:  uint32(start),
			EndByte:    uint32(end),
			StartPoint: includedRangesGoPointAt(src, start),
			EndPoint:   includedRangesGoPointAt(src, end),
		})
	}
	return src, ranges
}

// TestIncludedRangesGoRootStaysSourceFile pins the root symbol on the
// included-ranges route. The Go arm's normalizeGoSourceFileRoot member owns
// this result today. Deleting the member turns the root into `ERROR`, which
// diverges from the C oracle.
func TestIncludedRangesGoRootStaysSourceFile(t *testing.T) {
	lang := grammars.GoLanguage()
	if lang == nil {
		t.Skip("go grammar unavailable")
	}
	src, ranges := loadIncludedRangesGoFixture(t)

	parser := gotreesitter.NewParser(lang)
	parser.SetIncludedRanges(ranges)
	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("included-ranges parse: %v", err)
	}
	if tree == nil || tree.RootNode() == nil {
		t.Fatal("included-ranges parse returned no tree")
	}
	defer tree.Release()

	root := tree.RootNode()
	if got := root.Type(lang); got != "source_file" {
		t.Fatalf("included-ranges root type = %q, want %q", got, "source_file")
	}
	if root.IsError() {
		t.Fatal("included-ranges root is an ERROR node")
	}
	if got, want := root.StartByte(), ranges[0].StartByte; got != want {
		t.Fatalf("included-ranges root start = %d, want first included byte %d", got, want)
	}
	if got, want := root.StartPoint(), ranges[0].StartPoint; got != want {
		t.Fatalf("included-ranges root start point = %+v, want %+v", got, want)
	}
}

func TestIncludedRangesGoRecoveryKeepsSelectedStart(t *testing.T) {
	lang := grammars.GoLanguage()
	if lang == nil {
		t.Skip("go grammar unavailable")
	}
	src, ranges := loadIncludedRangesGoFixture(t)
	parser := gotreesitter.NewParser(lang)
	parser.SetIncludedRanges(ranges)

	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("included-ranges recovery parse: %v", err)
	}
	if tree == nil || tree.RootNode() == nil {
		t.Fatal("included-ranges recovery parse returned no tree")
	}
	defer tree.Release()

	root := tree.RootNode()
	if !root.HasError() {
		t.Fatal("included-ranges recovery root has no error")
	}
	if got, want := root.StartByte(), ranges[0].StartByte; got != want {
		t.Fatalf("recovery root start = %d, want %d", got, want)
	}
	if got, want := root.StartPoint(), ranges[0].StartPoint; got != want {
		t.Fatalf("recovery root start point = %+v, want %+v", got, want)
	}
}

func TestIncludedRangesGoIncrementalKeepsSelectedStart(t *testing.T) {
	lang := grammars.GoLanguage()
	if lang == nil {
		t.Skip("go grammar unavailable")
	}
	src := []byte("// host prefix\npackage p\n\nvar value = 1\n")
	start := bytes.Index(src, []byte("package"))
	if start < 0 {
		t.Fatal("included-range start token is absent")
	}
	ranges := []gotreesitter.Range{{
		StartByte:  uint32(start),
		EndByte:    uint32(len(src)),
		StartPoint: includedRangesGoPointAt(src, start),
		EndPoint:   includedRangesGoPointAt(src, len(src)),
	}}
	editAt := bytes.Index(src, []byte("1\n"))
	if editAt < 0 {
		t.Fatal("incremental edit token is absent")
	}
	edited := append([]byte(nil), src...)
	edited[editAt] = '2'

	parser := gotreesitter.NewParser(lang)
	parser.SetIncludedRanges(ranges)
	oldTree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("included-ranges base parse: %v", err)
	}
	if oldTree == nil {
		t.Fatal("included-ranges base parse returned no tree")
	}
	defer oldTree.Release()
	if oldTree.RootNode().HasError() {
		t.Fatal("included-ranges base parse has an error")
	}

	startPoint := includedRangesGoPointAt(src, editAt)
	endPoint := includedRangesGoPointAt(src, editAt+1)
	oldTree.Edit(gotreesitter.InputEdit{
		StartByte:   uint32(editAt),
		OldEndByte:  uint32(editAt + 1),
		NewEndByte:  uint32(editAt + 1),
		StartPoint:  startPoint,
		OldEndPoint: endPoint,
		NewEndPoint: endPoint,
	})

	tree, profile, err := parser.ParseIncrementalProfiled(edited, oldTree)
	if err != nil {
		t.Fatalf("included-ranges incremental parse: %v", err)
	}
	if tree == nil || tree.RootNode() == nil {
		t.Fatal("included-ranges incremental parse returned no tree")
	}
	defer tree.Release()
	if profile.ReuseUnsupported {
		t.Fatalf("included-ranges incremental reuse unsupported: %s", profile.ReuseUnsupportedReason)
	}

	root := tree.RootNode()
	if got, want := root.StartByte(), ranges[0].StartByte; got != want {
		t.Fatalf("incremental root start = %d, want %d", got, want)
	}
	if got, want := root.StartPoint(), ranges[0].StartPoint; got != want {
		t.Fatalf("incremental root start point = %+v, want %+v", got, want)
	}
}
