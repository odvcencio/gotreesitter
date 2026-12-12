//go:build cgo && treesitter_c_parity

package cgoharness

// Benchmark dispatch (2033-6): BenchmarkCcore, BenchmarkCcoreSet and
// BenchmarkCcoreBigEdit all dispatch from one table built from
// ccoreBenchmarkArmDefinitions, keyed by definition label with a runner per
// configuration and operation. A definition without a runner, a duplicate
// label, or two labels sharing a configuration and operation is an error, so
// the identity tests check the table the benchmarks actually use.

import (
	"fmt"
	"testing"
	"time"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind/bindtest"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

type ccoreFreshRunner func(b *testing.B, gl *g.Language, cl *sitter.Language, src []byte)

type ccoreSetRunner func(b *testing.B, gl *g.Language, cl *sitter.Language, ins []ccoreInput)

type ccoreBigEditRunner func(b *testing.B, gl *g.Language, cl *sitter.Language, src, editedSrc []byte, e bindtest.Edit) (editNs, parseNs, relNs int64)

type ccoreBenchmarkDispatchTable struct {
	fresh   map[string]ccoreFreshRunner
	set     map[string]ccoreSetRunner
	bigEdit map[string]ccoreBigEditRunner
}

func ccoreBenchmarkDispatch(defs []ccoreBenchmarkArm) (*ccoreBenchmarkDispatchTable, error) {
	table := &ccoreBenchmarkDispatchTable{
		fresh:   map[string]ccoreFreshRunner{},
		set:     map[string]ccoreSetRunner{},
		bigEdit: map[string]ccoreBigEditRunner{},
	}
	seenLabels := map[string]bool{}
	seenConfig := map[string]string{}
	for _, arm := range defs {
		if seenLabels[arm.Label] {
			return nil, fmt.Errorf("duplicate benchmark arm label %q", arm.Label)
		}
		seenLabels[arm.Label] = true
		key := arm.Configuration + "|" + arm.Operation
		if prev, ok := seenConfig[key]; ok {
			return nil, fmt.Errorf("benchmark arms %q and %q share configuration and operation %q", prev, arm.Label, key)
		}
		seenConfig[key] = arm.Label
		switch arm.Operation {
		case "fresh", "fresh+walk", "fresh-paired-c":
			runner, err := ccoreFreshRunnerFor(arm)
			if err != nil {
				return nil, err
			}
			table.fresh[arm.Label] = runner
		case "fresh-set":
			runner, err := ccoreSetRunnerFor(arm)
			if err != nil {
				return nil, err
			}
			table.set[arm.Label] = runner
		case "incremental":
			runner, err := ccoreBigEditRunnerFor(arm)
			if err != nil {
				return nil, err
			}
			table.bigEdit[arm.Label] = runner
		default:
			return nil, fmt.Errorf("benchmark arm %q (%s) has no runner", arm.Label, key)
		}
	}
	return table, nil
}

func ccoreBenchmarkTable(b *testing.B) *ccoreBenchmarkDispatchTable {
	b.Helper()
	table, err := ccoreBenchmarkDispatch(ccoreBenchmarkArmDefinitions())
	if err != nil {
		b.Fatal(err)
	}
	return table
}

func ccoreFreshRunnerFor(arm ccoreBenchmarkArm) (ccoreFreshRunner, error) {
	switch arm.Configuration + "|" + arm.Operation {
	case "direct-core|fresh":
		return func(b *testing.B, gl *g.Language, _ *sitter.Language, src []byte) {
			ccoreBenchFreshCore(b, gl, src, false)
		}, nil
	case "direct-core|fresh+walk":
		return func(b *testing.B, gl *g.Language, _ *sitter.Language, src []byte) {
			ccoreBenchFreshCore(b, gl, src, true)
		}, nil
	case "direct-core|fresh-paired-c":
		return func(b *testing.B, gl *g.Language, cl *sitter.Language, src []byte) {
			sp := ccoreNew(gl)
			if stop := sp.Parse(src, nil); stop != "" {
				b.Skipf("spike stop %q", stop)
			}
			ccoreReleaseLast(sp)
			cp := sitter.NewParser()
			defer cp.Close()
			if err := cp.SetLanguage(cl); err != nil {
				b.Fatal(err)
			}
			ccorePairedFresh(b, sp, cp, src)
		}, nil
	case "public|fresh":
		return func(b *testing.B, gl *g.Language, _ *sitter.Language, src []byte) {
			p := g.NewParser(gl)
			if tree, err := p.Parse(src); err == nil {
				tree.Release()
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tree, err := p.Parse(src)
				if err != nil {
					b.Fatal(err)
				}
				tree.Release()
			}
		}, nil
	case "c|fresh":
		return func(b *testing.B, _ *g.Language, cl *sitter.Language, src []byte) {
			cp := sitter.NewParser()
			defer cp.Close()
			if err := cp.SetLanguage(cl); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tree := cp.Parse(src, nil)
				tree.Close()
			}
		}, nil
	}
	return nil, fmt.Errorf("benchmark arm %q (%s|%s) has no fresh runner", arm.Label, arm.Configuration, arm.Operation)
}

func ccoreBenchFreshCore(b *testing.B, gl *g.Language, src []byte, walk bool) {
	sp := ccoreNew(gl)
	if stop := sp.Parse(src, nil); stop != "" {
		b.Skipf("spike stop %q", stop)
	}
	sp.ReleaseLast()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sp.Parse(src, nil)
		if walk {
			sp.Walk()
		}
		sp.ReleaseLast()
	}
}

func ccoreSetRunnerFor(arm ccoreBenchmarkArm) (ccoreSetRunner, error) {
	switch arm.Configuration + "|" + arm.Operation {
	case "direct-core|fresh-set", "public|fresh-set", "c|fresh-set":
		configuration := arm.Configuration
		return func(b *testing.B, gl *g.Language, cl *sitter.Language, ins []ccoreInput) {
			ccoreBenchSet(b, gl, cl, ins, configuration)
		}, nil
	}
	return nil, fmt.Errorf("benchmark arm %q (%s|%s) has no set runner", arm.Label, arm.Configuration, arm.Operation)
}

func ccoreBenchSet(b *testing.B, gl *g.Language, cl *sitter.Language, ins []ccoreInput, configuration string) {
	sp := ccoreNew(gl)
	pp := g.NewParser(gl)
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cl); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, in := range ins {
			switch configuration {
			case "direct-core":
				sp.Parse(in.Src, nil)
				sp.ReleaseLast()
			case "public":
				if tree, err := pp.Parse(in.Src); err == nil {
					tree.Release()
				}
			case "c":
				cp.Parse(in.Src, nil).Close()
			}
		}
	}
	b.ReportMetric(float64(len(ins)), "parses/op")
}

func ccoreBigEditRunnerFor(arm ccoreBenchmarkArm) (ccoreBigEditRunner, error) {
	switch arm.Configuration + "|" + arm.Operation {
	case "direct-core|incremental":
		return ccoreBenchBigEditCore, nil
	case "public|incremental":
		return ccoreBenchBigEditPublic, nil
	case "c|incremental":
		return ccoreBenchBigEditC, nil
	}
	return nil, fmt.Errorf("benchmark arm %q (%s|%s) has no incremental runner", arm.Label, arm.Configuration, arm.Operation)
}

func ccoreBenchBigEditCore(b *testing.B, gl *g.Language, _ *sitter.Language, src, editedSrc []byte, e bindtest.Edit) (editNs, parseNs, relNs int64) {
	core := ccoreNew(gl)
	core.Parse(src, nil)
	base := core.Tree()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		t0 := time.Now()
		edited := core.Edit(base, e)
		t1 := time.Now()
		nt, _ := core.ParseIncremental(editedSrc, edited, nil)
		editNs += t1.Sub(t0).Nanoseconds()
		parseNs += time.Since(t1).Nanoseconds()
		b.StopTimer()
		r0 := time.Now()
		core.Release(nt)
		core.Release(edited)
		relNs += time.Since(r0).Nanoseconds()
		b.StartTimer()
	}
	return editNs, parseNs, relNs
}

func ccoreBenchBigEditPublic(b *testing.B, gl *g.Language, _ *sitter.Language, src, editedSrc []byte, e bindtest.Edit) (editNs, parseNs, relNs int64) {
	p := g.NewParser(gl)
	inputEdit := g.InputEdit{StartByte: e.StartByte, OldEndByte: e.OldEndByte, NewEndByte: e.NewEndByte,
		StartPoint:  g.Point{Row: e.StartRow, Column: e.StartCol},
		OldEndPoint: g.Point{Row: e.OldEndRow, Column: e.OldEndCol},
		NewEndPoint: g.Point{Row: e.NewEndRow, Column: e.NewEndCol}}
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		b.StopTimer()
		tree, err := p.Parse(src)
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		t0 := time.Now()
		tree.Edit(inputEdit)
		t1 := time.Now()
		nt, err := p.ParseIncremental(editedSrc, tree)
		if err != nil {
			b.Fatal(err)
		}
		editNs += t1.Sub(t0).Nanoseconds()
		parseNs += time.Since(t1).Nanoseconds()
		b.StopTimer()
		nt.Release()
		tree.Release()
		b.StartTimer()
	}
	return editNs, parseNs, relNs
}

func ccoreBenchBigEditC(b *testing.B, _ *g.Language, cl *sitter.Language, src, editedSrc []byte, e bindtest.Edit) (editNs, parseNs, relNs int64) {
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cl); err != nil {
		b.Fatal(err)
	}
	base := cp.Parse(src, nil)
	defer base.Close()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		b.StopTimer()
		ce := base.Clone()
		b.StartTimer()
		t0 := time.Now()
		ce.Edit(ccoreSitterEdit(&e))
		t1 := time.Now()
		nt := cp.Parse(editedSrc, ce)
		editNs += t1.Sub(t0).Nanoseconds()
		parseNs += time.Since(t1).Nanoseconds()
		b.StopTimer()
		nt.Close()
		ce.Close()
		b.StartTimer()
	}
	return editNs, parseNs, relNs
}
