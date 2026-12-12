//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"

	sitter "github.com/tree-sitter/go-tree-sitter"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/luapattern"
)

// highlightCapture is a normalized capture for comparison between Go and C.
type highlightCapture struct {
	Name      string
	StartByte uint32
	EndByte   uint32
}

func (h highlightCapture) String() string {
	return fmt.Sprintf("@%s [%d-%d]", h.Name, h.StartByte, h.EndByte)
}

func includeHighlightCaptureName(name string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	return !strings.HasPrefix(name, "_")
}

// --- Three-tier highlight parity tracking ---
//
// Tier 1: curatedHighlightLanguages (in parity_cgo_test.go) — merge-blocking. These
//         use knownHighlightDivergence / knownHighlightGoOnly as strict
//         thresholds. Any regression fails the test.
//
// Tier 2: knownDegradedHighlight — "no new degradations" list. Non-curated
//         languages with known parity gaps. This list can shrink but not grow.
//         New languages appearing here means a regression.
//
// Tier 3: All other languages — diagnostic only (logged, never blocking).

// knownHighlightDivergence tracks C-only capture counts for curated languages
// with strict custom thresholds.
var knownHighlightDivergence = map[string]int{}

// knownHighlightGoOnly tracks Go-only capture counts for curated languages with
// strict custom thresholds.
var knownHighlightGoOnly = map[string]int{
	// All curated languages currently have 0 Go-only captures.
}

// highlightTolerance records maximum tolerated divergence counts.
type highlightTolerance struct {
	cMissing int
	goOnly   int
}

// knownDegradedHighlight is the "no new degradations" list for non-curated
// languages. Each entry records the maximum tolerated (cMissing, goOnly).
// This list can shrink (as fixes land) but must not grow (regressions block).
var knownDegradedHighlight = map[string]highlightTolerance{}

// collectGoHighlightCaptures runs a highlight query against a Go parse tree
// and returns sorted, deduplicated captures.
func collectGoHighlightCaptures(t *testing.T, lang *gotreesitter.Language, tree *gotreesitter.Tree, queryStr string, source []byte) []highlightCapture {
	t.Helper()

	q, err := gotreesitter.NewQuery(queryStr, lang)
	if err != nil {
		t.Fatalf("Go NewQuery error: %v", err)
	}

	matches := q.Execute(tree)
	var caps []highlightCapture
	for _, m := range matches {
		for _, c := range m.Captures {
			if !includeHighlightCaptureName(c.Name) {
				continue
			}
			caps = append(caps, highlightCapture{
				Name:      c.Name,
				StartByte: c.Node.StartByte(),
				EndByte:   c.Node.EndByte(),
			})
		}
	}
	return deduplicateCaptures(caps)
}

// collectCHighlightCaptures runs the same highlight query against a C parse tree
// and returns sorted, deduplicated captures.
func collectCHighlightCaptures(t *testing.T, cLang *sitter.Language, cTree *sitter.Tree, queryStr string, source []byte) []highlightCapture {
	t.Helper()

	cQuery, qErr := sitter.NewQuery(cLang, queryStr)
	if qErr != nil {
		t.Fatalf("C NewQuery error: %v", qErr)
	}
	defer cQuery.Close()

	cursor := sitter.NewQueryCursor()
	defer cursor.Close()

	cRoot := cTree.RootNode()
	matches := cursor.Matches(cQuery, cRoot, source)

	captureNames := cQuery.CaptureNames()

	var caps []highlightCapture
	for {
		m := matches.Next()
		if m == nil {
			break
		}
		if !cQueryMatchSatisfiesGeneralPredicates(m, cQuery, source) {
			continue
		}
		for _, c := range m.Captures {
			name := ""
			if int(c.Index) < len(captureNames) {
				name = captureNames[c.Index]
			}
			if !includeHighlightCaptureName(name) {
				continue
			}
			caps = append(caps, highlightCapture{
				Name:      name,
				StartByte: uint32(c.Node.StartByte()),
				EndByte:   uint32(c.Node.EndByte()),
			})
		}
	}
	return deduplicateCaptures(caps)
}

// TestCuratedParityRequiresOracle pins A10-11: a selected curated highlight
// case must complete its C-oracle setup or fail with the real error. A C
// query structure/language error, an undefined symbol while loading the C
// language, an absent query, or a missing/invalid C tree may not be turned
// into a skip. Diagnostic-only callers keep using parityReferenceSkipReason.
func TestCuratedParityRequiresOracle(t *testing.T) {
	valid := curatedOracleSetup{HasRegistryEntry: true, HasQuery: true, HasValidCTree: true}
	if failures := valid.failures(); len(failures) != 0 {
		t.Fatalf("complete curated oracle failures = %v, want none", failures)
	}

	structureErr := &sitter.QueryError{Kind: sitter.QueryErrorStructure, Offset: 7, Row: 2, Column: 3, Message: "(a (b))"}
	if got := formatCQueryError(structureErr); !strings.Contains(got, "Structure") || !strings.Contains(got, "offset=7") || !strings.Contains(got, "row=2") || !strings.Contains(got, "column=3") {
		t.Fatalf("formatCQueryError(structure) = %q, want kind/offset/row/column diagnostics", got)
	}
	undefinedSymbol := errors.New("load C language: undefined symbol: ts_parser_set_language")
	if reason := parityReferenceSkipReason(undefinedSymbol); reason == "" {
		t.Fatal("diagnostic parityReferenceSkipReason lost undefined-symbol classification for exploratory callers")
	}

	cases := []struct {
		name    string
		setup   curatedOracleSetup
		wantSub string
	}{
		{
			name:    "query structure error",
			setup:   curatedOracleSetup{HasRegistryEntry: true, HasQuery: true, HasValidCTree: true, CQueryErr: structureErr},
			wantSub: "Structure",
		},
		{
			name:    "query language error",
			setup:   curatedOracleSetup{HasRegistryEntry: true, HasQuery: true, HasValidCTree: true, CQueryErr: &sitter.QueryError{Kind: sitter.QueryErrorLanguage, Message: "language unavailable"}},
			wantSub: "Language",
		},
		{
			name:    "undefined symbol loading C language",
			setup:   curatedOracleSetup{HasRegistryEntry: true, HasQuery: true, CLanguageErr: undefinedSymbol, HasValidCTree: true},
			wantSub: "undefined symbol",
		},
		{
			name:    "absent query",
			setup:   curatedOracleSetup{HasRegistryEntry: true, HasValidCTree: true},
			wantSub: "query",
		},
		{
			name:    "nil tree",
			setup:   curatedOracleSetup{HasRegistryEntry: true, HasQuery: true},
			wantSub: "tree",
		},
		{
			name:    "missing registry entry",
			setup:   curatedOracleSetup{HasQuery: true, HasValidCTree: true},
			wantSub: "registry",
		},
		{
			name:    "SetLanguage error",
			setup:   curatedOracleSetup{HasRegistryEntry: true, HasQuery: true, HasValidCTree: true, SetLanguageErr: errors.New("C SetLanguage rejected language")},
			wantSub: "SetLanguage",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			failures := tc.setup.failures()
			if len(failures) == 0 {
				t.Fatalf("failures = %v, want a failure mentioning %q", failures, tc.wantSub)
			}
			if !strings.Contains(strings.Join(failures, ";"), tc.wantSub) {
				t.Fatalf("failures = %v, want mention of %q", failures, tc.wantSub)
			}
		})
	}
}

func TestHighlightLuaMatchPredicateUsesSharedCompiler(t *testing.T) {
	source := []byte("struct Upper { 1: string lower }\n")
	query := `((identifier) @type (#lua-match? @type "^%u"))`
	entry, ok := parityEntriesByName["thrift"]
	if !ok {
		t.Fatal("Thrift is not registered")
	}
	language := entry.Language()
	tree, err := gotreesitter.NewParser(language).Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	cLanguage, err := COracleLanguage("thrift")
	if err != nil {
		t.Fatal(err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLanguage); err != nil {
		t.Fatal(err)
	}
	cTree := cParser.Parse(source, nil)
	if cTree == nil {
		t.Fatal("C parser returned no tree")
	}
	defer cTree.Close()
	for name, captures := range map[string][]highlightCapture{
		"Go": collectGoHighlightCaptures(t, language, tree, query, source),
		"C":  collectCHighlightCaptures(t, cLanguage, cTree, query, source),
	} {
		if len(captures) != 1 || string(source[captures[0].StartByte:captures[0].EndByte]) != "Upper" {
			t.Fatalf("%s captures = %v, want only Upper", name, captures)
		}
	}
}

func cQueryMatchSatisfiesGeneralPredicates(m *sitter.QueryMatch, query *sitter.Query, source []byte) bool {
	if m == nil || query == nil {
		return true
	}
	for _, pred := range query.GeneralPredicates(m.PatternIndex) {
		switch pred.Operator {
		case "has-ancestor?", "not-has-ancestor?", "has-parent?", "not-has-parent?":
			if !outlineCAncestorOrParentPredicateSatisfied(pred, m) {
				return false
			}
		case "lua-match?":
			if len(pred.Args) != 2 || pred.Args[0].CaptureId == nil || pred.Args[1].String == nil {
				return false
			}
			text, ok := cFirstCaptureTextForID(m, *pred.Args[0].CaptureId, source)
			if !ok {
				return false
			}
			rx, err := luapattern.Compile(*pred.Args[1].String)
			if err != nil || !rx.MatchString(text) {
				return false
			}
		}
	}
	return true
}

func cFirstCaptureTextForID(m *sitter.QueryMatch, captureID uint, source []byte) (string, bool) {
	for _, c := range m.Captures {
		if uint(c.Index) != captureID {
			continue
		}
		start := uint32(c.Node.StartByte())
		end := uint32(c.Node.EndByte())
		if start > end || end > uint32(len(source)) {
			return "", false
		}
		return string(source[start:end]), true
	}
	return "", false
}

// deduplicateCaptures sorts captures by (start, end, name) and removes exact duplicates.
func deduplicateCaptures(caps []highlightCapture) []highlightCapture {
	sort.Slice(caps, func(i, j int) bool {
		if caps[i].StartByte != caps[j].StartByte {
			return caps[i].StartByte < caps[j].StartByte
		}
		if caps[i].EndByte != caps[j].EndByte {
			return caps[i].EndByte < caps[j].EndByte
		}
		return caps[i].Name < caps[j].Name
	})
	out := caps[:0]
	for i, c := range caps {
		if i > 0 && c == caps[i-1] {
			continue
		}
		out = append(out, c)
	}
	return out
}

// curatedOracleSetup records every piece of C-oracle setup a selected
// curated highlight case requires (A10-11). failures is the single decision
// used by the required path: any missing piece fails the case with its real
// error instead of skipping as an assumed ABI mismatch.
type curatedOracleSetup struct {
	HasRegistryEntry bool
	HasQuery         bool
	CLanguageErr     error
	SetLanguageErr   error
	CParseErr        error
	HasValidCTree    bool
	CQueryErr        error
}

func (s curatedOracleSetup) failures() []string {
	var failures []string
	if !s.HasRegistryEntry {
		failures = append(failures, "missing registry entry")
	}
	if !s.HasQuery {
		failures = append(failures, "missing highlight query")
	}
	if s.CLanguageErr != nil {
		failures = append(failures, fmt.Sprintf("C language load failed: %s", formatCQueryError(s.CLanguageErr)))
	}
	if s.SetLanguageErr != nil {
		failures = append(failures, fmt.Sprintf("C SetLanguage failed: %s", formatCQueryError(s.SetLanguageErr)))
	}
	if s.CParseErr != nil {
		failures = append(failures, fmt.Sprintf("C parse failed: %s", formatCQueryError(s.CParseErr)))
	}
	if !s.HasValidCTree {
		failures = append(failures, "missing or invalid C tree")
	}
	if s.CQueryErr != nil {
		failures = append(failures, fmt.Sprintf("C query compilation failed: %s", formatCQueryError(s.CQueryErr)))
	}
	return failures
}

func curatedQueryErrorKindName(kind sitter.QueryErrorKind) string {
	switch kind {
	case sitter.QueryErrorSyntax:
		return "Syntax"
	case sitter.QueryErrorNodeType:
		return "NodeType"
	case sitter.QueryErrorField:
		return "Field"
	case sitter.QueryErrorCapture:
		return "Capture"
	case sitter.QueryErrorPredicate:
		return "Predicate"
	case sitter.QueryErrorStructure:
		return "Structure"
	case sitter.QueryErrorLanguage:
		return "Language"
	default:
		return fmt.Sprintf("Kind(%d)", int(kind))
	}
}

// formatCQueryError renders a C query error with its structured kind and
// position. internal/coracle/include/tree_sitter/api.h TSQueryError*
// distinguishes syntax, node-type, field, capture, structure, and language
// errors; internal/coracle/query.go maps them onto QueryErrorKind.
func formatCQueryError(err error) string {
	if err == nil {
		return ""
	}
	var qe *sitter.QueryError
	if errors.As(err, &qe) && qe != nil {
		return fmt.Sprintf("%s (kind=%s offset=%d row=%d column=%d)", err.Error(), curatedQueryErrorKindName(qe.Kind), qe.Offset, qe.Row, qe.Column)
	}
	return err.Error()
}

// runHighlightParityForSource is the diagnostic/exploratory entry point: C
// reference setup problems that parityReferenceSkipReason classifies (such
// as an undefined symbol) skip the case. Curated required cases use
// runHighlightParityForSourceRequired instead (A10-11).
func runHighlightParityForSource(t *testing.T, tc parityCase, src []byte) (goOnlyCount, cMissingCount int) {
	t.Helper()
	return runHighlightParityForSourceMode(t, tc, src, false)
}

func runHighlightParityForSourceRequired(t *testing.T, tc parityCase, src []byte) (goOnlyCount, cMissingCount int) {
	t.Helper()
	return runHighlightParityForSourceMode(t, tc, src, true)
}

func runHighlightParityForSourceMode(t *testing.T, tc parityCase, src []byte, required bool) (goOnlyCount, cMissingCount int) {
	t.Helper()

	setup := curatedOracleSetup{}
	failRequired := func() {
		t.Fatalf("curated highlight oracle incomplete for %q: %s", tc.name, strings.Join(setup.failures(), "; "))
	}

	entry, ok := parityEntriesByName[tc.name]
	setup.HasRegistryEntry = ok
	if !ok {
		if required {
			failRequired()
		}
		t.Skipf("no registry entry for %q", tc.name)
	}
	queryStr := entry.HighlightQuery
	setup.HasQuery = queryStr != ""
	if !setup.HasQuery {
		if required {
			failRequired()
		}
		t.Skipf("no highlight query for %q", tc.name)
	}

	// --- Go side ---
	goTree, goLang, err := parseWithGo(tc, src, nil)
	if err != nil {
		t.Fatalf("Go parse error: %v", err)
	}
	defer releaseGoTree(goTree)

	goCaps := collectGoHighlightCaptures(t, goLang, goTree, queryStr, src)

	// --- C side ---
	cLang, err := ParityCLanguage(tc.name)
	if err == nil {
		err = parityCSetupFaultErr(tc.name, "load")
	}
	if err != nil {
		setup.CLanguageErr = err
		skipReason, fail := paritySetupVerdict(required, "load", err)
		if skipReason != "" {
			t.Skipf("skip C reference: %s", skipReason)
		}
		if fail {
			if required {
				failRequired()
			}
			t.Fatalf("load C parser: %v", err)
		}
	}

	cParser := sitter.NewParser()
	defer cParser.Close()
	err = cParser.SetLanguage(cLang)
	if err == nil {
		err = parityCSetupFaultErr(tc.name, "setlanguage")
	}
	if err != nil {
		setup.SetLanguageErr = err
		skipReason, fail := paritySetupVerdict(required, "setlanguage", err)
		if skipReason != "" {
			t.Skipf("skip C SetLanguage: %s", skipReason)
		}
		if fail {
			if required {
				failRequired()
			}
			t.Fatalf("C SetLanguage: %v", err)
		}
	}
	cTree := cParser.Parse(src, nil)
	setup.HasValidCTree = cTree != nil && cTree.RootNode() != nil
	if faultErr := parityCSetupFaultErr(tc.name, "parse"); faultErr != nil {
		setup.CParseErr = faultErr
		setup.HasValidCTree = false
		if cTree != nil {
			cTree.Close()
			cTree = nil
		}
		skipReason, fail := paritySetupVerdict(required, "parse", faultErr)
		if skipReason != "" {
			t.Skipf("skip C parse: %s", skipReason)
		}
		if fail {
			if required {
				failRequired()
			}
			t.Fatalf("C parse: %v", faultErr)
		}
	}
	if !setup.HasValidCTree {
		if cTree != nil {
			cTree.Close()
		}
		setup.CParseErr = errors.New("C parser returned nil tree")
		if required {
			failRequired()
		}
		t.Fatal("C parser returned nil tree")
	}
	defer cTree.Close()

	cQuery, cQueryErr := sitter.NewQuery(cLang, queryStr)
	var queryErr error
	if cQueryErr != nil {
		queryErr = cQueryErr
	} else if faultErr := parityCSetupFaultErr(tc.name, "query"); faultErr != nil {
		queryErr = faultErr
	}
	if queryErr != nil {
		setup.CQueryErr = queryErr
		if cQuery != nil {
			cQuery.Close()
			cQuery = nil
		}
		skipReason, fail := paritySetupVerdict(required, "query", queryErr)
		if skipReason != "" {
			var qe *sitter.QueryError
			if errors.As(queryErr, &qe) && qe != nil {
				t.Skipf("C query compilation error (kind=%s): %s", curatedQueryErrorKindName(qe.Kind), formatCQueryError(queryErr))
			}
			t.Skipf("C query compilation error: %s", skipReason)
		}
		if fail {
			if required {
				failRequired()
			}
			t.Fatalf("C query compilation error: %s", formatCQueryError(queryErr))
		}
	}
	if cQuery != nil {
		cQuery.Close()
	}

	cCaps := collectCHighlightCaptures(t, cLang, cTree, queryStr, src)

	// --- Compare ---
	onlyGo, onlyC := diffCaptures(goCaps, cCaps)

	for _, c := range onlyGo {
		t.Logf("  Go-only: %s %q", c, textSlice(src, c))
	}
	for _, c := range onlyC {
		t.Logf("  C-only: %s %q", c, textSlice(src, c))
	}

	if len(onlyGo) == 0 && len(onlyC) == 0 {
		t.Logf("HIGHLIGHT PARITY OK: %d captures match", len(goCaps))
	} else {
		t.Logf("highlight parity: %d match, %d Go-only, %d C-only",
			len(goCaps)-len(onlyGo), len(onlyGo), len(onlyC))
	}

	return len(onlyGo), len(onlyC)
}

// runHighlightParity runs highlight capture comparison for a single language's
// canonical smoke sample source (diagnostic entry point).
func runHighlightParity(t *testing.T, tc parityCase) (goOnlyCount, cMissingCount int) {
	t.Helper()
	return runHighlightParityForSource(t, tc, normalizedSource(tc.name, tc.source))
}

func runHighlightParityRequired(t *testing.T, tc parityCase) (goOnlyCount, cMissingCount int) {
	t.Helper()
	return runHighlightParityForSourceRequired(t, tc, normalizedSource(tc.name, tc.source))
}

// curatedHighlightCompletionFailure reports why a curated highlight run
// must fail its completion gate, or "" when every selected case completed.
// Zero selected cases (for example an unmatched -run subtest filter) must
// fail too: completed == selected == 0 would otherwise pass without
// comparing any inputs.
func curatedHighlightCompletionFailure(selected, completed int) string {
	return parityCompletionFailure("curated highlight", selected, completed)
}

// TestParityHighlight is the merge-blocking highlight parity test for
// curated languages. Failures here block CI. Every selected case must run
// to completion against a fully constructed C oracle (A10-11); the
// completion counter makes a silently skipped or aborted case visible.
func TestParityHighlight(t *testing.T) {
	selected := 0
	completed := 0
	for _, tc := range parityCases {
		if parityLanguageExcluded(tc.name) {
			continue
		}
		if !parityIncludeHighlightLanguage(tc.name) {
			continue
		}
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Count only subtests the test runner actually executes, so a
			// focused -run subtest filter does not look like missing cases.
			selected++
			goOnlyCount, cMissingCount := runHighlightParityRequired(t, tc)
			goThresh, cThresh := highlightThresholdsForLanguage(tc.name)

			// Check Go-only (false positives) against curated threshold.
			if goOnlyCount > goThresh {
				t.Errorf("Go-only captures: %d (threshold %d, %d new)",
					goOnlyCount, goThresh, goOnlyCount-goThresh)
			} else if goOnlyCount == 0 && goThresh > 0 {
				t.Logf("IMPROVED: Go-only was %d, now 0 — lower threshold for %q", goThresh, tc.name)
			}

			// Check C-missing against curated threshold.
			if cMissingCount > cThresh {
				t.Errorf("C-missing captures: %d (threshold %d, %d new)",
					cMissingCount, cThresh, cMissingCount-cThresh)
			} else if cMissingCount == 0 && cThresh > 0 {
				t.Logf("IMPROVED: C-missing was %d, now 0 — lower threshold for %q", cThresh, tc.name)
			}
			completed++
		})
	}
	if failure := curatedHighlightCompletionFailure(selected, completed); failure != "" {
		t.Fatalf("%s", failure)
	}
}

func highlightThresholdsForLanguage(name string) (goOnly, cMissing int) {
	if v, ok := knownHighlightGoOnly[name]; ok {
		goOnly = v
	}
	if v, ok := knownHighlightDivergence[name]; ok {
		cMissing = v
	}
	if tol, ok := knownDegradedHighlight[name]; ok {
		if tol.goOnly > goOnly {
			goOnly = tol.goOnly
		}
		if tol.cMissing > cMissing {
			cMissing = tol.cMissing
		}
	}
	return goOnly, cMissing
}

// TestParityHighlightAllGrammars runs highlight parity across all 206 languages
// as a diagnostic. Non-curated languages use the knownDegradedHighlight list:
// regressions (worse than recorded) fail; improvements are logged.
func TestParityHighlightAllGrammars(t *testing.T) {
	parityRequireExhaustive(t, "TestParityHighlightAllGrammars")
	for _, tc := range parityCases {
		if parityLanguageExcluded(tc.name) {
			continue
		}
		if curatedHighlightLanguages[tc.name] {
			continue // tested by TestParityHighlight
		}
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			goOnlyCount, cMissingCount := runHighlightParity(t, tc)

			tol, isDegraded := knownDegradedHighlight[tc.name]

			if goOnlyCount == 0 && cMissingCount == 0 {
				if isDegraded {
					t.Logf("IMPROVED to full parity — remove %q from knownDegradedHighlight", tc.name)
				}
				return
			}

			if !isDegraded {
				// New degradation: this language was clean but now has issues.
				t.Errorf("NEW DEGRADATION: Go-only=%d C-missing=%d — add %q to knownDegradedHighlight",
					goOnlyCount, cMissingCount, tc.name)
				return
			}

			// Check for regressions against known tolerance.
			if goOnlyCount > tol.goOnly {
				t.Errorf("Go-only REGRESSION: %d (tolerance %d)", goOnlyCount, tol.goOnly)
			}
			if cMissingCount > tol.cMissing {
				t.Errorf("C-missing REGRESSION: %d (tolerance %d)", cMissingCount, tol.cMissing)
			}

			// Log improvements.
			if goOnlyCount < tol.goOnly {
				t.Logf("Go-only improved: %d (was %d)", goOnlyCount, tol.goOnly)
			}
			if cMissingCount < tol.cMissing {
				t.Logf("C-missing improved: %d (was %d)", cMissingCount, tol.cMissing)
			}
		})
	}
}

func textSlice(src []byte, c highlightCapture) string {
	if c.StartByte < uint32(len(src)) && c.EndByte <= uint32(len(src)) {
		s := string(src[c.StartByte:c.EndByte])
		if len(s) > 40 {
			return s[:40] + "..."
		}
		return s
	}
	return ""
}

// diffCaptures returns captures only in Go and only in C.
func diffCaptures(goCaps, cCaps []highlightCapture) (onlyGo, onlyC []highlightCapture) {
	type captureKey struct {
		name      string
		startByte uint32
		endByte   uint32
	}
	key := func(c highlightCapture) captureKey {
		return captureKey{
			name:      c.Name,
			startByte: c.StartByte,
			endByte:   c.EndByte,
		}
	}

	goSet := make(map[captureKey]struct{}, len(goCaps))
	for _, c := range goCaps {
		goSet[key(c)] = struct{}{}
	}
	cSet := make(map[captureKey]struct{}, len(cCaps))
	for _, c := range cCaps {
		cSet[key(c)] = struct{}{}
	}

	for _, c := range goCaps {
		if _, ok := cSet[key(c)]; !ok {
			onlyGo = append(onlyGo, c)
		}
	}
	for _, c := range cCaps {
		if _, ok := goSet[key(c)]; !ok {
			onlyC = append(onlyC, c)
		}
	}
	return
}
