// Command legacybaseline runs the pinned legacy engine of gotreesitter
// v0.59.0 (the last release that shipped it; the legacy engine was deleted
// in #1929) on the graduation gate's item 9 and item 10 workloads, so the
// candidate route can be compared against that fixed baseline instead of
// against itself.
//
// The grammar is loaded by name from v0.59.0's grammars package and parsed
// with a parser whose core route is off (SetAdmissionCandidateRoute(false)),
// exactly the legacy arm of v0.59.0's graduation gate. Before reporting any
// number the command checks v0.59.0's route counters (internal/ccore/bind,
// as gradServedBy did in the gate): if the core served any parse the command
// refuses to run (non-zero exit, a clear message, and no result line), so
// the baseline can never silently be the core.
//
// Modes (input files are written by the gate; see
// cgo_harness/graduation_gate_c_test.go):
//
//	legacybaseline rss -lang <name> -work fresh|edits1000 -source <file>
//	    [-source-name <name>] [-edits <file>]
//	    Runs the item 9 workload (one fresh parse, or the fresh parse plus
//	    1,000 prepared incremental edits from the GRAD_RSS_EDITS_FILE file),
//	    resetting the peak RSS after setup the way TestGraduationRSSChild
//	    does, and prints a GRADRSS arm=default line in the format
//	    scripts/graduation_gate.sh already parses, plus GRADPROG progress
//	    lines during edits1000.
//
//	legacybaseline time -lang <name> -source <file> -sites <file>
//	    [-seed <n> -order <comma labels>] [-rounds 20] [-size-kib <n>]
//	    Runs one seeded item 10 process: a warm-up, then one timed fresh
//	    parse and, per site, a timed edit+reparse in the gate-supplied
//	    -order permutation for -seed. Without -seed/-order it keeps the
//	    fixed rounds loop for compatibility. The sites file is JSON,
//	    {"sites":[{"label":"edit","text":"<base64>","edit":{...}}, ...]},
//	    where text is the edited source and edit an InputEdit in the JSON
//	    field names the gate writes. Per-seed timings are printed as
//	    GRADTIME label=<label> size_kib=<n> seed=<n> ms=<ms> lines (edit
//	    sites add edit_ms= and reparse_ms=), key=value fields in the form
//	    scripts/graduation_gate.sh's field parser reads.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

const baselineVersion = "v0.59.0"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "legacybaseline: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: legacybaseline rss|time [flags] (baseline=%s)", baselineVersion)
	}
	switch args[0] {
	case "rss":
		return runRSS(args[1:])
	case "time":
		return runTime(args[1:])
	default:
		return fmt.Errorf("unknown mode %q, want rss or time", args[0])
	}
}

// newLegacyParser loads a grammar by name from v0.59.0's grammars package
// and returns a parser with the core route off, as v0.59.0's gradDefault did.
func newLegacyParser(name string) (*g.Parser, error) {
	if name == "" {
		return nil, fmt.Errorf("missing -lang")
	}
	entry := grammars.DetectLanguageByName(name)
	if entry == nil {
		return nil, fmt.Errorf("unknown language %q in gotreesitter %s grammars", name, baselineVersion)
	}
	if entry.Language == nil {
		return nil, fmt.Errorf("language %q has no loader in gotreesitter %s", name, baselineVersion)
	}
	lang := entry.Language()
	if lang == nil {
		return nil, fmt.Errorf("language %q loader returned nil in gotreesitter %s", name, baselineVersion)
	}
	p := g.NewParser(lang)
	p.SetAdmissionCandidateRoute(false)
	return p, nil
}

func servedCounts() (fresh, incr int64) {
	_, f, i := bind.RouteCounters()
	return f, i
}

// servedDeltaError is the refusal rule: any core-served parse (a moved route
// counter) means this run is not the legacy engine.
func servedDeltaError(stage string, freshDelta, incrDelta int64) error {
	if freshDelta != 0 || incrDelta != 0 {
		return fmt.Errorf("refused: the core route served parses during %s (fresh delta %d, incremental delta %d); this is not the legacy baseline %s", stage, freshDelta, incrDelta, baselineVersion)
	}
	return nil
}

func checkNotServed(stage string, fresh0, incr0 int64) error {
	f, i := servedCounts()
	return servedDeltaError(stage, f-fresh0, i-incr0)
}

// ---- item 9 (peak RSS) ----

// rssHeadroom is how far above its size after setup the process heap may
// grow before the collector must run, as in TestGraduationRSSChild.
const rssHeadroom = 32 << 20

func procRSS() (peak, cur uint64, err error) {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, 0, err
	}
	found := 0
	for _, line := range strings.Split(string(b), "\n") {
		var v *uint64
		switch {
		case strings.HasPrefix(line, "VmHWM:"):
			v = &peak
		case strings.HasPrefix(line, "VmRSS:"):
			v = &cur
		default:
			continue
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			return 0, 0, fmt.Errorf("unreadable /proc/self/status line %q", line)
		}
		if _, err := fmt.Sscan(f[1], v); err != nil {
			return 0, 0, fmt.Errorf("unreadable /proc/self/status line %q: %v", line, err)
		}
		found++
	}
	if found != 2 {
		return 0, 0, fmt.Errorf("/proc/self/status has no VmHWM and VmRSS lines (Linux only)")
	}
	return peak, cur, nil
}

func clearPeakRSS() error {
	return os.WriteFile("/proc/self/clear_refs", []byte("5"), 0)
}

// resetPeakRSS mirrors gradResetPeakRSS in the gate harness: collect, set a
// soft memory limit rssHeadroom above the heap held now, restart the peak
// from the current size, and return the size the peak starts from.
func resetPeakRSS() (uint64, error) {
	runtime.GC()
	debug.FreeOSMemory()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	debug.SetMemoryLimit(int64(ms.Sys-ms.HeapReleased) + rssHeadroom)
	if err := clearPeakRSS(); err != nil {
		return 0, err
	}
	peak, cur, err := procRSS()
	if err != nil {
		return 0, err
	}
	if peak > cur+(16<<10) {
		return 0, fmt.Errorf("the peak was not reset: peak %d kB, current %d kB", peak, cur)
	}
	return peak, nil
}

func sourceSHA(src []byte) string { return fmt.Sprintf("%x", sha256.Sum256(src)) }

// rssEditsFile is the GRAD_RSS_EDITS_FILE format gradReadRSSEdits reads: the
// SHA-256 of the source the prepared edits apply to, and the edits in order.
type rssEditsFile struct {
	SourceSHA256 string
	Edits        []g.InputEdit
}

func readRSSEdits(path string, src []byte) ([]g.InputEdit, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f rssEditsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	if f.SourceSHA256 != sourceSHA(src) {
		return nil, fmt.Errorf("prepared for source %s, not %s", f.SourceSHA256, sourceSHA(src))
	}
	if len(f.Edits) != 1000 {
		return nil, fmt.Errorf("%d prepared edits, want 1000", len(f.Edits))
	}
	return f.Edits, nil
}

func runRSS(args []string) error {
	fs := flag.NewFlagSet("rss", flag.ContinueOnError)
	langName := fs.String("lang", os.Getenv("GRAD_LANG"), "grammar name in gotreesitter "+baselineVersion)
	work := fs.String("work", "", "fresh or edits1000")
	sourcePath := fs.String("source", "", "file holding the source to parse")
	sourceName := fs.String("source-name", "", "source name printed in the GRADRSS line (default: base of -source)")
	editsPath := fs.String("edits", os.Getenv("GRAD_RSS_EDITS_FILE"), "prepared edits file (edits1000 only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *work != "fresh" && *work != "edits1000" {
		return fmt.Errorf("item 9 work=%q invalid workload, want fresh or edits1000", *work)
	}
	if *sourcePath == "" {
		return fmt.Errorf("item 9 missing -source file")
	}
	src, err := os.ReadFile(*sourcePath)
	if err != nil {
		return fmt.Errorf("item 9 source: %w", err)
	}
	name := *sourceName
	if name == "" {
		name = filepath.Base(*sourcePath)
	}
	var prepared []g.InputEdit
	if *work == "edits1000" {
		if *editsPath == "" {
			return fmt.Errorf("item 9 edits1000 needs -edits (the prepared edits file)")
		}
		var err error
		if prepared, err = readRSSEdits(*editsPath, src); err != nil {
			return fmt.Errorf("item 9 prepared edits: %w", err)
		}
	}
	p, err := newLegacyParser(*langName)
	if err != nil {
		return err
	}
	fresh0, incr0 := servedCounts()
	runtime.GC()
	setupRSS, err := resetPeakRSS()
	if err != nil {
		return fmt.Errorf("item 9 arm=default work=%s cannot reset the peak resident set size: %w", *work, err)
	}
	tree, err := p.Parse(src)
	if err != nil || tree == nil {
		return fmt.Errorf("item 9 arm=default work=%s parse: %v", *work, err)
	}
	if err := checkNotServed("the fresh parse", fresh0, incr0); err != nil {
		tree.Release()
		return err
	}
	sourceBytes := len(src)
	if *work == "edits1000" {
		if peak, _, err := procRSS(); err == nil {
			fmt.Printf("GRADPROG arm=default work=%s edits=0 maxrss_kb=%d setup_rss_kb=%d\n", *work, peak, setupRSS)
		}
		for i := 0; i < 1000; i++ {
			e := prepared[i]
			at := int(e.StartByte)
			next := make([]byte, 0, len(src)+1)
			next = append(next, src[:at]...)
			next = append(next, ' ')
			next = append(next, src[at:]...)
			tree.Edit(e)
			nt, err := p.ParseIncremental(next, tree)
			if err != nil || nt == nil {
				tree.Release()
				return fmt.Errorf("item 9 arm=default work=%s edit %d: %v", *work, i, err)
			}
			if nt != tree {
				tree.Release()
			}
			tree, src = nt, next
			if i%25 == 24 {
				if peak, _, err := procRSS(); err == nil {
					fmt.Printf("GRADPROG arm=default work=%s edits=%d maxrss_kb=%d setup_rss_kb=%d\n", *work, i+1, peak, setupRSS)
				}
			}
		}
	}
	tree.Release()
	peakRSS, _, err := procRSS()
	if err != nil {
		return fmt.Errorf("item 9 arm=default work=%s cannot read the peak resident set size: %w", *work, err)
	}
	fresh1, incr1 := servedCounts()
	if err := servedDeltaError("the workload", fresh1-fresh0, incr1-incr0); err != nil {
		return err
	}
	fmt.Printf("GRADRSS arm=default work=%s status=pass source=%q maxrss_kb=%d setup_rss_kb=%d bytes=%d core_fresh_served=%d core_incremental_served=%d\n",
		*work, name, peakRSS, setupRSS, sourceBytes, fresh1-fresh0, incr1-incr0)
	return nil
}

// ---- item 10 (time) ----

type timeSite struct {
	Label string
	Text  []byte
	Edit  g.InputEdit
}

type timeSitesFile struct {
	Sites []timeSite
}

func readTimeSites(path string) ([]timeSite, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f timeSitesFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i, st := range f.Sites {
		if st.Label == "" {
			return nil, fmt.Errorf("site %d has no label", i)
		}
		if st.Label == "fresh" {
			return nil, fmt.Errorf("site %d label %q is reserved for the fresh-parse workload", i, st.Label)
		}
		if seen[st.Label] {
			return nil, fmt.Errorf("duplicate site label %q", st.Label)
		}
		seen[st.Label] = true
		if len(st.Text) == 0 {
			return nil, fmt.Errorf("site %s has no edited text", st.Label)
		}
	}
	return f.Sites, nil
}

func runTime(args []string) error {
	fs := flag.NewFlagSet("time", flag.ContinueOnError)
	langName := fs.String("lang", os.Getenv("GRAD_LANG"), "grammar name in gotreesitter "+baselineVersion)
	sourcePath := fs.String("source", "", "file holding the source to parse")
	sitesPath := fs.String("sites", "", "JSON file of edited sites for this source")
	rounds := fs.Int("rounds", 20, "timed rounds (seeds); ignored in single-seed mode")
	seed := fs.Int64("seed", 0, "single seed to measure in this process (requires -order)")
	orderStr := fs.String("order", "", "comma-separated workload labels for this seed: fresh plus each site label, each exactly once")
	sizeKiB := fs.Int("size-kib", 0, "target size in KiB for the printed cells (default: source size)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *sourcePath == "" {
		return fmt.Errorf("item 10 missing -source file")
	}
	if *sitesPath == "" {
		return fmt.Errorf("item 10 missing -sites file")
	}
	if *orderStr != "" && *seed == 0 {
		return fmt.Errorf("item 10 -order requires a nonzero -seed")
	}
	if *seed != 0 && *orderStr == "" {
		return fmt.Errorf("item 10 -seed requires an explicit -order permutation")
	}
	if *orderStr == "" && *rounds <= 0 {
		return fmt.Errorf("item 10 rounds=%d invalid, want positive", *rounds)
	}
	src, err := os.ReadFile(*sourcePath)
	if err != nil {
		return fmt.Errorf("item 10 source: %w", err)
	}
	sites, err := readTimeSites(*sitesPath)
	if err != nil {
		return fmt.Errorf("item 10 sites: %w", err)
	}
	kib := *sizeKiB
	if kib == 0 {
		kib = len(src) >> 10
	}
	p, err := newLegacyParser(*langName)
	if err != nil {
		return err
	}
	fresh0, incr0 := servedCounts()
	for _, st := range sites {
		base, err := p.Parse(src)
		if err != nil || base == nil {
			return fmt.Errorf("item 10 warm-up parse: %v", err)
		}
		base.Edit(st.Edit)
		next, err := p.ParseIncremental(st.Text, base)
		if err != nil || next == nil {
			base.Release()
			return fmt.Errorf("item 10 warm-up reparse: %v", err)
		}
		if base != next {
			base.Release()
		}
		next.Release()
	}
	if err := checkNotServed("the warm-up parses", fresh0, incr0); err != nil {
		return err
	}
	// Single-seed mode: the gate supplies the identical permutation it
	// measures with, so candidate and baseline orders match by construction.
	if *orderStr != "" {
		order, err := validateTimeOrder(*orderStr, sites)
		if err != nil {
			return err
		}
		if err := measureTimeOrder(p, src, sites, order, kib, *seed); err != nil {
			return err
		}
		return checkNotServed("the seeded round", fresh0, incr0)
	}
	for seed := 1; seed <= *rounds; seed++ {
		labels := []string{"fresh"}
		for _, st := range sites {
			labels = append(labels, st.Label)
		}
		if err := measureTimeOrder(p, src, sites, labels, kib, int64(seed)); err != nil {
			return err
		}
		if err := checkNotServed("a timed round", fresh0, incr0); err != nil {
			return err
		}
	}
	return nil
}

// validateTimeOrder parses the gate-supplied comma order for one seed and
// requires each workload (fresh plus each site) exactly once.
func validateTimeOrder(orderStr string, sites []timeSite) ([]string, error) {
	labels := strings.Split(orderStr, ",")
	want := map[string]bool{"fresh": true}
	for _, st := range sites {
		want[st.Label] = true
	}
	if len(labels) != len(want) {
		return nil, fmt.Errorf("item 10 -order has %d labels, want %d (fresh plus %d sites)", len(labels), len(want), len(sites))
	}
	seen := map[string]bool{}
	for _, l := range labels {
		if !want[l] || seen[l] {
			return nil, fmt.Errorf("item 10 -order label %q is unknown or duplicated", l)
		}
		seen[l] = true
	}
	return labels, nil
}

// measureTimeOrder times one seeded round in the given workload order.
func measureTimeOrder(p *g.Parser, src []byte, sites []timeSite, order []string, kib int, seed int64) error {
	byLabel := map[string]timeSite{}
	for _, st := range sites {
		byLabel[st.Label] = st
	}
	for _, label := range order {
		if label == "fresh" {
			runtime.GC()
			t0 := time.Now()
			tree, err := p.Parse(src)
			duration := time.Since(t0)
			if err != nil || tree == nil {
				return fmt.Errorf("item 10 fresh parse: %v", err)
			}
			tree.Release()
			fmt.Printf("GRADTIME label=fresh size_kib=%d seed=%d ms=%.6f\n", kib, seed, float64(duration.Nanoseconds())/1e6)
			continue
		}
		st := byLabel[label]
		base, err := p.Parse(src)
		if err != nil || base == nil {
			return fmt.Errorf("item 10 edit base: %v", err)
		}
		runtime.GC()
		start := time.Now()
		base.Edit(st.Edit)
		editDuration := time.Since(start)
		reparseStart := time.Now()
		next, err := p.ParseIncremental(st.Text, base)
		reparseDuration := time.Since(reparseStart)
		totalDuration := time.Since(start)
		if err != nil || next == nil {
			base.Release()
			return fmt.Errorf("item 10 edit reparse: %v", err)
		}
		if base != next {
			base.Release()
		}
		next.Release()
		fmt.Printf("GRADTIME label=%s size_kib=%d seed=%d ms=%.6f edit_ms=%.6f reparse_ms=%.6f\n",
			st.Label, kib, seed,
			float64(totalDuration.Nanoseconds())/1e6,
			float64(editDuration.Nanoseconds())/1e6,
			float64(reparseDuration.Nanoseconds())/1e6)
	}
	return nil
}
