//go:build cgo && treesitter_c_parity

// Command gts_mismatch compares gotreesitter with the locked C tree-sitter
// oracle on one input, replays the grammar-receipt edit session, and shrinks
// disagreeing inputs to small reproducers.
//
// Modes:
//
//	incshow  Print Go's incremental and fresh trees and C's tree for the edit
//	         given by -before and -after.
//	show     Print the Go tree (the public route) and the C tree of -in as
//	         S-expressions.
//	check    Parse -in once with Go's public route and with C. Print one
//	         JSON object with digests, the first divergence, the first
//	         differing leaf, and a triage class. The retired compact field
//	         reports an explicit unavailable status and never a match.
//	min      Shrink -in while Go on -route still differs from C with the same
//	         first-divergence signature and the same C error state. Write the
//	         smallest input to -out.
//	session  Replay the receipt edit session (72 single-character edits) on
//	         -in. Print one JSON line per step. With -dump, write the texts of
//	         the first steps where Go incremental differs from Go fresh, and
//	         of the first step where Go fresh differs from C fresh.
//	incmin   Shrink an edit given by -before and -after (one contiguous change)
//	         while Go's incremental tree still differs from Go's fresh tree.
//	chainmin Shrink the history-dependent edit chain ending at -step while the
//	         final incremental tree still differs from a fresh Go parse.
//	triage   Read one grammar receipt (-receipt) and the pinned corpus
//	         (-corpus). For every failing fresh-parity file and for the first
//	         failing session steps, check, shrink, and classify. Print JSON
//	         lines.
//
// Run it in the cgo harness image, for example:
//
//	cd cgo_harness && go run -tags treesitter_c_parity ./cmd/gts_mismatch \
//	  -mode min -grammar bash -in case.sh -out case.min.sh
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	gotreesitter "github.com/odvcencio/gotreesitter"
	cgoharness "github.com/odvcencio/gotreesitter/cgo_harness"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/editsession"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

type config struct {
	mode       string
	grammar    string
	in         string
	out        string
	before     string
	after      string
	route      string
	receipt    string
	corpus     string
	dumpDir    string
	maxTests   int
	timeout    time.Duration
	parseLimit time.Duration
	maxDumps   int
	step       int
	noPolicies bool
	profiled   bool
}

func main() {
	var cfg config
	flag.StringVar(&cfg.mode, "mode", "check", "check|show|incshow|min|session|incmin|chainmin|triage|receipt-check|recovery-equiv")
	flag.StringVar(&cfg.grammar, "grammar", "", "grammar name, for example bash")
	flag.StringVar(&cfg.in, "in", "", "input file")
	flag.StringVar(&cfg.out, "out", "", "output file for min and incmin, or PREFIX for chainmin artifacts")
	flag.StringVar(&cfg.before, "before", "", "incmin: text before the edit")
	flag.StringVar(&cfg.after, "after", "", "incmin: text after the edit")
	flag.StringVar(&cfg.route, "route", "auto", "Go route for min, session, incmin, and chainmin: default|auto (the public route; compact is retired)")
	flag.StringVar(&cfg.receipt, "receipt", "", "triage: grammar receipt JSON")
	flag.StringVar(&cfg.corpus, "corpus", "", "triage: pinned corpus root (the directory that holds <grammar>/...)")
	flag.StringVar(&cfg.dumpDir, "dump", "", "session and triage: directory for step texts and shrunk inputs")
	flag.IntVar(&cfg.step, "step", 0, "chainmin: 1-based failing session step")
	flag.IntVar(&cfg.maxTests, "max-tests", 3000, "min, incmin, chainmin, and triage: maximum predicate evaluations (must be > 0)")
	flag.DurationVar(&cfg.timeout, "timeout", 3*time.Minute, "min, incmin, chainmin, and triage: wall-clock budget per shrink (must be > 0)")
	flag.DurationVar(&cfg.parseLimit, "parse-timeout", 5*time.Second, "Go parse timeout; a timed-out candidate is not interesting")
	flag.IntVar(&cfg.maxDumps, "max-dumps", 2, "session: invariant-failing steps to write")
	flag.BoolVar(&cfg.noPolicies, "no-conflict-policies", false, "retired/unsupported: formerly cleared the grammar's conflict policies before parsing")
	flag.BoolVar(&cfg.profiled, "profiled", false, "use the profiled incremental entry when replaying or shrinking edits")
	flag.Parse()

	if err := run(cfg, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "gts_mismatch:", err)
		os.Exit(1)
	}
}

// compactRouteRetiredReason explains the explicit unavailable status
// reported for the former compact result.
const compactRouteRetiredReason = "compact route retired; the public route result is reported in default"

// resolveRoute maps a route flag value to the one supported public route.
// The compact route and per-grammar conflict-policy clearing were retired
// experiments: they are rejected here, before any harness is constructed,
// instead of being silently ignored.
func resolveRoute(route string) (string, error) {
	switch route {
	case "", "auto", "default":
		return "default", nil
	case "compact":
		return "", errors.New("-route compact is retired/unsupported: use -route default (or auto) for the public route")
	default:
		return "", fmt.Errorf("unknown -route %q: want default or auto", route)
	}
}

func run(cfg config, stdout io.Writer) error {
	if cfg.noPolicies {
		return errors.New("-no-conflict-policies is retired/unsupported: conflict policies are part of the public parse and are not cleared")
	}
	if cfg.mode == "minroute" {
		return errors.New("-mode minroute is retired/unsupported: " + compactRouteRetiredReason)
	}
	resolvedRoute, err := resolveRoute(cfg.route)
	if err != nil {
		return err
	}
	cfg.route = resolvedRoute
	switch cfg.mode {
	case "min", "incmin", "chainmin", "triage":
		if cfg.maxTests <= 0 {
			return fmt.Errorf("-max-tests must be > 0 for -mode %s (got %d)", cfg.mode, cfg.maxTests)
		}
		if cfg.timeout <= 0 {
			return fmt.Errorf("-timeout must be > 0 for -mode %s (got %s)", cfg.mode, cfg.timeout)
		}
	}
	if (cfg.mode == "triage" || cfg.mode == "receipt-check") && cfg.grammar == "" && cfg.receipt != "" {
		name, err := receiptGrammarName(cfg.receipt)
		if err != nil {
			return err
		}
		cfg.grammar = name
	}
	if strings.TrimSpace(cfg.grammar) == "" {
		return errors.New("-grammar is required")
	}
	h, err := newHarness(cfg.grammar, cfg.parseLimit)
	if err != nil {
		return err
	}
	defer h.close()
	h.profiled = cfg.profiled
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)

	switch cfg.mode {
	case "check":
		src, err := os.ReadFile(cfg.in)
		if err != nil {
			return err
		}
		return enc.Encode(h.check(src))
	case "incshow":
		before, err := os.ReadFile(cfg.before)
		if err != nil {
			return err
		}
		after, err := os.ReadFile(cfg.after)
		if err != nil {
			return err
		}
		return h.incShow(stdout, before, after, cfg.route)
	case "show":
		src, err := os.ReadFile(cfg.in)
		if err != nil {
			return err
		}
		return h.show(stdout, src, cfg.route)
	case "min":
		src, err := os.ReadFile(cfg.in)
		if err != nil {
			return err
		}
		res, err := h.minimizeFresh(src, cfg.route, cfg.maxTests, cfg.timeout)
		if err != nil {
			return err
		}
		if cfg.out != "" {
			if err := os.WriteFile(cfg.out, res.Input, 0o644); err != nil {
				return err
			}
		}
		return enc.Encode(res)
	case "session":
		src, err := os.ReadFile(cfg.in)
		if err != nil {
			return err
		}
		steps := h.replaySession(src, cfg.route, cfg.dumpDir, cfg.maxDumps)
		for _, step := range steps {
			if err := enc.Encode(step); err != nil {
				return err
			}
		}
		return nil
	case "incmin":
		before, err := os.ReadFile(cfg.before)
		if err != nil {
			return err
		}
		after, err := os.ReadFile(cfg.after)
		if err != nil {
			return err
		}
		res := h.minimizeIncremental(before, after, cfg.route, cfg.maxTests, cfg.timeout)
		if cfg.out != "" && res.Reproduced {
			if err := os.WriteFile(cfg.out+".before", res.Before, 0o644); err != nil {
				return err
			}
			if err := os.WriteFile(cfg.out+".after", res.After, 0o644); err != nil {
				return err
			}
		}
		return enc.Encode(res)
	case "chainmin":
		if cfg.step < 1 {
			return errors.New("chainmin requires -step N, where N is a 1-based session step")
		}
		src, err := os.ReadFile(cfg.in)
		if err != nil {
			return err
		}
		res, err := h.minimizeChain(src, cfg.step, cfg.route, cfg.maxTests, cfg.timeout)
		if err != nil {
			return err
		}
		if cfg.out != "" && res.K > 0 {
			if err := os.WriteFile(cfg.out+".start", res.Start, 0o644); err != nil {
				return err
			}
			edits, err := json.MarshalIndent(res.Edits, "", "  ")
			if err != nil {
				return err
			}
			if err := os.WriteFile(cfg.out+".edits.json", append(edits, '\n'), 0o644); err != nil {
				return err
			}
		}
		return enc.Encode(res)
	case "triage":
		return h.triage(cfg, enc)
	case "recovery-equiv":
		return h.recoveryEquivMode(cfg, enc)
	case "receipt-check":
		return h.receiptCheck(cfg, enc)
	default:
		return fmt.Errorf("unknown -mode %q", cfg.mode)
	}
}

// errReuseParseFunc is the parse stage of errReuseIncrementalCompare: it
// parses before and after with Go and with pinned C and returns the
// resulting D8Input. ok is false when any parse or digest fails.
type errReuseParseFunc func(before, after []byte, route string) (editsession.D8Input, bool)

// harness holds one Go language, one C parser, and route-specific Go parsers.
type harness struct {
	name           string
	entry          grammars.LangEntry
	lang           *gotreesitter.Language
	cParser        *sitter.Parser
	parseLimit     time.Duration
	external       map[string]bool
	parsersCreated int
	profiled       bool
	// errReuseParseStage, when set, replaces parseErrReuseD8Input. It is
	// the seam that lets tests inject the four digests D8 acts on.
	errReuseParseStage errReuseParseFunc
	// replaySessionStage, when set, replaces replaySession. It lets
	// tests drive triage's session call site with a canned session.
	replaySessionStage func(seed []byte, route, dumpDir string, maxDumps int) []StepReport
	// replayProbeStage, when set, replaces replayOneStepProbe. It lets
	// tests prove replaySession consults the probe helper.
	replayProbeStage func(verdict editsession.D8Verdict, goIncEqualsFresh bool, before, after []byte, route string) *bool
}

func newHarness(name string, parseLimit time.Duration) (*harness, error) {
	var entry grammars.LangEntry
	found := false
	for _, candidate := range grammars.AllLanguages() {
		if candidate.Name == name && candidate.Language != nil {
			entry, found = candidate, true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("unknown grammar %q", name)
	}
	lang := entry.Language()
	if lang == nil {
		return nil, fmt.Errorf("grammar %q returned a nil language", name)
	}
	cLang, err := cgoharness.COracleLanguage(name)
	if err != nil {
		return nil, fmt.Errorf("load locked C grammar: %w", err)
	}
	cParser := sitter.NewParser()
	if err := cParser.SetLanguage(cLang); err != nil {
		cParser.Close()
		return nil, fmt.Errorf("set locked C grammar: %w", err)
	}
	external := make(map[string]bool, len(lang.ExternalSymbols))
	for _, sym := range lang.ExternalSymbols {
		if int(sym) < len(lang.SymbolNames) {
			external[lang.SymbolNames[sym]] = true
		}
	}
	return &harness{
		name: name, entry: entry, lang: lang, cParser: cParser, parseLimit: parseLimit,
		external: external,
	}, nil
}

func (h *harness) close() {
	if h.cParser != nil {
		h.cParser.Close()
	}
}

// newParser builds a parser for the resolved public route. It rejects a
// retired route instead of ignoring the route parameter.
func (h *harness) newParser(route string) (*gotreesitter.Parser, error) {
	if _, err := resolveRoute(route); err != nil {
		return nil, err
	}
	parser := gotreesitter.NewParser(h.lang)
	if h.parseLimit > 0 {
		parser.SetTimeoutMicros(uint64(h.parseLimit / time.Microsecond))
	}
	h.parsersCreated++
	return parser, nil
}

// errReuseCertified reports whether this grammar's certificate carries the
// ErrReuse mode, looked up by grammar blob SHA.
func (h *harness) errReuseCertified() bool {
	if h.lang == nil {
		return false
	}
	sha, ok := h.lang.GrammarBlobSHA256()
	return ok && certified.Blobs[sha].Modes&certified.ErrReuse != 0
}

// routeEvidence is the route-service evidence observed local to one parse,
// as deltas from counters taken before the parse.
type routeEvidence struct {
	servedFresh int64
	servedIncr  int64
	declines    map[string]int64
}

func (e routeEvidence) served() int64 { return e.servedFresh + e.servedIncr }

func (e routeEvidence) declineReason() string {
	reasons := make([]string, 0, len(e.declines))
	for reason, count := range e.declines {
		if count > 0 {
			reasons = append(reasons, reason)
		}
	}
	if len(reasons) == 0 {
		return ""
	}
	sort.Strings(reasons)
	return reasons[0]
}

type routeCountersSnapshot struct {
	declines    map[string]int64
	servedFresh int64
	servedIncr  int64
}

func snapshotRouteCounters() routeCountersSnapshot {
	declines, servedFresh, servedIncr := bind.RouteCounters()
	copied := make(map[string]int64, len(declines))
	for reason, count := range declines {
		copied[reason] = count
	}
	return routeCountersSnapshot{declines: copied, servedFresh: servedFresh, servedIncr: servedIncr}
}

func routeEvidenceSince(before routeCountersSnapshot) routeEvidence {
	after := snapshotRouteCounters()
	ev := routeEvidence{
		servedFresh: after.servedFresh - before.servedFresh,
		servedIncr:  after.servedIncr - before.servedIncr,
		declines:    make(map[string]int64),
	}
	for reason, count := range after.declines {
		if delta := count - before.declines[reason]; delta > 0 {
			ev.declines[reason] = delta
		}
	}
	return ev
}

// classifyRouteService names the route evidence for one public parse. Only
// observed service on an accepted completion is acceptance; a partial tree,
// a parse error, or no evidence is never acceptance.
func classifyRouteService(completed bool, ev routeEvidence) (string, string) {
	if completed && ev.served() > 0 {
		return "accepted", ""
	}
	if reason := ev.declineReason(); reason != "" {
		return "declined", "route declined: " + reason
	}
	if !completed {
		return "unavailable", "parse did not complete with an accepted stop and no route service evidence was observed"
	}
	return "unavailable", "parse completed without route service evidence"
}

func (h *harness) parseGo(parser *gotreesitter.Parser, src []byte, old *gotreesitter.Tree) (*gotreesitter.Tree, error) {
	if h.entry.TokenSourceFactory == nil {
		if old != nil {
			if h.profiled {
				tree, _, err := parser.ParseIncrementalProfiled(src, old)
				return tree, err
			}
			return parser.ParseIncremental(src, old)
		}
		return parser.Parse(src)
	}
	factory := func(input []byte) (gotreesitter.TokenSource, error) {
		ts := h.entry.TokenSourceFactory(input, h.lang)
		if ts == nil {
			return nil, fmt.Errorf("grammar %s token source factory returned nil", h.name)
		}
		return ts, nil
	}
	if old != nil {
		if h.profiled {
			result, err := parser.ParseWith(src, gotreesitter.WithOldTree(old),
				gotreesitter.WithTokenSource(h.entry.TokenSourceFactory(src, h.lang)), gotreesitter.WithProfiling())
			return result.Tree, err
		}
		ts, err := factory(src)
		if err != nil {
			return nil, err
		}
		return parser.ParseIncrementalWithTokenSource(src, old, ts)
	}
	return parser.ParseWithTokenSourceFactory(src, factory)
}

func (h *harness) show(w io.Writer, src []byte, route string) error {
	var err error
	route, err = resolveRoute(route)
	if err != nil {
		return err
	}
	parser, err := h.newParser(route)
	if err != nil {
		return err
	}
	tree, err := h.parseGo(parser, src, nil)
	if err != nil || tree == nil {
		return fmt.Errorf("Go parse: %v", err)
	}
	defer tree.Release()
	c, err := h.parseC(src)
	if err != nil {
		return err
	}
	defer c.tree.Close()
	fmt.Fprintf(w, "input %q\n", src)
	fmt.Fprintf(w, "go/%s (%s): %s\n", route, tree.ParseStopReason(), tree.RootNode().SExpr(h.lang))
	fmt.Fprintf(w, "c:          %s\n", c.tree.RootNode().ToSexp())
	return nil
}

func (h *harness) incShow(w io.Writer, before, after []byte, route string) error {
	var err error
	route, err = resolveRoute(route)
	if err != nil {
		return err
	}
	start, oldEnd, newEnd := diffEdit(before, after)
	parser, err := h.newParser(route)
	if err != nil {
		return err
	}
	oldTree, err := h.parseGo(parser, before, nil)
	if err != nil || oldTree == nil {
		return fmt.Errorf("Go parse of before: %v", err)
	}
	fmt.Fprintf(w, "before %q\nafter  %q\nedit   start=%d old_end=%d new_end=%d route=%s\n", before, after, start, oldEnd, newEnd, route)
	fmt.Fprintf(w, "go fresh(before):  %s\n", oldTree.RootNode().SExpr(h.lang))
	oldTree.Edit(gotreesitter.InputEdit{
		StartByte: uint32(start), OldEndByte: uint32(oldEnd), NewEndByte: uint32(newEnd),
		StartPoint: editsession.PointAt(before, start), OldEndPoint: editsession.PointAt(before, oldEnd),
		NewEndPoint: editsession.PointAt(after, newEnd),
	})
	incTree, err := h.parseGo(parser, after, oldTree)
	if err != nil || incTree == nil {
		return fmt.Errorf("Go incremental parse: %v", err)
	}
	fmt.Fprintf(w, "go inc(after):     %s  [%s]\n", incTree.RootNode().SExpr(h.lang), incTree.ParseStopReason())
	freshTree, err := h.parseGo(parser, after, nil)
	if err != nil || freshTree == nil {
		return fmt.Errorf("Go fresh parse: %v", err)
	}
	fmt.Fprintf(w, "go fresh(after):   %s  [%s]\n", freshTree.RootNode().SExpr(h.lang), freshTree.ParseStopReason())
	c, err := h.parseC(after)
	if err != nil {
		return err
	}
	defer c.tree.Close()
	fmt.Fprintf(w, "c fresh(after):    %s\n", c.tree.RootNode().ToSexp())
	if d := firstGoGoDivergence(incTree.RootNode(), freshTree.RootNode(), h.lang, ""); d != "" {
		fmt.Fprintf(w, "first inc/fresh divergence: %s\n", d)
	}
	return nil
}

// firstGoGoDivergence compares two Go trees by type, span, and child count.
func firstGoGoDivergence(a, b *gotreesitter.Node, lang *gotreesitter.Language, path string) string {
	if a == nil || b == nil {
		return fmt.Sprintf("%s: nil a=%v b=%v", path, a == nil, b == nil)
	}
	here := path + "/" + a.Type(lang)
	if a.Type(lang) != b.Type(lang) {
		return fmt.Sprintf("%s: type %s vs %s", here, a.Type(lang), b.Type(lang))
	}
	if a.StartByte() != b.StartByte() || a.EndByte() != b.EndByte() {
		return fmt.Sprintf("%s: span %d..%d vs %d..%d", here, a.StartByte(), a.EndByte(), b.StartByte(), b.EndByte())
	}
	if a.HasError() != b.HasError() {
		return fmt.Sprintf("%s: has_error %v vs %v", here, a.HasError(), b.HasError())
	}
	if a.ChildCount() != b.ChildCount() {
		return fmt.Sprintf("%s: children %d vs %d", here, a.ChildCount(), b.ChildCount())
	}
	for i := 0; i < a.ChildCount(); i++ {
		if d := firstGoGoDivergence(a.Child(i), b.Child(i), lang, fmt.Sprintf("%s[%d]", here, i)); d != "" {
			return d
		}
	}
	return ""
}

// cResult is one C oracle parse.
type cResult struct {
	tree     *sitter.Tree
	digest   string
	hasError bool
}

func (h *harness) parseC(src []byte) (*cResult, error) {
	tree := h.cParser.Parse(src, nil)
	if tree == nil || tree.RootNode() == nil {
		if tree != nil {
			tree.Close()
		}
		return nil, errors.New("locked C parse returned no tree")
	}
	digest, err := cgoharness.COracleDeepDigest(tree)
	if err != nil {
		tree.Close()
		return nil, err
	}
	return &cResult{tree: tree, digest: digest, hasError: tree.RootNode().HasError()}, nil
}

// LeafDiff is the first position where the Go and C leaf sequences differ.
// Leaves are nodes with no children, in document order.
type LeafDiff struct {
	Index      int    `json:"index"`
	GoLeaf     string `json:"go_leaf"`
	CLeaf      string `json:"c_leaf"`
	GoExternal bool   `json:"go_external,omitempty"`
	CExternal  bool   `json:"c_external,omitempty"`
	SameSpan   bool   `json:"same_span"`
}

// RouteOutcome is one Go parse compared with the C parse of the same text.
type RouteOutcome struct {
	Route         string                       `json:"route"`
	Digest        string                       `json:"digest,omitempty"`
	Match         bool                         `json:"match"`
	HasError      bool                         `json:"has_error"`
	StopReason    string                       `json:"stop_reason,omitempty"`
	CompactRoute  string                       `json:"compact_route,omitempty"`
	RouteService  string                       `json:"route_service,omitempty"`
	DeclineReason string                       `json:"decline_reason,omitempty"`
	Divergence    *cgoharness.DumpV1Divergence `json:"divergence,omitempty"`
	Signature     string                       `json:"signature,omitempty"`
	Leaf          *LeafDiff                    `json:"leaf,omitempty"`
	Error         string                       `json:"error,omitempty"`
}

// CheckResult compares both Go routes with C on one text.
type CheckResult struct {
	Grammar       string       `json:"grammar"`
	GrammarSource string       `json:"grammar_source,omitempty"`
	Bytes         int          `json:"bytes"`
	SourceSHA256  string       `json:"source_sha256"`
	CDigest       string       `json:"c_digest,omitempty"`
	CHasError     bool         `json:"c_has_error"`
	CError        string       `json:"c_error,omitempty"`
	Default       RouteOutcome `json:"default"`
	Compact       RouteOutcome `json:"compact"`
	Routes        string       `json:"routes"`
	Class         string       `json:"class"`
}

func (h *harness) check(src []byte) CheckResult {
	res := CheckResult{
		Grammar: h.name, GrammarSource: fmt.Sprint(h.entry.GrammarSource),
		Bytes: len(src), SourceSHA256: sha256Hex(src),
		// Exactly one public parse. The former compact result is reported as
		// an explicit unavailable status and is never a match, including on
		// the C oracle error path below.
		Compact: RouteOutcome{Route: "compact", CompactRoute: "unavailable", DeclineReason: compactRouteRetiredReason},
	}
	c, err := h.parseC(src)
	if err != nil {
		res.CError = err.Error()
		res.Class = "c-oracle-error"
		return res
	}
	defer c.tree.Close()
	res.CDigest, res.CHasError = c.digest, c.hasError
	res.Default = h.compareRoute(src, "default", c)
	res.Routes = routeSummary(res.Default, res.Compact)
	res.Class = classify(res.CHasError, res.Default)
	return res
}

func routeSummary(def, compact RouteOutcome) string {
	if compact.CompactRoute == "unavailable" {
		if def.Match {
			return "default-match"
		}
		return "default-mismatch"
	}
	switch {
	case def.Match && compact.Match:
		return "both-match"
	case !def.Match && !compact.Match:
		return "both-mismatch"
	case def.Match:
		return "default-only"
	default:
		return "compact-only"
	}
}

func (h *harness) compareRoute(src []byte, route string, c *cResult) RouteOutcome {
	resolved, err := resolveRoute(route)
	if err != nil {
		return RouteOutcome{Route: route, Error: err.Error()}
	}
	out := RouteOutcome{Route: resolved}
	parser, err := h.newParser(resolved)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	before := snapshotRouteCounters()
	tree, err := h.parseGo(parser, src, nil)
	ev := routeEvidenceSince(before)
	completed := err == nil && tree != nil && tree.RootNode() != nil && tree.ParseStopReason() == gotreesitter.ParseStopAccepted
	out.RouteService, out.DeclineReason = classifyRouteService(completed, ev)
	if err != nil || tree == nil || tree.RootNode() == nil {
		out.Error = "Go parse failed"
		if err != nil {
			out.Error = err.Error()
		}
		if tree != nil {
			tree.Release()
		}
		return out
	}
	defer tree.Release()
	out.StopReason = fmt.Sprint(tree.ParseStopReason())
	root := tree.RootNode()
	out.HasError = root.HasError()
	inspection, err := benchfixtures.InspectGoTree(root, h.lang)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Digest = inspection.SHA256
	out.Match = out.Digest == c.digest
	if out.Match {
		return out
	}
	out.Divergence = cgoharness.FirstDivergenceDumpV1(root, h.lang, c.tree.RootNode())
	out.Signature = divergenceSignature(out.Divergence)
	out.Leaf = h.firstLeafDiff(root, c.tree.RootNode())
	return out
}

func (h *harness) firstLeafDiff(goRoot *gotreesitter.Node, cRoot *sitter.Node) *LeafDiff {
	goLeaves := leaves(cgoharness.DumpV1FromGo(goRoot, h.lang).Nodes)
	cLeaves := leaves(cgoharness.DumpV1FromC(cRoot).Nodes)
	n := len(goLeaves)
	if len(cLeaves) > n {
		n = len(cLeaves)
	}
	for i := 0; i < n; i++ {
		var g, c *cgoharness.DumpV1Node
		if i < len(goLeaves) {
			g = &goLeaves[i]
		}
		if i < len(cLeaves) {
			c = &cLeaves[i]
		}
		if g != nil && c != nil && g.Type == c.Type && g.StartByte == c.StartByte && g.EndByte == c.EndByte && g.IsExtra == c.IsExtra {
			continue
		}
		diff := &LeafDiff{Index: i, GoLeaf: leafString(g), CLeaf: leafString(c)}
		if g != nil {
			diff.GoExternal = h.external[g.Type]
		}
		if c != nil {
			diff.CExternal = h.external[c.Type]
		}
		diff.SameSpan = g != nil && c != nil && g.StartByte == c.StartByte && g.EndByte == c.EndByte
		return diff
	}
	return nil
}

func leaves(nodes []cgoharness.DumpV1Node) []cgoharness.DumpV1Node {
	out := make([]cgoharness.DumpV1Node, 0, len(nodes)/2)
	for _, node := range nodes {
		if node.ChildCount == 0 {
			out = append(out, node)
		}
	}
	return out
}

func leafString(node *cgoharness.DumpV1Node) string {
	if node == nil {
		return "<none>"
	}
	extra := ""
	if node.IsExtra {
		extra = " extra"
	}
	return fmt.Sprintf("%s@%d..%d%s", node.Type, node.StartByte, node.EndByte, extra)
}

// divergenceSignature identifies a divergence independently of byte offsets
// and child indexes, so a shrunk input can be checked for the same defect.
func divergenceSignature(d *cgoharness.DumpV1Divergence) string {
	if d == nil {
		return "digest-only"
	}
	last := lastPathType(d.Path)
	switch d.Category {
	case "range", "shape":
		return d.Category + "@" + last
	default:
		return d.Category + ":" + d.GoValue + "|" + d.CValue + "@" + last
	}
}

func lastPathType(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		path = path[i+1:]
	}
	if i := strings.LastIndex(path, "["); i > 0 {
		path = path[:i]
	}
	return path
}

// classify names the likely root-cause class of a mismatch. It is a
// heuristic: it reads the C error state, the first differing leaf, and the
// first structural divergence.
func classify(cHasError bool, out RouteOutcome) string {
	switch {
	case out.Error != "":
		return "go-parse-error"
	case out.Match:
		return "match"
	case out.StopReason != "" && out.StopReason != string(gotreesitter.ParseStopAccepted) && out.StopReason != "accepted":
		return "go-stopped:" + out.StopReason
	case cHasError && !out.HasError:
		return "recovery:c-error-go-clean"
	case cHasError:
		return "recovery:both-error"
	case out.HasError:
		return "valid:go-error"
	}
	if out.Leaf != nil {
		switch {
		case out.Leaf.GoExternal || out.Leaf.CExternal:
			return "valid:token-external-scanner"
		case out.Leaf.SameSpan:
			return "valid:token-type"
		default:
			return "valid:token-boundary"
		}
	}
	if out.Divergence == nil {
		return "valid:digest-only"
	}
	switch out.Divergence.Category {
	case "type", "shape", "range":
		return "valid:structure-" + out.Divergence.Category
	default:
		return "valid:" + out.Divergence.Category
	}
}

// ---------------------------------------------------------------------------
// Fresh-parse shrinking.

// MinResult reports one fresh-parse shrink.
type MinResult struct {
	Grammar      string      `json:"grammar"`
	Route        string      `json:"route"`
	Reproduced   bool        `json:"reproduced"`
	OrigBytes    int         `json:"orig_bytes"`
	MinBytes     int         `json:"min_bytes"`
	Tests        int         `json:"tests"`
	Elapsed      string      `json:"elapsed"`
	Signature    string      `json:"signature,omitempty"`
	CHasError    bool        `json:"c_has_error"`
	Check        CheckResult `json:"check"`
	Input        []byte      `json:"-"`
	InputText    string      `json:"input"`
	BudgetExceed bool        `json:"budget_exceeded,omitempty"`
}

func (h *harness) minimizeFresh(src []byte, route string, maxTests int, timeout time.Duration) (MinResult, error) {
	start := time.Now()
	resolved, err := resolveRoute(route)
	if err != nil {
		return MinResult{}, err
	}
	route = resolved
	orig := h.check(src)
	outcome := orig.Default
	res := MinResult{Grammar: h.name, Route: route, OrigBytes: len(src), CHasError: orig.CHasError}
	if orig.CError != "" || outcome.Match || outcome.Error != "" {
		res.Check = orig
		res.Input = src
		res.InputText = string(src)
		res.MinBytes = len(src)
		res.Elapsed = time.Since(start).String()
		return res, nil
	}
	res.Reproduced = true
	res.Signature = outcome.Signature
	wantCError := orig.CHasError
	wantSig := outcome.Signature
	budget := newShrinkBudget(maxTests, timeout)
	interesting := func(candidate []byte) bool {
		c, err := h.parseC(candidate)
		if err != nil {
			return false
		}
		defer c.tree.Close()
		if c.hasError != wantCError {
			return false
		}
		got := h.compareRoute(candidate, route, c)
		if got.Error != "" || got.Match {
			return false
		}
		if got.StopReason != outcome.StopReason {
			return false
		}
		return got.Signature == wantSig
	}
	current := shrinkBytes(src, interesting, budget)
	res.BudgetExceed = budget.exhausted()
	res.Input = current
	res.InputText = string(current)
	res.MinBytes = len(current)
	// The final check is an expensive comparison after shrinking; account
	// for it in the predicate count explicitly, even past the budget.
	budget.account()
	res.Tests = budget.tests
	res.Check = h.check(current)
	res.Elapsed = time.Since(start).String()
	return res, nil
}

// shrinkBudget is the shared stop state for one shrink: a deterministic
// evaluation counter, an optional deadline on an injectable clock, and a
// count of candidates constructed. Once exhausted, no further candidate is
// constructed or evaluated; callers keep their last verified reproducer.
type shrinkBudget struct {
	maxTests    int
	deadline    time.Time
	now         func() time.Time
	tests       int
	constructed int
	exceeded    bool
}

func newShrinkBudget(maxTests int, timeout time.Duration) *shrinkBudget {
	return newShrinkBudgetWithClock(maxTests, timeout, time.Now)
}

func newShrinkBudgetWithClock(maxTests int, timeout time.Duration, now func() time.Time) *shrinkBudget {
	if now == nil {
		now = time.Now
	}
	b := &shrinkBudget{maxTests: maxTests, now: now}
	if timeout > 0 {
		b.deadline = now().Add(timeout)
	}
	return b
}

func (b *shrinkBudget) exhausted() bool {
	if b == nil {
		return false
	}
	if b.exceeded {
		return true
	}
	if b.maxTests > 0 && b.tests >= b.maxTests {
		b.exceeded = true
		return true
	}
	if !b.deadline.IsZero() && b.now().After(b.deadline) {
		b.exceeded = true
		return true
	}
	return false
}

// enter records one evaluation. It reports false when the budget is already
// exhausted, in which case the caller must not evaluate (or first build)
// another candidate.
func (b *shrinkBudget) enter() bool {
	if b == nil {
		return true
	}
	if b.exhausted() {
		return false
	}
	b.tests++
	return true
}

// account records one evaluation performed outside the shrink loop (for
// example a final verification check) so the reported count stays honest.
func (b *shrinkBudget) account() {
	if b != nil {
		b.tests++
	}
}

// shrinkBytes runs ddmin over lines, then over UTF-8 characters. An
// exhausted budget stops between stages: the last verified lines are the
// result and the character stage never starts.
func shrinkBytes(src []byte, interesting func([]byte) bool, budget *shrinkBudget) []byte {
	lines := splitLines(src)
	lines = ddmin(lines, func(units [][]byte) bool { return interesting(bytes.Join(units, nil)) }, budget)
	if budget.exhausted() {
		return bytes.Join(lines, nil)
	}
	chars := splitChars(bytes.Join(lines, nil))
	chars = ddmin(chars, func(units [][]byte) bool { return interesting(bytes.Join(units, nil)) }, budget)
	return bytes.Join(chars, nil)
}

func splitLines(src []byte) [][]byte {
	var out [][]byte
	for len(src) > 0 {
		i := bytes.IndexByte(src, '\n')
		if i < 0 {
			out = append(out, src)
			break
		}
		out = append(out, src[:i+1])
		src = src[i+1:]
	}
	return out
}

func splitChars(src []byte) [][]byte {
	out := make([][]byte, 0, len(src))
	for len(src) > 0 {
		_, size := utf8.DecodeRune(src)
		if size <= 0 {
			size = 1
		}
		out = append(out, src[:size])
		src = src[size:]
	}
	return out
}

// ddmin is the complement-first delta-debugging loop. It returns a subset of
// units for which test is still true and from which no single chunk at the
// final granularity can be removed. The budget is checked before a
// candidate is allocated or copied, before it is evaluated (joining happens
// inside test), after each evaluation, and between granularity stages; on
// exhaustion it returns the last positively verified units immediately.
func ddmin[T any](units []T, test func([]T) bool, budget *shrinkBudget) []T {
	n := 2
	for len(units) >= 2 {
		if budget.exhausted() {
			return units
		}
		chunk := (len(units) + n - 1) / n
		reduced := false
		for start := 0; start < len(units); start += chunk {
			if budget.exhausted() {
				return units
			}
			end := start + chunk
			if end > len(units) {
				end = len(units)
			}
			candidate := make([]T, 0, len(units)-(end-start))
			if budget != nil {
				budget.constructed++
			}
			candidate = append(candidate, units[:start]...)
			candidate = append(candidate, units[end:]...)
			if !budget.enter() {
				return units
			}
			if test(candidate) {
				units = candidate
				if n > 2 {
					n--
				}
				reduced = true
				break
			}
			if budget.exhausted() {
				return units
			}
		}
		if reduced {
			continue
		}
		if budget.exhausted() {
			return units
		}
		if n >= len(units) {
			break
		}
		n *= 2
		if n > len(units) {
			n = len(units)
		}
	}
	if len(units) == 1 && !budget.exhausted() {
		if budget != nil {
			budget.constructed++
		}
		if budget.enter() && test(units[:0]) {
			return units[:0]
		}
	}
	return units
}

// ---------------------------------------------------------------------------
// Receipt edit session replay.

// StepReport is one replayed session step.
type StepReport struct {
	Step             int    `json:"step"`
	EditClass        string `json:"edit_class"`
	Site             int    `json:"site"`
	Start            int    `json:"start"`
	OldEnd           int    `json:"old_end"`
	Replacement      string `json:"replacement"`
	SourceSHA256     string `json:"source_sha256"`
	GoIncEqualsFresh bool   `json:"go_inc_equals_fresh"`
	GoFreshEqualsC   bool   `json:"go_fresh_equals_c"`
	// GoIncEqualsC is the D8 incremental counterpart comparison: Go
	// incremental against incremental C on an ErrReuse error step, and
	// against fresh C on a clean step. The literal pairwise fields are
	// GoIncEqualsCFresh and GoIncEqualsCIncremental.
	GoIncEqualsC            bool   `json:"go_inc_equals_c"`
	GoIncEqualsCFresh       bool   `json:"go_inc_equals_c_fresh"`
	GoIncEqualsCIncremental bool   `json:"go_inc_equals_c_incremental"`
	CIncEqualsFresh         bool   `json:"c_inc_equals_fresh"`
	D8Comparison            string `json:"d8_comparison,omitempty"`
	D8Pass                  bool   `json:"d8_pass"`
	CHasError               bool   `json:"c_has_error"`
	CIncHasError            bool   `json:"c_inc_has_error"`
	CDigestError            string `json:"c_digest_error,omitempty"`
	GoIncHasError           bool   `json:"go_inc_has_error"`
	GoFreshHasError         bool   `json:"go_fresh_has_error"`
	OneStepReproduces       *bool  `json:"one_step_reproduces,omitempty"`
	Dumped                  string `json:"dumped,omitempty"`
	Error                   string `json:"error,omitempty"`
}

func (h *harness) replaySession(seed []byte, route, dumpDir string, maxDumps int) []StepReport {
	if h.replaySessionStage != nil {
		return h.replaySessionStage(seed, route, dumpDir, maxDumps)
	}
	var reports []StepReport
	if len(seed) == 0 {
		seed = []byte("\n")
	}
	parser, err := h.newParser(route)
	if err != nil {
		return []StepReport{{Error: err.Error()}}
	}
	errReuse := h.errReuseCertified()
	current := append([]byte(nil), seed...)
	tree, err := h.parseGo(parser, current, nil)
	if err != nil || tree == nil {
		return []StepReport{{Error: fmt.Sprintf("initial Go parse: %v", err)}}
	}
	cTree := h.cParser.Parse(current, nil)
	if cTree == nil {
		tree.Release()
		return []StepReport{{Error: "initial C parse returned no tree"}}
	}
	dumps := 0
	dumpedParity := false
	step := 0
	for _, editClass := range []string{"insert", "replace", "delete"} {
		for classStep := 0; classStep < editsession.StepsPerEditClass; classStep++ {
			site := classStep % editsession.SitesPerEditClass
			start, oldEnd, replacement := editsession.SelectEdit(current, editClass, site)
			next := editsession.ApplyEdit(current, start, oldEnd, replacement)
			edit := gotreesitter.InputEdit{
				StartByte: uint32(start), OldEndByte: uint32(oldEnd), NewEndByte: uint32(start + len(replacement)),
				StartPoint: editsession.PointAt(current, start), OldEndPoint: editsession.PointAt(current, oldEnd),
				NewEndPoint: editsession.PointAt(next, start+len(replacement)),
			}
			step++
			report := StepReport{
				Step: step, EditClass: editClass, Site: site, Start: start, OldEnd: oldEnd,
				Replacement: string(replacement), SourceSHA256: sha256Hex(next),
			}
			oldHasError := tree.RootNode().HasError()
			tree.Edit(edit)
			incTree, incErr := h.parseGo(parser, next, tree)
			if incTree != tree {
				tree.Release()
			}
			if incErr != nil || incTree == nil {
				report.Error = fmt.Sprintf("Go incremental parse: %v", incErr)
				reports = append(reports, report)
				cTree.Close()
				return reports
			}
			freshTree, freshErr := h.parseGo(parser, next, nil)
			if freshErr != nil || freshTree == nil {
				report.Error = fmt.Sprintf("Go fresh parse: %v", freshErr)
				reports = append(reports, report)
				incTree.Release()
				cTree.Close()
				return reports
			}
			incDigest := goDigest(incTree, h.lang)
			freshDigest := goDigest(freshTree, h.lang)
			report.GoIncEqualsFresh = incDigest == freshDigest
			report.GoFreshHasError = freshTree.RootNode().HasError()

			cEdit := sitter.InputEdit{
				StartByte: uint(start), OldEndByte: uint(oldEnd), NewEndByte: uint(start + len(replacement)),
				StartPosition: cPoint(edit.StartPoint), OldEndPosition: cPoint(edit.OldEndPoint),
				NewEndPosition: cPoint(edit.NewEndPoint),
			}
			cTree.Edit(&cEdit)
			cInc := h.cParser.Parse(next, cTree)
			cTree.Close()
			cTree = cInc
			cFresh, cErr := h.parseC(next)
			if cErr != nil || cTree == nil {
				report.Error = "C parse failed"
				reports = append(reports, report)
				freshTree.Release()
				incTree.Release()
				if cTree != nil {
					cTree.Close()
				}
				if cFresh != nil && cFresh.tree != nil {
					cFresh.tree.Close()
				}
				return reports
			}
			cIncDigest, cDigestErr := cgoharness.COracleDeepDigest(cTree)
			if cDigestErr != nil {
				report.CDigestError = cDigestErr.Error()
			}
			report.CIncEqualsFresh = cDigestErr == nil && cIncDigest == cFresh.digest
			report.GoFreshEqualsC = freshDigest == cFresh.digest
			report.GoIncEqualsCFresh = incDigest == cFresh.digest
			report.GoIncEqualsCIncremental = cDigestErr == nil && incDigest == cIncDigest
			report.CHasError = cFresh.hasError
			report.GoIncHasError = incTree.RootNode().HasError()
			report.CIncHasError = cTree.RootNode() != nil && cTree.RootNode().HasError()
			goDigestAvailable := incDigest != "" && !strings.HasPrefix(incDigest, "error:")
			goFreshDigestAvailable := freshDigest != "" && !strings.HasPrefix(freshDigest, "error:")
			verdict := editsession.DecideD8(editsession.D8Input{
				ErrReuse:               errReuse,
				OldTreeHasError:        oldHasError,
				GoIncrementalHasError:  report.GoIncHasError,
				GoFreshHasError:        report.GoFreshHasError,
				CIncrementalHasError:   report.CIncHasError,
				CFreshHasError:         cFresh.hasError,
				GoIncrementalDigest:    incDigest,
				GoFreshDigest:          freshDigest,
				CIncrementalDigest:     cIncDigest,
				CFreshDigest:           cFresh.digest,
				GoIncrementalAvailable: goDigestAvailable,
				GoFreshAvailable:       goFreshDigestAvailable,
				CIncrementalAvailable:  cDigestErr == nil,
				CFreshAvailable:        true,
			})
			report.D8Comparison = string(verdict.Comparison)
			report.D8Pass = verdict.Pass
			if verdict.Comparison == editsession.D8ComparisonErrReuse {
				report.GoIncEqualsC = report.GoIncEqualsCIncremental
			} else {
				report.GoIncEqualsC = report.GoIncEqualsCFresh
			}
			cFresh.tree.Close()

			report.OneStepReproduces = h.replayOneStepProbe(verdict, report.GoIncEqualsFresh, current, next, route)
			incFails, freshFails := d8FailureSides(verdict)
			if dumpDir != "" {
				switch dumpKind(incFails, freshFails, dumps, maxDumps, dumpedParity) {
				case "inv":
					dumps++
					report.Dumped = h.dumpStep(dumpDir, "inv", step, current, next)
				case "parity":
					dumpedParity = true
					report.Dumped = h.dumpStep(dumpDir, "parity", step, current, next)
				}
			}
			reports = append(reports, report)
			freshTree.Release()
			tree = incTree
			current = next
		}
	}
	tree.Release()
	cTree.Close()
	return reports
}

// dumpKind chooses the dump for one step: "inv" for an incremental-side
// failure while invariant dumps remain, "parity" for a fresh-only failure
// while the parity slot remains, and "" otherwise. A step failing on both
// sides never takes the parity slot, so -max-dumps 0 suppresses invariant
// triage and the first fresh-only failure still gets the parity dump. The
// caller updates dumps after "inv" and dumpedParity after "parity".
func dumpKind(incFails, freshFails bool, dumps, maxDumps int, dumpedParity bool) string {
	if incFails && dumps < maxDumps {
		return "inv"
	}
	if freshFails && !incFails && !dumpedParity {
		return "parity"
	}
	return ""
}

// d8FailureSides reports which counterpart side of a D8 verdict failed:
// the incremental side, the fresh side, or both.
func d8FailureSides(verdict editsession.D8Verdict) (incFails, freshFails bool) {
	for _, failed := range verdict.FailedComparisons {
		switch failed {
		case "go_incremental_equals_go_fresh", "go_incremental_equals_c_incremental", "go_incremental_error_agrees_c_incremental":
			incFails = true
		case "go_fresh_equals_c_fresh", "go_fresh_error_agrees_c_fresh":
			freshFails = true
		}
	}
	if len(verdict.Missing) > 0 && !verdict.Pass {
		// A missing required digest fails its whole side; dump selection
		// treats a missing incremental digest as an incremental failure
		// and any other missing digest as a fresh failure.
		for _, missing := range verdict.Missing {
			if missing == "c_incremental_digest" || missing == "go_incremental_digest" {
				incFails = true
			} else {
				freshFails = true
			}
		}
	}
	return incFails, freshFails
}

// needsOneStepProbe reports whether a replayed step should be probed as a
// one-step reproducer. On an ErrReuse comparison the D8 verdict decides:
// an incremental-side failure probes whatever GoIncEqualsFresh is (Go
// incremental and fresh can agree with each other while both disagree
// with incremental C). Clean comparisons keep the Go-versus-Go gate.
func needsOneStepProbe(verdict editsession.D8Verdict, goIncEqualsFresh bool) bool {
	if verdict.Comparison == editsession.D8ComparisonErrReuse {
		incFails, _ := d8FailureSides(verdict)
		return incFails
	}
	return !goIncEqualsFresh
}

// oneStepCompare selects the one-step predicate for a D8 comparison: the
// D8-aware ErrReuse predicate under err_reuse, and the plain Go
// incremental-versus-fresh predicate under clean.
func (h *harness) oneStepCompare(comparison editsession.D8Comparison) func(before, after []byte, route string) (bool, bool) {
	if comparison == editsession.D8ComparisonErrReuse {
		return h.errReuseIncrementalCompare
	}
	return h.incrementalCompare
}

// replayOneStepProbe is replaySession's one-step probe: when the
// verdict requires a probe it runs the predicate oneStepCompare
// selects for the verdict's comparison; nil when no probe is required.
func (h *harness) replayOneStepProbe(verdict editsession.D8Verdict, goIncEqualsFresh bool, before, after []byte, route string) *bool {
	if h.replayProbeStage != nil {
		return h.replayProbeStage(verdict, goIncEqualsFresh, before, after, route)
	}
	if !needsOneStepProbe(verdict, goIncEqualsFresh) {
		return nil
	}
	oneStep, _ := h.oneStepCompare(verdict.Comparison)(before, after, route)
	return &oneStep
}

// triageComparison returns the D8 comparison a triage step is shrunk
// under: err_reuse when the step recorded it, clean otherwise.
func triageComparison(step StepReport) editsession.D8Comparison {
	if step.D8Comparison == string(editsession.D8ComparisonErrReuse) {
		return editsession.D8ComparisonErrReuse
	}
	return editsession.D8ComparisonClean
}

// triageIncMin is triage's incremental shrink for a dumped invariant
// step: it shrinks under the step's comparison with the predicate
// oneStepCompare selects for that comparison.
func (h *harness) triageIncMin(step StepReport, before, after []byte, route string, maxTests int, timeout time.Duration) IncMinResult {
	comparison := triageComparison(step)
	return h.minimizeIncrementalWith(before, after, route, maxTests, timeout, comparison, h.oneStepCompare(comparison))
}

// sessionTriageClass maps a replayed step to its triage finding using the
// shared D8 verdict: "" for no finding (including a permitted ErrReuse C
// split), "invariant" when the incremental counterpart comparison failed,
// and "edited-parity" when only the fresh counterpart failed. Reports
// without a recorded D8 comparison fall back to the literal Go-versus-Go
// observation, which remains available as an explicit diagnostic.
func sessionTriageClass(step StepReport) string {
	if step.D8Comparison == "" {
		if !step.GoIncEqualsFresh {
			return "invariant"
		}
		if !step.GoFreshEqualsC {
			return "edited-parity"
		}
		return ""
	}
	if step.D8Pass {
		return ""
	}
	if step.D8Comparison == string(editsession.D8ComparisonErrReuse) {
		if step.GoIncEqualsCIncremental && step.GoIncHasError == step.CIncHasError {
			return "edited-parity"
		}
		return "invariant"
	}
	if !step.GoIncEqualsFresh {
		return "invariant"
	}
	return "edited-parity"
}

func (h *harness) dumpStep(dir, kind string, step int, before, after []byte) string {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "dump failed: " + err.Error()
	}
	base := filepath.Join(dir, fmt.Sprintf("%s-%s-step%02d", h.name, kind, step))
	if err := os.WriteFile(base+".before", before, 0o644); err != nil {
		return "dump failed: " + err.Error()
	}
	if err := os.WriteFile(base+".after", after, 0o644); err != nil {
		return "dump failed: " + err.Error()
	}
	return base
}

func (h *harness) incrementalCompare(before, after []byte, route string) (differs, ok bool) {
	inc, fresh, ok := h.incrementalDigests(before, after, route)
	return ok && inc != fresh, ok
}

// errReuseIncrementalInteresting reports whether a verdict is an
// incremental-side failure under the ErrReuse comparison. A permitted
// split (Go incremental != Go fresh, matching C's own split) passes D8
// and is not interesting, even though the Go-only predicate accepts it.
func errReuseIncrementalInteresting(verdict editsession.D8Verdict) bool {
	if verdict.Comparison != editsession.D8ComparisonErrReuse {
		return false
	}
	incFails, _ := d8FailureSides(verdict)
	return incFails
}

// parseErrReuseD8Input is the parse stage of errReuseIncrementalCompare:
// it parses before and after with Go and with pinned C (fresh and
// incremental for each) and returns the D8Input for DecideD8 with this
// grammar's ErrReuse certificate. ok is false when any parse or digest
// fails.
func (h *harness) parseErrReuseD8Input(before, after []byte, route string) (editsession.D8Input, bool) {
	start, oldEnd, newEnd := diffEdit(before, after)
	parser, err := h.newParser(route)
	if err != nil {
		return editsession.D8Input{}, false
	}
	oldTree, err := h.parseGo(parser, before, nil)
	if err != nil || oldTree == nil {
		return editsession.D8Input{}, false
	}
	if reason := oldTree.ParseStopReason(); reason != gotreesitter.ParseStopAccepted {
		oldTree.Release()
		return editsession.D8Input{}, false
	}
	oldHasError := oldTree.RootNode().HasError()
	oldTree.Edit(gotreesitter.InputEdit{
		StartByte: uint32(start), OldEndByte: uint32(oldEnd), NewEndByte: uint32(newEnd),
		StartPoint: editsession.PointAt(before, start), OldEndPoint: editsession.PointAt(before, oldEnd),
		NewEndPoint: editsession.PointAt(after, newEnd),
	})
	incTree, err := h.parseGo(parser, after, oldTree)
	if incTree != oldTree {
		oldTree.Release()
	}
	if err != nil || incTree == nil {
		if incTree != nil {
			incTree.Release()
		}
		return editsession.D8Input{}, false
	}
	incDigest := goDigest(incTree, h.lang)
	incHasError := incTree.RootNode().HasError()
	incStop := incTree.ParseStopReason()
	freshTree, err := h.parseGo(parser, after, nil)
	if err != nil || freshTree == nil {
		if freshTree != nil {
			freshTree.Release()
		}
		incTree.Release()
		return editsession.D8Input{}, false
	}
	freshDigest := goDigest(freshTree, h.lang)
	freshHasError := freshTree.RootNode().HasError()
	freshStop := freshTree.ParseStopReason()
	freshTree.Release()
	incTree.Release()
	if incStop != gotreesitter.ParseStopAccepted || freshStop != gotreesitter.ParseStopAccepted {
		return editsession.D8Input{}, false
	}
	if incDigest == "" || strings.HasPrefix(incDigest, "error:") || freshDigest == "" || strings.HasPrefix(freshDigest, "error:") {
		return editsession.D8Input{}, false
	}
	cOld := h.cParser.Parse(before, nil)
	if cOld == nil || cOld.RootNode() == nil {
		if cOld != nil {
			cOld.Close()
		}
		return editsession.D8Input{}, false
	}
	cEdit := sitter.InputEdit{
		StartByte: uint(start), OldEndByte: uint(oldEnd), NewEndByte: uint(newEnd),
		StartPosition: cPoint(editsession.PointAt(before, start)), OldEndPosition: cPoint(editsession.PointAt(before, oldEnd)),
		NewEndPosition: cPoint(editsession.PointAt(after, newEnd)),
	}
	cOld.Edit(&cEdit)
	cIncTree := h.cParser.Parse(after, cOld)
	cOld.Close()
	if cIncTree == nil || cIncTree.RootNode() == nil {
		if cIncTree != nil {
			cIncTree.Close()
		}
		return editsession.D8Input{}, false
	}
	cIncDigest, cErr := cgoharness.COracleDeepDigest(cIncTree)
	cIncHasError := cIncTree.RootNode().HasError()
	cIncTree.Close()
	if cErr != nil {
		return editsession.D8Input{}, false
	}
	cFresh, err := h.parseC(after)
	if err != nil || cFresh == nil {
		return editsession.D8Input{}, false
	}
	cFreshDigest, cFreshHasError := cFresh.digest, cFresh.hasError
	cFresh.tree.Close()
	return editsession.D8Input{
		ErrReuse:               h.errReuseCertified(),
		OldTreeHasError:        oldHasError,
		GoIncrementalHasError:  incHasError,
		GoFreshHasError:        freshHasError,
		CIncrementalHasError:   cIncHasError,
		CFreshHasError:         cFreshHasError,
		GoIncrementalDigest:    incDigest,
		GoFreshDigest:          freshDigest,
		CIncrementalDigest:     cIncDigest,
		CFreshDigest:           cFreshDigest,
		GoIncrementalAvailable: true,
		GoFreshAvailable:       true,
		CIncrementalAvailable:  true,
		CFreshAvailable:        true,
	}, true
}

// errReuseIncrementalCompare applies DecideD8 to the D8Input from the
// (possibly injected) parse stage and reports whether the incremental
// side fails under ErrReuse.
func (h *harness) errReuseIncrementalCompare(before, after []byte, route string) (interesting, ok bool) {
	parse := h.errReuseParseStage
	if parse == nil {
		parse = h.parseErrReuseD8Input
	}
	in, ok := parse(before, after, route)
	if !ok {
		return false, false
	}
	verdict := editsession.DecideD8(in)
	return errReuseIncrementalInteresting(verdict), true
}

// cIncrementalDigest computes the incremental C digest of after: a fresh
// C parse of before, the single edit that turns before into after, and a
// reparse of after. ok is false when any C parse or digest fails.
func (h *harness) cIncrementalDigest(before, after []byte) (digest string, hasError bool, ok bool) {
	start, oldEnd, newEnd := diffEdit(before, after)
	cOld := h.cParser.Parse(before, nil)
	if cOld == nil || cOld.RootNode() == nil {
		if cOld != nil {
			cOld.Close()
		}
		return "", false, false
	}
	cEdit := sitter.InputEdit{
		StartByte: uint(start), OldEndByte: uint(oldEnd), NewEndByte: uint(newEnd),
		StartPosition: cPoint(editsession.PointAt(before, start)), OldEndPosition: cPoint(editsession.PointAt(before, oldEnd)),
		NewEndPosition: cPoint(editsession.PointAt(after, newEnd)),
	}
	cOld.Edit(&cEdit)
	cIncTree := h.cParser.Parse(after, cOld)
	cOld.Close()
	if cIncTree == nil || cIncTree.RootNode() == nil {
		if cIncTree != nil {
			cIncTree.Close()
		}
		return "", false, false
	}
	digest, err := cgoharness.COracleDeepDigest(cIncTree)
	hasError = cIncTree.RootNode().HasError()
	cIncTree.Close()
	if err != nil {
		return "", false, false
	}
	return digest, hasError, true
}

// goIncrementalFreshDigests carries the Go incremental and fresh digests
// of after together with their error states and the old tree's.
type goIncrementalFreshDigests struct {
	incDigest     string
	freshDigest   string
	incHasError   bool
	freshHasError bool
	oldHasError   bool
}

// incrementalDigests parses before fresh, applies the single edit that turns
// before into after, reparses incrementally, and returns the digests of the
// incremental tree and of a fresh parse of after. ok is false when a parse
// fails or does not stop at an accepted state.
func (h *harness) incrementalDigests(before, after []byte, route string) (incDigest, freshDigest string, ok bool) {
	d, ok := h.incrementalDigestsAndErrors(before, after, route)
	return d.incDigest, d.freshDigest, ok
}

// incrementalDigestsAndErrors is incrementalDigests plus the error states
// the final shrink report feeds to DecideD8.
func (h *harness) incrementalDigestsAndErrors(before, after []byte, route string) (goIncrementalFreshDigests, bool) {
	start, oldEnd, newEnd := diffEdit(before, after)
	parser, err := h.newParser(route)
	if err != nil {
		return goIncrementalFreshDigests{}, false
	}
	oldTree, err := h.parseGo(parser, before, nil)
	if err != nil || oldTree == nil {
		return goIncrementalFreshDigests{}, false
	}
	if reason := oldTree.ParseStopReason(); reason != gotreesitter.ParseStopAccepted {
		oldTree.Release()
		return goIncrementalFreshDigests{}, false
	}
	oldHasError := oldTree.RootNode().HasError()
	oldTree.Edit(gotreesitter.InputEdit{
		StartByte: uint32(start), OldEndByte: uint32(oldEnd), NewEndByte: uint32(newEnd),
		StartPoint: editsession.PointAt(before, start), OldEndPoint: editsession.PointAt(before, oldEnd),
		NewEndPoint: editsession.PointAt(after, newEnd),
	})
	incTree, err := h.parseGo(parser, after, oldTree)
	if incTree != oldTree {
		oldTree.Release()
	}
	if err != nil || incTree == nil {
		return goIncrementalFreshDigests{}, false
	}
	defer incTree.Release()
	freshTree, err := h.parseGo(parser, after, nil)
	if err != nil || freshTree == nil {
		return goIncrementalFreshDigests{}, false
	}
	defer freshTree.Release()
	if incTree.ParseStopReason() != gotreesitter.ParseStopAccepted || freshTree.ParseStopReason() != gotreesitter.ParseStopAccepted {
		return goIncrementalFreshDigests{}, false
	}
	return goIncrementalFreshDigests{
		incDigest:     goDigest(incTree, h.lang),
		freshDigest:   goDigest(freshTree, h.lang),
		incHasError:   incTree.RootNode().HasError(),
		freshHasError: freshTree.RootNode().HasError(),
		oldHasError:   oldHasError,
	}, true
}

// diffEdit returns the single contiguous edit that turns before into after.
func diffEdit(before, after []byte) (start, oldEnd, newEnd int) {
	limit := len(before)
	if len(after) < limit {
		limit = len(after)
	}
	for start < limit && before[start] == after[start] {
		start++
	}
	for start > 0 && start < len(before) && !utf8.RuneStart(before[start]) {
		start--
	}
	suffix := 0
	for suffix < len(before)-start && suffix < len(after)-start && before[len(before)-1-suffix] == after[len(after)-1-suffix] {
		suffix++
	}
	for suffix > 0 && len(before)-suffix < len(before) && !utf8.RuneStart(before[len(before)-suffix]) {
		suffix--
	}
	return start, len(before) - suffix, len(after) - suffix
}

// ---------------------------------------------------------------------------
// Multi-edit chain shrinking.

type ChainEdit struct {
	Start       int    `json:"start"`
	OldEnd      int    `json:"old_end"`
	Replacement string `json:"replacement"`
}

type recordedChainEdit struct {
	ChainEdit
	Before []byte
}

type ChainMinResult struct {
	K              int         `json:"k"`
	Start          []byte      `json:"-"`
	StartText      string      `json:"start_text"`
	Edits          []ChainEdit `json:"edits"`
	BeforeBytes    int         `json:"before_bytes"`
	AfterBytes     int         `json:"after_bytes"`
	Tests          int         `json:"tests"`
	BudgetExceeded bool        `json:"budget_exceeded,omitempty"`
	Error          string      `json:"error,omitempty"`
}

// minimizeChain captures the receipt edits through step and minimizes the
// shortest failing suffix, then its starting text and edit sequence.
func (h *harness) minimizeChain(seed []byte, step int, route string, maxTests int, timeout time.Duration) (ChainMinResult, error) {
	if step < 1 || step > 3*editsession.StepsPerEditClass {
		return ChainMinResult{}, fmt.Errorf("-step must be between 1 and %d", 3*editsession.StepsPerEditClass)
	}
	if len(seed) == 0 {
		seed = []byte("\n")
	}
	recorded := recordSessionEdits(seed, step)
	result := ChainMinResult{}
	budget := newShrinkBudget(maxTests, timeout)
	tryChain := func(start []byte, edits []ChainEdit) bool {
		if !budget.enter() {
			result.BudgetExceeded = true
			return false
		}
		differs, ok := h.chainDiffers(start, edits, route)
		return ok && differs
	}

	// Ascending linear search: the first reproducing suffix is the
	// shortest one. Reproduction need not be monotonic, so every smaller
	// suffix is tested first. K keeps this original suffix length even
	// after later shrinking drops edits from the chain.
	k, found, completed := shortestSuffix(step, recorded, budget.exhausted, func(first recordedChainEdit, edits []ChainEdit) bool {
		return tryChain(first.Before, edits)
	})
	result.BudgetExceeded = budget.exhausted()
	result.Tests = budget.tests
	if found {
		result.K = k
		result.Start = append([]byte(nil), recorded[step-k].Before...)
		result.Edits = recordedChainEdits(recorded[step-k:])
	} else if !completed {
		result.Error = "shrink budget exhausted before the shortest failing suffix was verified; no shortest-suffix claim is made"
		return result, nil
	} else {
		result.Error = "no failing edit chain found at the requested session step"
		return result, nil
	}

	startText := result.Start
	chain := result.Edits
	shrinkStart := func(src []byte, edits []ChainEdit) ([]byte, []ChainEdit) {
		units := make([]chainChar, 0, len(splitChars(src)))
		offset := 0
		for _, part := range splitChars(src) {
			units = append(units, chainChar{bytes: part, start: offset, end: offset + len(part)})
			offset += len(part)
		}
		interesting := func(candidate []chainChar) bool {
			candidateText, candidateEdits, ok := chainTextAfterRemovals(src, edits, candidate)
			if !ok {
				return false
			}
			differs, valid := h.chainDiffers(candidateText, candidateEdits, route)
			return valid && differs
		}
		units = ddmin(units, interesting, budget)
		candidateText, candidateEdits, ok := chainTextAfterRemovals(src, edits, units)
		if !ok {
			return src, edits
		}
		return candidateText, candidateEdits
	}

	// Removing a chain edit is an additional reduction dimension. Keep the
	// final edit, and translate later offsets back across each omitted edit.
	for {
		beforeText, beforeCount := len(startText), len(chain)
		startText, chain = shrinkStart(startText, chain)
		if len(chain) <= 1 || budget.exhausted() {
			break
		}
		indexes := make([]int, len(chain)-1)
		for i := range indexes {
			indexes[i] = i
		}
		interestingEdits := func(kept []int) bool {
			candidate := dropChainEdits(chain, kept)
			if candidate == nil {
				return false
			}
			differs, ok := h.chainDiffers(startText, candidate, route)
			return ok && differs
		}
		kept := ddmin(indexes, interestingEdits, budget)
		if candidate := dropChainEdits(chain, kept); candidate != nil {
			chain = candidate
		}
		if budget.exhausted() || (len(startText) == beforeText && len(chain) == beforeCount) {
			break
		}
	}
	result.Start = append([]byte(nil), startText...)
	result.StartText = string(startText)
	result.Edits = chain
	result.BeforeBytes = len(startText)
	result.AfterBytes = len(applyChain(startText, chain))
	result.BudgetExceeded = budget.exhausted()
	result.Tests = budget.tests
	return result, nil
}

// shortestSuffix tests suffixes of the recorded chain in ascending length
// order and stops at the first that try reproduces. completed is false when
// stopped reported exhaustion before a match: no shortest-suffix claim may
// be made then, as distinct from exhausting every suffix.
func shortestSuffix(step int, recorded []recordedChainEdit, stopped func() bool, try func(first recordedChainEdit, edits []ChainEdit) bool) (k int, found bool, completed bool) {
	for k := 1; k <= step; k++ {
		if stopped != nil && stopped() {
			return 0, false, false
		}
		first := recorded[step-k]
		edits := recordedChainEdits(recorded[step-k:])
		if try(first, edits) {
			return k, true, true
		}
	}
	return 0, false, true
}

type chainChar struct {
	bytes []byte
	start int
	end   int
}

func recordSessionEdits(seed []byte, through int) []recordedChainEdit {
	current := append([]byte(nil), seed...)
	recorded := make([]recordedChainEdit, 0, through)
	step := 0
	for _, class := range []string{"insert", "replace", "delete"} {
		for classStep := 0; classStep < editsession.StepsPerEditClass && step < through; classStep++ {
			site := classStep % editsession.SitesPerEditClass
			start, oldEnd, replacement := editsession.SelectEdit(current, class, site)
			recorded = append(recorded, recordedChainEdit{
				ChainEdit: ChainEdit{Start: start, OldEnd: oldEnd, Replacement: string(replacement)},
				Before:    append([]byte(nil), current...),
			})
			current = editsession.ApplyEdit(current, start, oldEnd, replacement)
			step++
		}
	}
	return recorded
}

func recordedChainEdits(recorded []recordedChainEdit) []ChainEdit {
	out := make([]ChainEdit, len(recorded))
	for i := range recorded {
		out[i] = recorded[i].ChainEdit
	}
	return out
}

func (h *harness) chainDiffers(start []byte, edits []ChainEdit, route string) (differs, ok bool) {
	parser, err := h.newParser(route)
	if err != nil {
		return false, false
	}
	tree, err := h.parseGo(parser, start, nil)
	if err != nil || tree == nil {
		if tree != nil {
			tree.Release()
		}
		return false, false
	}
	if tree.ParseStopReason() != gotreesitter.ParseStopAccepted {
		tree.Release()
		return false, false
	}
	current := append([]byte(nil), start...)
	for _, edit := range edits {
		if edit.Start < 0 || edit.OldEnd < edit.Start || edit.OldEnd > len(current) {
			tree.Release()
			return false, false
		}
		replacement := []byte(edit.Replacement)
		next := editsession.ApplyEdit(current, edit.Start, edit.OldEnd, replacement)
		tree.Edit(gotreesitter.InputEdit{
			StartByte: uint32(edit.Start), OldEndByte: uint32(edit.OldEnd), NewEndByte: uint32(edit.Start + len(replacement)),
			StartPoint: editsession.PointAt(current, edit.Start), OldEndPoint: editsession.PointAt(current, edit.OldEnd),
			NewEndPoint: editsession.PointAt(next, edit.Start+len(replacement)),
		})
		incTree, parseErr := h.parseGo(parser, next, tree)
		if incTree != tree {
			tree.Release()
		}
		if parseErr != nil || incTree == nil {
			if incTree != nil {
				incTree.Release()
			}
			return false, false
		}
		if incTree.ParseStopReason() != gotreesitter.ParseStopAccepted {
			incTree.Release()
			return false, false
		}
		tree = incTree
		current = next
	}
	incDigest := goDigest(tree, h.lang)
	tree.Release()
	fresh, err := h.parseGo(parser, current, nil)
	if err != nil || fresh == nil {
		if fresh != nil {
			fresh.Release()
		}
		return false, false
	}
	defer fresh.Release()
	if fresh.ParseStopReason() != gotreesitter.ParseStopAccepted {
		return false, false
	}
	return incDigest != goDigest(fresh, h.lang), true
}

func applyChain(start []byte, edits []ChainEdit) []byte {
	current := append([]byte(nil), start...)
	for _, edit := range edits {
		if edit.Start < 0 || edit.OldEnd < edit.Start || edit.OldEnd > len(current) {
			return nil
		}
		current = editsession.ApplyEdit(current, edit.Start, edit.OldEnd, []byte(edit.Replacement))
	}
	return current
}

// adjustEditOffsetsForRemoval removes [removeStart, removeEnd) from the initial
// text and translates every edit through that deletion. It rejects a deletion
// that consumes bytes an edit needs to replace.
func adjustEditOffsetsForRemoval(edits []ChainEdit, removeStart, removeEnd int) ([]ChainEdit, bool) {
	if removeStart < 0 || removeEnd <= removeStart {
		return nil, false
	}
	out := append([]ChainEdit(nil), edits...)
	start, end := removeStart, removeEnd
	width := end - start
	for i := range out {
		edit := &out[i]
		if edit.Start < 0 || edit.OldEnd < edit.Start {
			return nil, false
		}
		if start < edit.OldEnd && end > edit.Start {
			return nil, false
		}
		if end <= edit.Start {
			edit.Start -= width
			edit.OldEnd -= width
			continue
		}
		if start >= edit.OldEnd {
			delta := len(edit.Replacement) - (edit.OldEnd - edit.Start)
			start += delta
			end += delta
			continue
		}
		return nil, false
	}
	return out, true
}

func chainTextAfterRemovals(src []byte, edits []ChainEdit, kept []chainChar) ([]byte, []ChainEdit, bool) {
	var text []byte
	for _, unit := range kept {
		text = append(text, unit.bytes...)
	}
	var removed [][2]int
	cursor := 0
	for _, unit := range kept {
		if unit.start > cursor {
			removed = append(removed, [2]int{cursor, unit.start})
		}
		cursor = unit.end
	}
	if cursor < len(src) {
		removed = append(removed, [2]int{cursor, len(src)})
	}
	adjusted := append([]ChainEdit(nil), edits...)
	for i := len(removed) - 1; i >= 0; i-- {
		var ok bool
		adjusted, ok = adjustEditOffsetsForRemoval(adjusted, removed[i][0], removed[i][1])
		if !ok {
			return nil, nil, false
		}
	}
	return text, adjusted, true
}

// dropChainEdits returns a chain retaining the requested pre-final edits and
// always keeps the final edit. nil means the offset translation was ambiguous.
func dropChainEdits(edits []ChainEdit, kept []int) []ChainEdit {
	if len(edits) == 0 {
		return nil
	}
	keep := make(map[int]bool, len(kept)+1)
	for _, i := range kept {
		keep[i] = true
	}
	keep[len(edits)-1] = true
	out := append([]ChainEdit(nil), edits...)
	for i := len(out) - 2; i >= 0; i-- {
		if keep[i] {
			continue
		}
		out, _ = removeChainEdit(out, i)
		if out == nil {
			return nil
		}
	}
	return out
}

// removeChainEdit drops edits[index] and translates every following edit
// into the candidate text without it. The affected interval is the removed
// edit's replacement bytes, tracked in the original evolving text: an
// intervening edit wholly before it moves the interval, so a later edit is
// always tested against where the omitted bytes now sit, never against
// their stale coordinates. Boundary behavior is defined as follows: an
// insertion at the interval start stays before it, and an insertion at its
// end moves after the restored old bytes. For a zero-length interval (the
// removed edit was a deletion) an insertion at the point, or an edit
// spanning it, is ambiguous and rejected conservatively.
func removeChainEdit(edits []ChainEdit, index int) ([]ChainEdit, bool) {
	if index < 0 || index >= len(edits)-1 {
		return nil, false
	}
	removed := edits[index]
	if removed.Start < 0 || removed.OldEnd < removed.Start {
		return nil, false
	}
	// Residual offset between the original text (removed edit applied)
	// and the candidate text (removed edit omitted) after the interval.
	delta := (removed.OldEnd - removed.Start) - len(removed.Replacement)
	aStart := removed.Start
	aEnd := aStart + len(removed.Replacement)
	out := append([]ChainEdit(nil), edits...)
	for i := index + 1; i < len(out); i++ {
		next := &out[i]
		start, oldEnd := next.Start, next.OldEnd
		if start < 0 || oldEnd < start {
			return nil, false
		}
		if aStart == aEnd {
			if start == oldEnd && start == aStart {
				return nil, false
			}
			if start < aStart && oldEnd > aStart {
				return nil, false
			}
		} else if start < aEnd && oldEnd > aStart {
			// Overlap with the affected interval, including an insertion
			// strictly inside it.
			return nil, false
		}
		editDelta := len(next.Replacement) - (oldEnd - start)
		switch {
		case oldEnd <= aStart:
			// Wholly before the interval: candidate offsets are unchanged,
			// and the interval advances in the original evolving text.
			aStart += editDelta
			aEnd += editDelta
		case start >= aEnd:
			// Wholly after the interval: translate by the original
			// removal delta; the interval does not move.
			next.Start += delta
			next.OldEnd += delta
		default:
			return nil, false
		}
		if next.Start < 0 || next.OldEnd < next.Start {
			return nil, false
		}
	}
	out = append(out[:index], out[index+1:]...)
	return out, true
}

// ---------------------------------------------------------------------------
// Incremental shrinking.

// IncMinResult reports one incremental shrink.
type IncMinResult struct {
	Grammar      string `json:"grammar"`
	Route        string `json:"route"`
	Reproduced   bool   `json:"reproduced"`
	OrigBytes    int    `json:"orig_bytes"`
	MinBytes     int    `json:"min_bytes"`
	Tests        int    `json:"tests"`
	Elapsed      string `json:"elapsed"`
	Before       []byte `json:"-"`
	After        []byte `json:"-"`
	BeforeText   string `json:"before"`
	AfterText    string `json:"after"`
	GoFreshMatch bool   `json:"go_fresh_after_matches_c"`
	GoIncMatch   bool   `json:"go_inc_after_matches_c"`
	// GoIncAfterMatchesCIncremental is Go incremental against incremental
	// C on an ErrReuse shrink (its D8 counterpart); on a clean shrink the
	// counterpart is fresh C, so it equals GoIncMatch there.
	GoIncAfterMatchesCIncremental bool     `json:"go_inc_after_matches_c_incremental"`
	FailedComparisons             []string `json:"failed_comparisons,omitempty"`
	Missing                       []string `json:"missing,omitempty"`
	CHasError                     bool     `json:"c_after_has_error"`
	BudgetExceed                  bool     `json:"budget_exceeded,omitempty"`
}

type editUnit struct {
	part  byte // 'p' prefix, 's' suffix
	bytes []byte
}

// incMinFinalReport is the pure final-report decision for one minimized
// pair: the counterpart match flags plus the D8 verdict's failed and
// missing comparisons.
type incMinFinalReport struct {
	GoIncMatch                    bool
	GoFreshMatch                  bool
	GoIncAfterMatchesCIncremental bool
	FailedComparisons             []string
	Missing                       []string
}

// incMinFinalReportFor applies DecideD8 to the four digests and error
// flags of a minimized pair under the given comparison, with the real
// old tree's error state: an err_reuse report for a pair whose old tree
// is clean (and whose results are all clean) is decided under clean.
// An empty or "error:" digest counts as unavailable, matching replay,
// which DecideD8 records in Missing for the required sides.
func incMinFinalReportFor(comparison editsession.D8Comparison, oldHasError, digestsOK bool, goInc, goFresh, cInc, cFresh string, goIncHasError, goFreshHasError, cIncHasError, cFreshHasError bool) incMinFinalReport {
	errReuse := comparison == editsession.D8ComparisonErrReuse
	goIncAvailable := goInc != "" && !strings.HasPrefix(goInc, "error:")
	goFreshAvailable := goFresh != "" && !strings.HasPrefix(goFresh, "error:")
	// A failed final Go parse (!digestsOK) leaves the Go digests
	// unavailable and oldHasError at its zero value; keep the err_reuse
	// comparison so Missing still names c_incremental_digest. With
	// digestsOK=true an "error:" digest still has a known old-tree
	// state, so a clean old tree stays on the clean comparison.
	keepErrReuse := errReuse && !digestsOK && (!goIncAvailable || !goFreshAvailable)
	verdict := editsession.DecideD8(editsession.D8Input{
		ErrReuse:               errReuse,
		OldTreeHasError:        oldHasError || keepErrReuse,
		GoIncrementalHasError:  goIncHasError,
		GoFreshHasError:        goFreshHasError,
		CIncrementalHasError:   cIncHasError,
		CFreshHasError:         cFreshHasError,
		GoIncrementalDigest:    goInc,
		GoFreshDigest:          goFresh,
		CIncrementalDigest:     cInc,
		CFreshDigest:           cFresh,
		GoIncrementalAvailable: goIncAvailable,
		GoFreshAvailable:       goFreshAvailable,
		CIncrementalAvailable:  cInc != "" && !strings.HasPrefix(cInc, "error:"),
		CFreshAvailable:        cFresh != "" && !strings.HasPrefix(cFresh, "error:"),
	})
	rep := incMinFinalReport{
		GoFreshMatch:      verdict.GoFreshEqualsCFresh,
		FailedComparisons: verdict.FailedComparisons,
		Missing:           verdict.Missing,
	}
	if verdict.Comparison == editsession.D8ComparisonErrReuse {
		rep.GoIncAfterMatchesCIncremental = verdict.GoIncrementalEqualsCIncremental
		rep.GoIncMatch = rep.GoIncAfterMatchesCIncremental
	} else {
		rep.GoIncMatch = verdict.GoIncrementalEqualsCFresh
		rep.GoIncAfterMatchesCIncremental = rep.GoIncMatch
	}
	return rep
}

func (h *harness) minimizeIncremental(before, after []byte, route string, maxTests int, timeout time.Duration) IncMinResult {
	return h.minimizeIncrementalWith(before, after, route, maxTests, timeout, editsession.D8ComparisonClean, h.oneStepCompare(editsession.D8ComparisonClean))
}

func (h *harness) minimizeIncrementalWith(before, after []byte, route string, maxTests int, timeout time.Duration, comparison editsession.D8Comparison, compare func(before, after []byte, route string) (bool, bool)) IncMinResult {
	start := time.Now()
	resolved, err := resolveRoute(route)
	if err == nil {
		route = resolved
	}
	res := IncMinResult{Grammar: h.name, Route: route, OrigBytes: len(before)}
	differs, ok := compare(before, after, route)
	if !ok || !differs {
		res.Before, res.After = before, after
		res.BeforeText, res.AfterText = string(before), string(after)
		res.MinBytes = len(before)
		res.Elapsed = time.Since(start).String()
		return res
	}
	res.Reproduced = true
	s, oe, ne := diffEdit(before, after)
	removed := append([]byte(nil), before[s:oe]...)
	inserted := append([]byte(nil), after[s:ne]...)
	var units []editUnit
	for _, ch := range splitChars(before[:s]) {
		units = append(units, editUnit{part: 'p', bytes: ch})
	}
	for _, ch := range splitChars(before[oe:]) {
		units = append(units, editUnit{part: 's', bytes: ch})
	}
	build := func(us []editUnit) ([]byte, []byte) {
		var pre, suf []byte
		for _, u := range us {
			if u.part == 'p' {
				pre = append(pre, u.bytes...)
			} else {
				suf = append(suf, u.bytes...)
			}
		}
		b := append(append(append([]byte(nil), pre...), removed...), suf...)
		a := append(append(append([]byte(nil), pre...), inserted...), suf...)
		return b, a
	}
	budget := newShrinkBudget(maxTests, timeout)
	interesting := func(us []editUnit) bool {
		b, a := build(us)
		d, ok := compare(b, a, route)
		return ok && d
	}
	// Coarse pass over lines first: group units into line-sized chunks.
	units = shrinkEditUnits(units, interesting, budget)
	b, a := build(units)
	res.Before, res.After = b, a
	res.BeforeText, res.AfterText = string(b), string(a)
	res.MinBytes = len(b)
	res.BudgetExceed = budget.exhausted()
	// The final report is built whenever the pair reproduced, with an
	// empty digest for each side whose parse failed, so Missing names
	// every unavailable side instead of silently dropping the report.
	cDigest, cFreshHasError := "", false
	if c, err := h.parseC(a); err == nil && c != nil {
		budget.account()
		cDigest, cFreshHasError = c.digest, c.hasError
		res.CHasError = c.hasError
		if c.tree != nil {
			c.tree.Close()
		}
	}
	digests, digestsOK := h.incrementalDigestsAndErrors(b, a, route)
	goIncDigest, goFreshDigest := "", ""
	goIncHasError, goFreshHasError := false, false
	if digestsOK {
		budget.account()
		goIncDigest, goFreshDigest = digests.incDigest, digests.freshDigest
		goIncHasError, goFreshHasError = digests.incHasError, digests.freshHasError
	}
	cIncDigest, cIncHasError := "", false
	if comparison == editsession.D8ComparisonErrReuse {
		if d, hasError, okInc := h.cIncrementalDigest(b, a); okInc {
			budget.account()
			cIncDigest, cIncHasError = d, hasError
		}
	}
	rep := incMinFinalReportFor(comparison, digests.oldHasError, digestsOK, goIncDigest, goFreshDigest, cIncDigest, cDigest, goIncHasError, goFreshHasError, cIncHasError, cFreshHasError)
	res.GoIncMatch = rep.GoIncMatch
	res.GoFreshMatch = rep.GoFreshMatch
	res.GoIncAfterMatchesCIncremental = rep.GoIncAfterMatchesCIncremental
	res.FailedComparisons = rep.FailedComparisons
	res.Missing = rep.Missing
	res.Tests = budget.tests
	res.Elapsed = time.Since(start).String()
	return res
}

func shrinkEditUnits(units []editUnit, interesting func([]editUnit) bool, budget *shrinkBudget) []editUnit {
	// Group into lines for the first pass.
	var lines [][]editUnit
	var line []editUnit
	for _, u := range units {
		line = append(line, u)
		if len(u.bytes) == 1 && u.bytes[0] == '\n' {
			lines = append(lines, line)
			line = nil
		}
	}
	if len(line) > 0 {
		lines = append(lines, line)
	}
	flatten := func(ls [][]editUnit) []editUnit {
		var out []editUnit
		for _, l := range ls {
			out = append(out, l...)
		}
		return out
	}
	lines = ddmin(lines, func(ls [][]editUnit) bool { return interesting(flatten(ls)) }, budget)
	if budget.exhausted() {
		return flatten(lines)
	}
	return ddmin(flatten(lines), interesting, budget)
}

// ---------------------------------------------------------------------------
// Triage over one receipt.

type receiptFile struct {
	Path         string `json:"path"`
	SourceSHA256 string `json:"source_sha256"`
	Bytes        int64  `json:"bytes"`
	Pass         bool   `json:"pass"`
}

type receiptDoc struct {
	Grammar struct {
		Name string `json:"name"`
	} `json:"grammar"`
	Corpus struct {
		Files []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
			Bytes  int64  `json:"bytes"`
		} `json:"files"`
	} `json:"corpus"`
	FreshParity struct {
		Status string        `json:"status"`
		Files  []receiptFile `json:"files"`
	} `json:"fresh_parity"`
	IncrementalParity struct {
		Status string `json:"status"`
	} `json:"incremental_parity"`
	InvariantGate struct {
		IncrementalFreshFailures int `json:"incremental_fresh_failures"`
		D8ErrReuseFailures       int `json:"d8_err_reuse_failures"`
	} `json:"invariant_gate"`
}

func receiptGrammarName(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var doc receiptDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", fmt.Errorf("decode receipt %s: %w", path, err)
	}
	return doc.Grammar.Name, nil
}

// loadReceipt reads a receipt and verifies it names this harness's grammar.
// Every receipt-backed mode goes through here so a receipt for another
// grammar cannot be checked against this grammar's corpus.
func (h *harness) loadReceipt(path string) (receiptDoc, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return receiptDoc{}, err
	}
	var doc receiptDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return receiptDoc{}, fmt.Errorf("decode receipt %s: %w", path, err)
	}
	if doc.Grammar.Name == "" {
		return receiptDoc{}, fmt.Errorf("decode receipt %s: grammar name missing (unavailable evidence)", path)
	}
	if doc.Grammar.Name != h.name {
		return receiptDoc{}, fmt.Errorf("receipt grammar %q does not match harness grammar %q", doc.Grammar.Name, h.name)
	}
	return doc, nil
}

// readReceiptCorpusFile reads one corpus file named by a receipt and
// verifies it against the receipt's expected identity: the path must stay
// confined under corpus/<grammar> (including through symlinks), an expected
// SHA-256 must be present (a missing hash is explicit unavailable evidence,
// never a silent pass), the bytes must match it, and the byte count must
// match exactly (a recorded 0 only passes for a genuinely empty file).
func readReceiptCorpusFile(corpusRoot, grammar, rel, wantSHA string, wantBytes int64) ([]byte, error) {
	path, err := corpusFilePath(corpusRoot, grammar, rel)
	if err != nil {
		return nil, err
	}
	base := filepath.Join(corpusRoot, grammar)
	if resolvedBase, err := filepath.EvalSymlinks(base); err == nil {
		if resolvedPath, err := filepath.EvalSymlinks(path); err == nil {
			inside, err := filepath.Rel(resolvedBase, resolvedPath)
			if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
				return nil, fmt.Errorf("receipt path %q leaves the corpus directory", rel)
			}
		}
	}
	if strings.TrimSpace(wantSHA) == "" {
		return nil, fmt.Errorf("corpus file %s: expected sha256 unavailable (receipt records no source sha256)", rel)
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if got := sha256Hex(src); !strings.EqualFold(got, wantSHA) {
		return nil, fmt.Errorf("corpus file %s sha256 %s, receipt says %s", rel, got, wantSHA)
	}
	if wantBytes < 0 || int64(len(src)) != wantBytes {
		return nil, fmt.Errorf("corpus file %s is %d bytes, receipt says %d bytes", rel, len(src), wantBytes)
	}
	return src, nil
}

// TriageRow is one triage finding.
type TriageRow struct {
	Grammar   string        `json:"grammar"`
	Kind      string        `json:"kind"` // fresh | edited-parity | invariant
	File      string        `json:"file"`
	Step      int           `json:"step,omitempty"`
	Routes    string        `json:"routes,omitempty"`
	MinRoutes string        `json:"min_routes,omitempty"`
	Class     string        `json:"class"`
	Signature string        `json:"signature,omitempty"`
	Leaf      *LeafDiff     `json:"leaf,omitempty"`
	CHasError bool          `json:"c_has_error"`
	OrigBytes int           `json:"orig_bytes"`
	MinBytes  int           `json:"min_bytes"`
	MinPath   string        `json:"min_path,omitempty"`
	MinInput  string        `json:"min_input,omitempty"`
	Check     *CheckResult  `json:"check,omitempty"`
	OneStep   *bool         `json:"one_step_reproduces,omitempty"`
	IncMin    *IncMinResult `json:"incmin,omitempty"`
	Note      string        `json:"note,omitempty"`
}

func (h *harness) triage(cfg config, enc *json.Encoder) error {
	doc, err := h.loadReceipt(cfg.receipt)
	if err != nil {
		return err
	}
	readCorpus := func(rel, want string, wantBytes int64) ([]byte, error) {
		return readReceiptCorpusFile(cfg.corpus, h.name, rel, want, wantBytes)
	}
	dump := cfg.dumpDir
	if dump == "" {
		dump = filepath.Join(os.TempDir(), "gts_mismatch")
	}
	// Fresh parity failures.
	for i, file := range doc.FreshParity.Files {
		if file.Pass {
			continue
		}
		src, err := readCorpus(file.Path, file.SourceSHA256, file.Bytes)
		if err != nil {
			if encErr := enc.Encode(TriageRow{Grammar: h.name, Kind: "fresh", File: file.Path, Class: "corpus-error", Note: err.Error()}); encErr != nil {
				return encErr
			}
			continue
		}
		row := h.triageFresh(src, cfg, filepath.Join(dump, fmt.Sprintf("%s-fresh%d.min", h.name, i)))
		row.Kind, row.File = "fresh", file.Path
		if err := enc.Encode(row); err != nil {
			return err
		}
	}
	// Session: only when the incremental gate failed.
	if doc.IncrementalParity.Status != "fail" && doc.InvariantGate.IncrementalFreshFailures == 0 && doc.InvariantGate.D8ErrReuseFailures == 0 {
		return nil
	}
	if len(doc.Corpus.Files) == 0 {
		return nil
	}
	seedPath := doc.Corpus.Files[0].Path
	seed, err := readCorpus(seedPath, doc.Corpus.Files[0].SHA256, doc.Corpus.Files[0].Bytes)
	if err != nil {
		return enc.Encode(TriageRow{Grammar: h.name, Kind: "session", File: seedPath, Class: "corpus-error", Note: err.Error()})
	}
	route := "default"
	steps := h.replaySession(seed, route, dump, cfg.maxDumps)
	for _, step := range steps {
		if step.Error != "" {
			if err := enc.Encode(TriageRow{Grammar: h.name, Kind: "session", File: seedPath, Step: step.Step, Class: "session-error", Note: step.Error}); err != nil {
				return err
			}
			continue
		}
		if step.Dumped == "" {
			continue
		}
		if strings.HasPrefix(step.Dumped, "dump failed") {
			if err := enc.Encode(TriageRow{Grammar: h.name, Kind: "session", File: seedPath, Step: step.Step, Class: "session-error", Note: step.Dumped}); err != nil {
				return err
			}
			continue
		}
		before, errBefore := os.ReadFile(step.Dumped + ".before")
		after, errAfter := os.ReadFile(step.Dumped + ".after")
		if errBefore != nil || errAfter != nil {
			if err := enc.Encode(TriageRow{Grammar: h.name, Kind: "session", File: seedPath, Step: step.Step, Class: "session-error", Note: fmt.Sprintf("read dumped step: %v %v", errBefore, errAfter)}); err != nil {
				return err
			}
			continue
		}
		if sessionTriageClass(step) == "" {
			continue
		}
		if sessionTriageClass(step) == "invariant" {
			row := TriageRow{Grammar: h.name, Kind: "invariant", File: seedPath, Step: step.Step, OneStep: step.OneStepReproduces, CHasError: step.CHasError, OrigBytes: len(before)}
			if step.OneStepReproduces != nil && *step.OneStepReproduces {
				inc := h.triageIncMin(step, before, after, route, cfg.maxTests, cfg.timeout)
				row.IncMin = &inc
				row.MinBytes = inc.MinBytes
				row.Class = "invariant:one-step"
				minBase := step.Dumped + ".min"
				errBefore := os.WriteFile(minBase+".before", inc.Before, 0o644)
				errAfter := os.WriteFile(minBase+".after", inc.After, 0o644)
				if errBefore == nil && errAfter == nil {
					row.MinPath = minBase
				} else {
					row.Note = fmt.Sprintf("write shrunk step: %v %v", errBefore, errAfter)
				}
			} else if step.D8Comparison == string(editsession.D8ComparisonErrReuse) {
				row.Class = "invariant:incremental-c-mismatch"
			} else {
				row.Class = "invariant:needs-history"
			}
			if err := enc.Encode(row); err != nil {
				return err
			}
			continue
		}
		row := h.triageFresh(after, cfg, step.Dumped+".min")
		row.Kind, row.File, row.Step = "edited-parity", seedPath, step.Step
		if err := enc.Encode(row); err != nil {
			return err
		}
	}
	return nil
}

// spanNode is one tree node reduced to what the recovery-equivalence
// measures compare.
type spanNode struct {
	typ        string
	start, end uint32
	named      bool
	isError    bool
	isMissing  bool
}

func goSpanNodes(n *gotreesitter.Node, lang *gotreesitter.Language, out *[]spanNode) {
	if n == nil {
		return
	}
	*out = append(*out, spanNode{typ: n.Type(lang), start: n.StartByte(), end: n.EndByte(), named: n.IsNamed(), isError: n.IsError(), isMissing: n.IsMissing()})
	for i := 0; i < n.ChildCount(); i++ {
		goSpanNodes(n.Child(i), lang, out)
	}
}

func cSpanNodes(n *sitter.Node, out *[]spanNode) {
	if n == nil {
		return
	}
	*out = append(*out, spanNode{typ: n.Kind(), start: uint32(n.StartByte()), end: uint32(n.EndByte()), named: n.IsNamed(), isError: n.IsError(), isMissing: n.IsMissing()})
	for i := uint(0); i < n.ChildCount(); i++ {
		cSpanNodes(n.Child(i), out)
	}
}

type byteSpan struct{ start, end uint32 }

func errorSpans(nodes []spanNode) []byteSpan {
	var out []byteSpan
	for _, n := range nodes {
		if n.isError || n.isMissing {
			out = append(out, byteSpan{n.start, n.end})
		}
	}
	return out
}

func spansTouch(a, b byteSpan) bool {
	return a.start <= b.end && b.start <= a.end
}

// everySpanTouched reports whether each span in a overlaps or touches some
// span in b.
func everySpanTouched(a, b []byteSpan) bool {
	for _, x := range a {
		ok := false
		for _, y := range b {
			if spansTouch(x, y) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// cleanNamedSet returns the named nodes that touch no error span of either
// tree, as "type@start..end" keys.
func cleanNamedSet(nodes []spanNode, errs []byteSpan) map[string]int {
	out := map[string]int{}
	for _, n := range nodes {
		if !n.named || n.isError || n.isMissing {
			continue
		}
		touched := false
		for _, e := range errs {
			if spansTouch(byteSpan{n.start, n.end}, e) {
				touched = true
				break
			}
		}
		if !touched {
			out[fmt.Sprintf("%s@%d..%d", n.typ, n.start, n.end)]++
		}
	}
	return out
}

// RecoveryEquiv scores one text on which C reports an error against the
// candidate recovery-parity targets.
type RecoveryEquiv struct {
	Grammar        string `json:"grammar"`
	Source         string `json:"source"`
	Bytes          int    `json:"bytes"`
	CHasError      bool   `json:"c_has_error"`
	Exact          bool   `json:"exact"`
	HasErrorAgrees bool   `json:"has_error_agrees"`
	ErrorsOverlap  bool   `json:"errors_overlap"`
	CleanSubtrees  bool   `json:"clean_subtrees_equal"`
	GoErrorSpans   int    `json:"go_error_spans"`
	CErrorSpans    int    `json:"c_error_spans"`
	Error          string `json:"error,omitempty"`
}

func (h *harness) recoveryEquiv(src []byte, label string) RecoveryEquiv {
	res := RecoveryEquiv{Grammar: h.name, Source: label, Bytes: len(src)}
	c, err := h.parseC(src)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer c.tree.Close()
	res.CHasError = c.hasError
	parser, err := h.newParser("default")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	tree, err := h.parseGo(parser, src, nil)
	if err != nil || tree == nil {
		res.Error = fmt.Sprintf("Go parse: %v", err)
		return res
	}
	defer tree.Release()
	res.Exact = goDigest(tree, h.lang) == c.digest
	var goNodes, cNodes []spanNode
	goSpanNodes(tree.RootNode(), h.lang, &goNodes)
	cSpanNodes(c.tree.RootNode(), &cNodes)
	res.HasErrorAgrees = tree.RootNode().HasError() == c.hasError
	ge, ce := errorSpans(goNodes), errorSpans(cNodes)
	res.GoErrorSpans, res.CErrorSpans = len(ge), len(ce)
	res.ErrorsOverlap = len(ge) > 0 && len(ce) > 0 && everySpanTouched(ge, ce) && everySpanTouched(ce, ge)
	all := append(append([]byteSpan(nil), ge...), ce...)
	gs, cs := cleanNamedSet(goNodes, all), cleanNamedSet(cNodes, all)
	res.CleanSubtrees = len(gs) == len(cs)
	if res.CleanSubtrees {
		for k, v := range gs {
			if cs[k] != v {
				res.CleanSubtrees = false
				break
			}
		}
	}
	return res
}

// recoveryRowDecision decides what recoveryEquivMode does with one scored
// text. A failed evaluation (r.Error, including a C parse failure whose
// CHasError is still false) is unavailable evidence and is handled before
// any filtering; a successfully parsed clean C tree remains intentionally
// excluded from recovery scoring; only error trees are emitted.
func recoveryRowDecision(r RecoveryEquiv) (emit bool, unavailable bool) {
	if r.Error != "" {
		return false, true
	}
	if !r.CHasError {
		return false, false
	}
	return true, false
}

// recoveryEquivMode scores every sampled fresh-parity file of a receipt on
// which C reports an error, plus every file given by -in (a glob). Receipt
// files are authenticated against the receipt before scoring. Read, glob,
// and evaluation failures are counted as unavailable inputs, summarized on
// stderr (preserving the JSONL shape on stdout), and the first such failure
// is returned after the remaining rows are emitted.
func (h *harness) recoveryEquivMode(cfg config, enc *json.Encoder) error {
	var expected, read, compared, errorTrees, unavailable int
	var firstErr error
	defer func() {
		fmt.Fprintf(os.Stderr, "recovery-equiv: expected=%d read=%d compared=%d error_trees=%d unavailable=%d\n", expected, read, compared, errorTrees, unavailable)
	}()
	score := func(src []byte, label string) error {
		r := h.recoveryEquiv(src, label)
		emit, isUnavailable := recoveryRowDecision(r)
		if isUnavailable {
			unavailable++
			if firstErr == nil {
				firstErr = fmt.Errorf("recovery evaluation for %s failed: %s", label, r.Error)
			}
			return nil
		}
		compared++
		if !emit {
			return nil
		}
		errorTrees++
		return enc.Encode(r)
	}
	if cfg.receipt != "" {
		doc, err := h.loadReceipt(cfg.receipt)
		if err != nil {
			return err
		}
		for _, file := range doc.FreshParity.Files {
			expected++
			src, err := readReceiptCorpusFile(cfg.corpus, h.name, file.Path, file.SourceSHA256, file.Bytes)
			if err != nil {
				unavailable++
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			read++
			if err := score(src, file.Path); err != nil {
				return err
			}
		}
	}
	if cfg.in != "" {
		matches, err := filepath.Glob(cfg.in)
		if err != nil {
			return fmt.Errorf("glob %q: %w", cfg.in, err)
		}
		for _, m := range matches {
			expected++
			src, err := os.ReadFile(m)
			if err != nil {
				unavailable++
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			read++
			if err := score(src, filepath.Base(m)); err != nil {
				return err
			}
		}
	}
	return firstErr
}

// corpusFilePath joins a receipt's relative path under root/grammar and
// rejects paths that would leave that directory.
func corpusFilePath(root, grammar, rel string) (string, error) {
	base := filepath.Join(root, grammar)
	path := filepath.Join(base, filepath.FromSlash(rel))
	inside, err := filepath.Rel(base, path)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("receipt path %q leaves the corpus directory", rel)
	}
	return path, nil
}

// ReceiptFileCheck is one sampled corpus file of a receipt, checked again.
type ReceiptFileCheck struct {
	Grammar      string `json:"grammar"`
	File         string `json:"file"`
	ReceiptPass  bool   `json:"receipt_pass"`
	CHasError    bool   `json:"c_has_error"`
	DefaultMatch bool   `json:"default_match"`
	CompactMatch bool   `json:"compact_match"`
	CompactRoute string `json:"compact_route,omitempty"`
	Error        string `json:"error,omitempty"`
}

// receiptCheck re-checks every sampled fresh-parity file of one receipt,
// passing or failing, so an experiment can count both fixes and regressions.
// Each source is authenticated against the receipt (grammar, confined path,
// SHA-256, byte count) before it is parsed. An unreadable or mismatching
// source emits a failed row, the remaining rows are still emitted, and the
// aggregate failure is returned afterwards.
func (h *harness) receiptCheck(cfg config, enc *json.Encoder) error {
	doc, err := h.loadReceipt(cfg.receipt)
	if err != nil {
		return err
	}
	failures := 0
	for _, file := range doc.FreshParity.Files {
		row := ReceiptFileCheck{Grammar: h.name, File: file.Path, ReceiptPass: file.Pass, CompactRoute: "unavailable"}
		src, err := readReceiptCorpusFile(cfg.corpus, h.name, file.Path, file.SourceSHA256, file.Bytes)
		if err != nil {
			row.Error = err.Error()
			failures++
		} else {
			check := h.check(src)
			row.CHasError = check.CHasError
			row.DefaultMatch = check.Default.Match
			row.CompactMatch = false
			row.Error = check.CError
			if check.CError != "" {
				failures++
			}
		}
		if err := enc.Encode(row); err != nil {
			return err
		}
	}
	if failures > 0 {
		return fmt.Errorf("receipt-check: %d of %d files unavailable or mismatched", failures, len(doc.FreshParity.Files))
	}
	return nil
}

func (h *harness) triageFresh(src []byte, cfg config, minPath string) TriageRow {
	row := TriageRow{Grammar: h.name, OrigBytes: len(src)}
	check := h.check(src)
	row.Routes = check.Routes
	row.CHasError = check.CHasError
	if check.Default.Match {
		row.Class = "no-longer-reproduces"
		row.MinBytes = len(src)
		return row
	}
	res, err := h.minimizeFresh(src, "auto", cfg.maxTests, cfg.timeout)
	if err != nil {
		row.Class = "min-error"
		row.Note = err.Error()
		return row
	}
	row.MinBytes = res.MinBytes
	row.MinInput = res.InputText
	row.Signature = res.Signature
	minCheck := res.Check
	row.Check = &minCheck
	row.MinRoutes = res.Check.Routes
	outcome := res.Check.Default
	row.Class = classify(res.Check.CHasError, outcome)
	row.Leaf = outcome.Leaf
	if res.BudgetExceed {
		row.Note = "shrink budget exceeded"
	}
	if minPath != "" {
		if err := os.MkdirAll(filepath.Dir(minPath), 0o755); err == nil {
			if os.WriteFile(minPath, res.Input, 0o644) == nil {
				row.MinPath = minPath
			}
		}
	}
	return row
}

func cPoint(point gotreesitter.Point) sitter.Point {
	return sitter.Point{Row: uint(point.Row), Column: uint(point.Column)}
}

func goDigest(tree *gotreesitter.Tree, lang *gotreesitter.Language) string {
	if tree == nil || tree.RootNode() == nil {
		return ""
	}
	inspection, err := benchfixtures.InspectGoTree(tree.RootNode(), lang)
	if err != nil {
		return "error:" + err.Error()
	}
	return inspection.SHA256
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
