package parse_test

import (
	"bytes"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestScalaIncrementalScannerCertification(t *testing.T) {
	source := []byte(`object First:
  def one = 1

object Second:
  def two = 2

object Third:
  def three = 3
`)
	offset := bytes.Index(source, []byte("two = 2")) + len("two = ")
	if offset < len("two = ") {
		t.Fatal("Scala edit site is missing")
	}
	edited := make([]byte, 0, len(source))
	edited = append(edited, source[:offset]...)
	edited = append(edited, '4')
	edited = append(edited, source[offset+1:]...)
	_ = runScalaIncrementalCertification(t, source, edited, gts.InputEdit{
		StartByte:   uint32(offset),
		OldEndByte:  uint32(offset + 1),
		NewEndByte:  uint32(offset + 1),
		StartPoint:  pointForOffset(source, offset),
		OldEndPoint: pointForOffset(source, offset+1),
		NewEndPoint: pointForOffset(edited, offset+1),
	})
}

func TestScalaChangedWidthEditMatchesFresh(t *testing.T) {
	source := []byte("object First:\n  def one = 1\n\nobject Second:\n  def two = 2\n")
	offset := bytes.Index(source, []byte("two = 2")) + len("two = ")
	edited := make([]byte, 0, len(source)+1)
	edited = append(edited, source[:offset]...)
	edited = append(edited, '2', '0')
	edited = append(edited, source[offset+1:]...)
	_ = runScalaIncrementalCertification(t, source, edited, gts.InputEdit{
		StartByte:   uint32(offset),
		OldEndByte:  uint32(offset + 1),
		NewEndByte:  uint32(offset + 2),
		StartPoint:  pointForOffset(source, offset),
		OldEndPoint: pointForOffset(source, offset+1),
		NewEndPoint: pointForOffset(edited, offset+2),
	})
}

func TestScalaIncrementalScannerCleanAndRecoveryEdits(t *testing.T) {
	tests := []struct {
		name   string
		before string
		after  string
		start  int
		oldEnd int
		newEnd int
	}{
		{name: "delete final parenthesis", before: "((y)->)", after: "((y)->", start: 6, oldEnd: 7, newEnd: 6},
		{name: "insert final parenthesis", before: "((y)->", after: "((y)->)", start: 6, oldEnd: 6, newEnd: 7},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			before := []byte(test.before)
			after := []byte(test.after)
			_ = runScalaIncrementalCertification(t, before, after, gts.InputEdit{
				StartByte:   uint32(test.start),
				OldEndByte:  uint32(test.oldEnd),
				NewEndByte:  uint32(test.newEnd),
				StartPoint:  pointForOffset(before, test.start),
				OldEndPoint: pointForOffset(before, test.oldEnd),
				NewEndPoint: pointForOffset(after, test.newEnd),
			})
		})
	}
}

func TestScalaIncrementalRejectsForeignLanguageTree(t *testing.T) {
	first := grammars.ScalaLanguage()
	second, err := grammars.LoadLanguage("scala", grammars.BlobByName("scala"))
	if err != nil {
		t.Fatalf("load second Scala language: %v", err)
	}
	if first == second {
		t.Fatal("Scala language mismatch witness reused one pointer")
	}
	source := []byte("object A { def value = 1 }\n")
	edited := bytes.Replace(source, []byte("1"), []byte("20"), 1)
	oldTree, err := gts.NewParser(first).Parse(source)
	if err != nil {
		t.Fatalf("parse foreign old tree: %v", err)
	}
	defer oldTree.Release()
	offset := bytes.Index(source, []byte("1"))
	oldTree.Edit(gts.InputEdit{
		StartByte:   uint32(offset),
		OldEndByte:  uint32(offset + 1),
		NewEndByte:  uint32(offset + 2),
		StartPoint:  pointForOffset(source, offset),
		OldEndPoint: pointForOffset(source, offset+1),
		NewEndPoint: pointForOffset(edited, offset+2),
	})
	incremental, profile, err := gts.NewParser(second).ParseIncrementalProfiled(edited, oldTree)
	if err != nil {
		t.Fatalf("parse with foreign old tree: %v", err)
	}
	defer incremental.Release()
	if !profile.ReuseUnsupported || profile.OldTreeReuseRoute || profile.ReusedSubtrees != 0 || profile.ReusedBytes != 0 {
		t.Fatalf("foreign old tree did not fail closed: %+v", profile)
	}
	fresh, err := gts.NewParser(second).Parse(edited)
	if err != nil {
		t.Fatalf("fresh second-language parse: %v", err)
	}
	defer fresh.Release()
	requireIncrementalDeepTreeMatchesFresh(t, incremental, fresh, second)
}

func runScalaIncrementalCertification(
	t *testing.T,
	source []byte,
	edited []byte,
	edit gts.InputEdit,
) gts.IncrementalParseProfile {
	t.Helper()
	lang := grammars.ScalaLanguage()
	parser := gts.NewParser(lang)
	oldTree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("initial Scala parse: %v", err)
	}
	defer oldTree.Release()
	oldTree.Edit(edit)
	incremental, profile, err := parser.ParseIncrementalProfiled(edited, oldTree)
	if err != nil {
		t.Fatalf("incremental Scala parse: %v", err)
	}
	defer incremental.Release()
	freshParser := gts.NewParser(lang)
	fresh, err := freshParser.Parse(edited)
	if err != nil {
		t.Fatalf("fresh Scala parse: %v", err)
	}
	defer fresh.Release()
	if incremental.RootNode().SExpr(lang) != fresh.RootNode().SExpr(lang) {
		t.Fatalf("incremental Scala tree = %s\nfresh Scala tree = %s",
			incremental.RootNode().SExpr(lang), fresh.RootNode().SExpr(lang))
	}
	requireIncrementalDeepTreeMatchesFresh(t, incremental, fresh, lang)
	return profile
}
