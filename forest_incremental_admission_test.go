package gotreesitter_test

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// byteToPoint computes the (row, column) for a byte offset, matching the
// tree-sitter convention (row = newlines before off, column = bytes since the
// last newline).
func byteToPoint(src []byte, off int) gts.Point {
	row, col := 0, 0
	for i := 0; i < off && i < len(src); i++ {
		if src[i] == '\n' {
			row++
			col = 0
		} else {
			col++
		}
	}
	return gts.Point{Row: uint32(row), Column: uint32(col)}
}

type forestEdit struct {
	desc   string
	edited []byte
	inEdit gts.InputEdit
}

func replaceEdit(src []byte, p int) forestEdit {
	nb := byte('z')
	if src[p] == 'z' {
		nb = 'q'
	}
	ed := append([]byte(nil), src...)
	ed[p] = nb
	return forestEdit{"replace", ed, gts.InputEdit{
		StartByte: uint32(p), OldEndByte: uint32(p + 1), NewEndByte: uint32(p + 1),
		StartPoint: byteToPoint(src, p), OldEndPoint: byteToPoint(src, p+1), NewEndPoint: byteToPoint(ed, p+1),
	}}
}

func insertEdit(src []byte, p int) forestEdit {
	ed := make([]byte, 0, len(src)+1)
	ed = append(ed, src[:p]...)
	ed = append(ed, 'x')
	ed = append(ed, src[p:]...)
	return forestEdit{"insert", ed, gts.InputEdit{
		StartByte: uint32(p), OldEndByte: uint32(p), NewEndByte: uint32(p + 1),
		StartPoint: byteToPoint(src, p), OldEndPoint: byteToPoint(src, p), NewEndPoint: byteToPoint(ed, p+1),
	}}
}

func deleteEdit(src []byte, p int) forestEdit {
	ed := make([]byte, 0, len(src))
	ed = append(ed, src[:p]...)
	ed = append(ed, src[p+1:]...)
	return forestEdit{"delete", ed, gts.InputEdit{
		StartByte: uint32(p), OldEndByte: uint32(p + 1), NewEndByte: uint32(p),
		StartPoint: byteToPoint(src, p), OldEndPoint: byteToPoint(src, p+1), NewEndPoint: byteToPoint(ed, p),
	}}
}

type unavailableForestCheckpointScanner struct {
	gts.ExternalScanner
}

func (unavailableForestCheckpointScanner) Serialize(any, []byte) int { return 0 }

func (unavailableForestCheckpointScanner) SupportsIncrementalReuse() bool { return true }

func (unavailableForestCheckpointScanner) UsesExternalScannerCheckpoints() bool { return true }

func TestForestIncrementalStatelessAdmission(t *testing.T) {
	cases := []struct {
		name   string
		lang   func() *gts.Language
		prefix string
		suffix string
		line   func(int) string
	}{
		{name: "awk", lang: grammars.AwkLanguage, line: func(i int) string {
			return fmt.Sprintf("BEGIN { value_%06d = %d; print value_%06d }\n", i, i, i)
		}},
		{name: "kdl", lang: grammars.KdlLanguage, line: func(i int) string {
			return fmt.Sprintf("node_%06d value=%d\n", i, i)
		}},
		{name: "nix", lang: grammars.NixLanguage, prefix: "{\n", suffix: "}\n", line: func(i int) string {
			return fmt.Sprintf("value_%06d = %d;\n", i, i)
		}},
		{name: "squirrel", lang: grammars.SquirrelLanguage, line: func(i int) string {
			return fmt.Sprintf("local value_%06d = %d;\n", i, i)
		}},
		{name: "uxntal", lang: grammars.UxntalLanguage, line: func(i int) string {
			return fmt.Sprintf("@value_%06d BRK\n", i)
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plans := []struct {
				size      int
				positions []string
				classes   []statelessScannerEditClass
			}{
				{size: 4 << 10, positions: []string{"start", "middle", "end"}, classes: []statelessScannerEditClass{statelessScannerInsert, statelessScannerDelete, statelessScannerReplace}},
				{size: 137 << 10, positions: []string{"middle"}, classes: []statelessScannerEditClass{statelessScannerReplace}},
			}
			for _, plan := range plans {
				source, sites := makeStatelessScannerCertificationSource(plan.size, tc.prefix, tc.suffix, tc.line)
				for _, position := range plan.positions {
					var site int
					switch position {
					case "start":
						site = sites[1]
					case "middle":
						site = sites[len(sites)/2]
					case "end":
						site = sites[len(sites)-2]
					}
					for _, class := range plan.classes {
						edited, edit := applyStatelessScannerCertificationEdit(source, site, class)
						runForestIncrementalStatelessSample(t, tc.lang(), source, edited, edit)
					}
				}
			}
		})
	}
}

func runForestIncrementalStatelessSample(t *testing.T, lang *gts.Language, source, edited []byte, edit gts.InputEdit) {
	t.Helper()
	oldParser := gts.NewParser(lang)
	oldParser.SetAdmissionCandidateRoute(false)
	oldTree, err := oldParser.Parse(source)
	if err != nil {
		t.Fatalf("initial parse: %v", err)
	}
	defer oldTree.Release()
	requireCompleteParse(t, oldTree, source, lang, "initial forest admission")
	if !oldTree.ParseRuntime().ForestFastPath {
		t.Fatal("initial tree did not use the automatic forest route")
	}
	oldTree.Edit(edit)

	incrementalParser := gts.NewParser(lang)
	incrementalParser.SetAdmissionCandidateRoute(false)
	incremental, profile, err := incrementalParser.ParseIncrementalProfiled(edited, oldTree)
	if err != nil {
		t.Fatalf("incremental parse: %v", err)
	}
	defer incremental.Release()
	requireCompleteParse(t, incremental, edited, lang, "incremental forest admission")
	if profile.ReuseUnsupported || !profile.OldTreeReuseRoute || profile.ReusedSubtrees == 0 || profile.ReusedBytes == 0 {
		t.Fatalf("forest tree did not enter useful reuse: %+v", profile)
	}

	freshParser := gts.NewParser(lang)
	freshParser.SetAdmissionCandidateRoute(false)
	fresh, err := freshParser.Parse(edited)
	if err != nil {
		t.Fatalf("fresh parse: %v", err)
	}
	defer fresh.Release()
	requireCompleteParse(t, fresh, edited, lang, "fresh forest admission")
	requireIncrementalDeepTreeMatchesFresh(t, incremental, fresh, lang)
}

func TestForestIncrementalCheckpointAdmission(t *testing.T) {
	source := []byte(strings.Repeat("<section><custom-element>value</custom-element></section>\n", 96))
	middle := len(source) / 2
	valueOffset := bytes.Index(source[middle:], []byte("value"))
	if valueOffset < 0 {
		t.Fatal("checkpoint fixture has no middle edit site")
	}
	edit := insertEdit(source, middle+valueOffset)
	lang := grammars.HtmlLanguage()

	oldParser := gts.NewParser(lang)
	oldParser.SetAdmissionCandidateRoute(false)
	oldTree, ok := gts.ParseForestExperimentalForTest(oldParser, source)
	if !ok {
		_, _, reason, states := oldParser.ForestDeclineInfo()
		t.Fatalf("checkpoint forest parse declined: reason=%s states=%v", reason, states)
	}
	defer oldTree.Release()
	requireCompleteParse(t, oldTree, source, lang, "initial checkpoint forest admission")
	oldTree.Edit(edit.inEdit)

	incrementalParser := gts.NewParser(lang)
	incrementalParser.SetAdmissionCandidateRoute(false)
	incremental, profile, err := incrementalParser.ParseIncrementalProfiled(edit.edited, oldTree)
	if err != nil {
		t.Fatalf("checkpoint incremental parse: %v", err)
	}
	defer incremental.Release()
	requireCompleteParse(t, incremental, edit.edited, lang, "incremental checkpoint forest admission")
	if profile.ReuseUnsupported || !profile.OldTreeReuseRoute || profile.ReusedSubtrees == 0 || profile.ReusedBytes == 0 {
		t.Fatalf("checkpoint forest tree did not enter useful reuse: %+v", profile)
	}

	freshParser := gts.NewParser(lang)
	freshParser.SetAdmissionCandidateRoute(false)
	fresh, err := freshParser.Parse(edit.edited)
	if err != nil {
		t.Fatalf("checkpoint fresh parse: %v", err)
	}
	defer fresh.Release()
	requireCompleteParse(t, fresh, edit.edited, lang, "fresh checkpoint forest admission")
	requireIncrementalDeepTreeMatchesFresh(t, incremental, fresh, lang)
}

func TestForestCheckpointAdmissionFailsClosedWithoutExactSnapshot(t *testing.T) {
	lang := *grammars.HtmlLanguage()
	lang.Name = "synthetic-unavailable-checkpoint"
	lang.ExternalScanner = unavailableForestCheckpointScanner{ExternalScanner: lang.ExternalScanner}

	parser := gts.NewParser(&lang)
	tree, ok := gts.ParseForestExperimentalForTest(parser, []byte("<div>value</div>"))
	if tree != nil {
		tree.Release()
	}
	if ok {
		t.Fatal("forest admitted a scanner boundary without an exact checkpoint")
	}
	_, _, reason, _ := parser.ForestDeclineInfo()
	if reason != "scanner_checkpoint_unavailable" {
		t.Fatalf("forest decline reason = %q, want scanner_checkpoint_unavailable", reason)
	}
}

func TestForestIncrementalOwnershipRegressionGo(t *testing.T) {
	source, err := os.ReadFile("testdata/incremental_gate/go_print.go")
	if err != nil {
		t.Fatal(err)
	}
	lang := grammars.GoLanguage()
	const sites = 10
	var edits []forestEdit
	for i := 1; i <= sites; i++ {
		at := i * len(source) / (sites + 2)
		edits = append(edits, replaceEdit(source, at), insertEdit(source, at), deleteEdit(source, at))
	}
	valid := 0
	for i, candidate := range edits {
		oldParser := gts.NewParser(lang)
		oldParser.SetAdmissionCandidateRoute(false)
		oldTree, ok := gts.ParseForestExperimentalForTest(oldParser, source)
		if !ok {
			_, _, reason, states := oldParser.ForestDeclineInfo()
			t.Fatalf("edit %d: forest declined: reason=%s states=%v", i, reason, states)
		}
		oldTree.Edit(candidate.inEdit)
		incrementalParser := gts.NewParser(lang)
		incrementalParser.SetAdmissionCandidateRoute(false)
		incremental, _, err := incrementalParser.ParseIncrementalProfiled(candidate.edited, oldTree)
		oldTree.Release()
		if err != nil {
			t.Fatalf("edit %d: incremental: %v", i, err)
		}
		freshParser := gts.NewParser(lang)
		freshParser.SetAdmissionCandidateRoute(false)
		fresh, err := freshParser.Parse(candidate.edited)
		if err != nil {
			incremental.Release()
			t.Fatalf("edit %d: fresh: %v", i, err)
		}
		if fresh.RootNode().HasError() || incremental.RootNode().HasError() {
			incremental.Release()
			fresh.Release()
			continue
		}
		valid++
		requireIncrementalDeepTreeMatchesFresh(t, incremental, fresh, lang)
		incremental.Release()
		fresh.Release()
	}
	if valid < 3 {
		t.Fatalf("only %d valid edits", valid)
	}
}
