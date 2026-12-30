package ccore_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// TestBurstExecStats verifies BurstExec matches the reference Go DFA scanner
// with local==false (the active burst_exec path) and reports calls,
// tokens_per_call, reds_per_call, seed yields, and stop-code histogram.
func TestBurstExecStats(t *testing.T) {
	var calls, tokens, shifts, reds, seedYields uint64
	var stopHist [8]uint64
	restore := ccore.SetBurstExecStatsHookForTest(func(ctrl [20]uint64) {
		calls++
		tokens += ctrl[9]
		shifts += ctrl[10]
		reds += ctrl[11]
		if ctrl[16] == ctrl[1] && ctrl[15] != 0 {
			seedYields++
		}
		if ctrl[17] < uint64(len(stopHist)) {
			stopHist[ctrl[17]]++
		}
	})
	defer restore()

	for _, name := range []string{"go", "c", "cpp", "rust", "json", "ini", "python", "typescript"} {
		lang := grammars.DetectLanguageByName(name).Language()
		cfg, err := bind.Config(lang)
		if err != nil {
			t.Fatal(err)
		}
		p, err := ccore.NewParser(cfg)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := bind.New(lang)
		if err != nil {
			t.Fatal(err)
		}
		real, err := os.ReadFile(filepath.Join("..", "benchfixtures", "testdata", "real", name))
		if err != nil || len(real) == 0 {
			t.Fatalf("%s real sample: %v (%d bytes)", name, err, len(real))
		}
		calls, tokens, shifts, reds, seedYields = 0, 0, 0, 0, 0
		stopHist = [8]uint64{}
		scan := ccore.NewTableScan(cfg.Tables, real)
		got, stop := p.Parse(real)
		want, why := ref.ParseWithScan(real, nil, scan)
		if got == nil || want == nil || stop != "" || why != "" {
			t.Fatalf("%s stopped: %q / %q", name, stop, why)
		}
		gh, gn := p.Records(got, nil)
		wh, wn := ref.Records(want, nil)
		if gh != wh || gn != wn || gn == 0 || p.Digest(got) != ref.Digest(want) || p.ArenaDigest(got) != ref.ArenaDigest(want) ||
			p.Stats() != ref.Stats() || p.Operations() != ref.Operations() || p.FastReductions() != ref.FastReductions() {
			t.Fatalf("%s mismatch: records %x/%d vs %x/%d, stats %+v vs %+v, ops %d vs %d, fastReds %d vs %d",
				name, gh, gn, wh, wn, p.Stats(), ref.Stats(), p.Operations(), ref.Operations(), p.FastReductions(), ref.FastReductions())
		}
		got.Release()
		want.Release()
		if calls > 0 {
			t.Logf("%s: calls=%d tokens=%.2f/call shifts=%.2f/call reds=%.2f/call seed_yields=%d stops=[eof=%d lex=%d cap=%d action=%d special=%d invalid=%d]",
				name, calls, float64(tokens)/float64(calls), float64(shifts)/float64(calls), float64(reds)/float64(calls), seedYields,
				stopHist[1], stopHist[2], stopHist[3], stopHist[4], stopHist[5], stopHist[6])
		} else {
			t.Logf("%s: calls=0 (no pure-DFA burst_exec entries)", name)
		}
	}

	// Also measure the 500-function Go workload matching BenchmarkGoParseFullDFA.
	goLang := grammars.DetectLanguageByName("go").Language()
	goCfg, err := bind.Config(goLang)
	if err != nil {
		t.Fatal(err)
	}
	gp, err := ccore.NewParser(goCfg)
	if err != nil {
		t.Fatal(err)
	}
	gref, err := bind.New(goLang)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("package main\n\n")
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&b, "func f%d() int { v := %d; return v }\n", i, i)
	}
	goFull := []byte(b.String())
	calls, tokens, shifts, reds, seedYields = 0, 0, 0, 0, 0
	stopHist = [8]uint64{}
	got, stop := gp.Parse(goFull)
	want, why := gref.ParseWithScan(goFull, nil, ccore.NewTableScan(goCfg.Tables, goFull))
	if got == nil || want == nil || stop != "" || why != "" {
		t.Fatalf("go_full stopped: %q / %q", stop, why)
	}
	gh, gn := gp.Records(got, nil)
	wh, wn := gref.Records(want, nil)
	if gh != wh || gn != wn || gp.Digest(got) != gref.Digest(want) || gp.ArenaDigest(got) != gref.ArenaDigest(want) ||
		gp.Stats() != gref.Stats() || gp.Operations() != gref.Operations() || gp.FastReductions() != gref.FastReductions() {
		t.Fatalf("go_full mismatch: records %x/%d vs %x/%d, stats %+v vs %+v", gh, gn, wh, wn, gp.Stats(), gref.Stats())
	}
	got.Release()
	want.Release()
	t.Logf("go_full(500): calls=%d tokens=%.2f/call shifts=%.2f/call reds=%.2f/call seed_yields=%d stops=[eof=%d lex=%d cap=%d action=%d special=%d invalid=%d]",
		calls, float64(tokens)/float64(calls), float64(shifts)/float64(calls), float64(reds)/float64(calls), seedYields,
		stopHist[1], stopHist[2], stopHist[3], stopHist[4], stopHist[5], stopHist[6])
}
