package parse_test

import (
	"context"
	"os"
	"testing"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/d8replay"
)

// This target compares fresh and incremental Go parses. A
// pinned-C replay is required before accepting any error-tree divergence.
func FuzzTokenInvariantTypeScriptNumericFreshParity(f *testing.F) {
	contexts := [][2]string{
		{"const n = ", ";\n"},
		{"type N = Box<Box<", ">>;\n"},
		{"foo<", ">(2);\n"},
		{"const n = <number>", ";\n"},
		{"const n = ", " >> 2;\n"},
		{"class C { get x() { return ", "; } set x(v: number) {} }\n"},
		{"const n = (", " as number);\n"},
		{"type N = ", ";\n"},
	}
	language := grammars.TypescriptLanguage()
	for _, seed := range []struct {
		spelling                     string
		context, offset, replacement uint8
	}{
		{"1", 0, 0, '2'}, {"1.5", 1, 2, '6'}, {"1e1", 2, 2, '2'},
		{"0x1", 3, 2, '2'}, {"8", 4, 0, '9'}, {"0.5", 5, 2, '6'},
		{"1_000", 6, 4, '1'}, {"0b1", 7, 2, '0'},
		{"0b1", 0, 2, '2'}, {"1e1", 0, 2, '+'}, {"1e+", 0, 2, '1'},
	} {
		f.Add([]byte(seed.spelling), seed.context, seed.offset, seed.replacement)
	}
	f.Fuzz(func(t *testing.T, spelling []byte, contextIndex, offset, replacement uint8) {
		if len(spelling) == 0 || len(spelling) > 16 || int(offset) >= len(spelling) {
			t.Skip("outside the bounded edit domain")
		}
		frame := contexts[int(contextIndex)%len(contexts)]
		source := []byte(frame[0] + string(spelling) + frame[1])
		position := len(frame[0]) + int(offset)
		edited := append([]byte(nil), source...)
		edited[position] = replacement
		edit := gts.InputEdit{
			StartByte: uint32(position), OldEndByte: uint32(position + 1), NewEndByte: uint32(position + 1),
			StartPoint: pointForOffset(source, position), OldEndPoint: pointForOffset(source, position+1), NewEndPoint: pointForOffset(edited, position+1),
		}
		oracleParser := gts.NewParser(language)
		initial, err := oracleParser.Parse(source)
		if err != nil || initial == nil {
			t.Fatalf("initial oracle: %v", err)
		}
		initialErr := initial.RootNode().HasError()
		initial.Release()
		fresh, err := oracleParser.Parse(edited)
		if err != nil || fresh == nil {
			t.Fatalf("fresh oracle: %v", err)
		}
		defer fresh.Release()
		freshErr := fresh.RootNode().HasError()
		want, err := benchfixtures.InspectGoTree(fresh.RootNode(), language)
		if err != nil {
			t.Fatal(err)
		}

		parser := gts.NewParser(language)
		old, err := parser.Parse(source)
		if err != nil || old == nil {
			t.Fatalf("initial: %v", err)
		}
		defer old.Release()
		oldErr := old.RootNode().HasError()
		if oldErr != initialErr {
			t.Fatalf("initial error disagreement source=%q fresh=%t incremental-parser=%t", source, initialErr, oldErr)
		}
		old.Edit(edit)
		next, _, err := parser.ParseIncrementalProfiled(edited, old)
		if err != nil || next == nil {
			t.Fatalf("incremental: %v", err)
		}
		if next != old {
			defer next.Release()
		}
		root := next.RootNode()
		actual, err := benchfixtures.InspectGoTree(root, language)
		if err != nil {
			t.Fatal(err)
		}
		worker := os.Getenv("GTS_ADMISSION_C_ORACLE")
		// Exercise the worker on a malformed edit and its repair even when
		// their Go routes agree. Other inputs pay for replay only on a split.
		probe := contextIndex == 0 && offset == 2 &&
			(string(spelling) == "1e1" && replacement == '+' || string(spelling) == "1e+" && replacement == '1')
		if actual.SHA256 == want.SHA256 && !(worker != "" && probe) {
			return
		}
		errors, missing := incrGateTreeStats(root)
		fullSpan := root.StartByte() == fresh.RootNode().StartByte() &&
			int(root.EndByte()) == len(edited) && int(fresh.RootNode().EndByte()) == len(edited)
		if worker == "" || !incrGateAllowD8ErrorSplit(
			incrGateErrReuseActive(language, next), oldErr, freshErr,
			errors > 0 || missing > 0, root.HasError(), fullSpan,
			(root.IsError() || root.Type(language) == "ERROR") && !root.HasError(),
		) {
			t.Fatalf("source=%q edited=%q incremental=%s fresh=%s", source, edited, root.SExpr(language), fresh.RootNode().SExpr(language))
		}
		request := d8replay.Request{
			Language: "typescript", Initial: source,
			Steps: []benchfixtures.EditStep{{Source: edited, Edit: edit}},
			Checks: []d8replay.Check{{
				Step: 1, Fresh: d8replay.GoTree(fresh, want.SHA256), Incremental: d8replay.GoTree(next, actual.SHA256),
			}},
		}
		// The fuzz worker aborts after ten seconds on a single input.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := request.Verify(ctx, worker, repoRootPath("cgo_harness")); err != nil {
			t.Fatalf("pinned C replay source=%q edited=%q: %v", source, edited, err)
		}
		t.Logf("verified TypeScript numeric edit against pinned C: %q -> %q", spelling, edited[len(frame[0]):len(frame[0])+len(spelling)])
	})
}
