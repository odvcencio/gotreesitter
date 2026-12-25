//go:build cgo && treesitter_c_parity

package cgoharness

// Structural parity tests: compare gotreesitter parse trees against a native C
// reference parser built from grammars/languages.lock commits, node-by-node.
//
// Run with:
//   go test . -tags treesitter_c_parity -run TestParity -v
//
// Requires CGo and a C toolchain. Gated behind build tag to keep the default
// test suite zero-CGo.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	sitter "github.com/tree-sitter/go-tree-sitter"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

type parityMeta struct {
	skipReason string // non-empty = skip with this message
}

// freshLoadedLanguage decodes a new, caller-owned Language for name instead
// of copying the cached shared one: gotreesitter.Language contains lock
// state (vet copylocks), and copying it by value is both flagged and unsafe.
// grammars.LoadLanguage(name, data) (grammars/runtime/embedded_loader.go:231)
// decodes data into a new Language on every call (no cache lookup) and
// AttachLanguageSupport attaches the registered external scanner and
// external lex states for name, the same bindings the cached embedded
// loader attaches. Both arguments take the language name (e.g. "python");
// BlobByName resolves aliases and reads "<name>.bin".
func freshLoadedLanguage(t *testing.T, name string) *gotreesitter.Language {
	t.Helper()
	blob := grammars.BlobByName(name)
	if len(blob) == 0 {
		t.Fatalf("BlobByName(%q) returned no grammar blob", name)
	}
	lang, err := grammars.LoadLanguage(name, blob)
	if err != nil {
		t.Fatalf("LoadLanguage(%q): %v", name, err)
	}
	if lang == nil {
		t.Fatalf("LoadLanguage(%q) returned a nil language", name)
	}
	return lang
}

var paritySkips = map[string]parityMeta{
	// Keep this map for explicitly known structural mismatches.
	// Parse-support-specific skips (e.g. missing scanners) should not live here.
}

// knownDegradedStructural tracks currently non-parity structural languages
// within the full-coverage gate. Keep this list shrinking over time.
//
// Every entry here MUST still actually diverge from the C reference parser.
// TestParityKnownDegradedStructuralStillDiverges (parity_gate_ratchet_test.go)
// re-parses each entry's smoke sample against the C oracle in the exhaustive
// lane and fails the build if a listed language unexpectedly passes, so this
// map can only shrink truthfully going forward.
var knownDegradedStructural = map[string]string{
	// Empty: the last known structural divergence (norg's `_word` alias
	// hidden-wrapper collapse) was fixed in native reduction and alias
	// materialization.
	// Fresh-parse structural parity is now 206/206 across the curated fleet.
}

// knownDegradedNoErrorClean preserves no-error coverage for structural backlog
// entries whose current failure is tree shape, not error-node production.
var knownDegradedNoErrorClean = map[string]struct{}{}

type parityCase struct {
	name           string
	source         string
	candidateRoute *bool
}

// parityCases is built dynamically from the full language registry so that
// every grammar with a smoke sample gets parity-tested against its C reference.
// Languages without a C reference in languages.lock are skipped at test time.
var parityCases = func() []parityCase {
	var cases []parityCase
	for _, entry := range grammars.AllLanguages() {
		cases = append(cases, parityCase{
			name:   entry.Name,
			source: grammars.ParseSmokeSample(entry.Name),
		})
	}
	return cases
}()

// hasDedicatedSample reports whether the language has a hand-written smoke
// sample rather than the generic "x\n" fallback. Structural parity tests
// should skip languages using the fallback since "x\n" is not valid syntax
// for most grammars and produces meaningless tree comparisons.
var hasDedicatedSample = func() map[string]bool {
	m := make(map[string]bool, len(grammars.ParseSmokeSamples))
	for name := range grammars.ParseSmokeSamples {
		m[name] = true
	}
	return m
}()

// curatedStructuralLanguages is the merge-blocking structural parity set.
// It includes every registered language with a dedicated smoke sample. Parse
// support is evaluated lazily when a language is exercised so a focused test
// does not decode the entire grammar fleet during package initialization.
var curatedStructuralLanguages = func() map[string]bool {
	out := make(map[string]bool, len(parityCases))
	for _, tc := range parityCases {
		if !hasDedicatedSample[tc.name] {
			continue
		}
		if _, ok := parityEntriesByName[tc.name]; !ok {
			continue
		}
		out[tc.name] = true
	}
	return out
}()

var parityEntriesByName = func() map[string]grammars.LangEntry {
	entries := make(map[string]grammars.LangEntry)
	for _, entry := range grammars.AllLanguages() {
		entries[entry.Name] = entry
	}
	return entries
}()

type paritySupportLoad struct {
	once   sync.Once
	report grammars.ParseSupport
	ok     bool
}

var paritySupportCache sync.Map // map[string]*paritySupportLoad

func paritySupportForName(name string) (grammars.ParseSupport, bool) {
	value, _ := paritySupportCache.LoadOrStore(name, &paritySupportLoad{})
	load := value.(*paritySupportLoad)
	load.once.Do(func() {
		load.report, load.ok = grammars.ParseSupportFor(name)
	})
	return load.report, load.ok
}

func TestParitySupportForName(t *testing.T) {
	report, ok := paritySupportForName("groovy")
	if !ok || report.Name != "groovy" || report.Backend == grammars.ParseBackendUnsupported {
		t.Fatalf("Groovy support = (%+v, %t), want supported report", report, ok)
	}
	if cached, cachedOK := paritySupportForName("groovy"); !cachedOK || cached != report {
		t.Fatalf("cached Groovy support = (%+v, %t), want (%+v, true)", cached, cachedOK, report)
	}
	if report, ok := paritySupportForName("not-a-language"); ok || report != (grammars.ParseSupport{}) {
		t.Fatalf("missing support = (%+v, %t), want zero report and false", report, ok)
	}
}

// curatedHighlightLanguages scales independently of structural parity. Any
// registered language with a dedicated smoke sample and shipped highlight
// query is part of the merge-blocking highlight parity gate. Parse support is
// evaluated lazily when the language is exercised. Divergence thresholds are
// controlled in parity_highlight_test.go.
var curatedHighlightLanguages = func() map[string]bool {
	out := make(map[string]bool, len(parityCases))
	for _, tc := range parityCases {
		if !hasDedicatedSample[tc.name] {
			continue
		}
		entry, ok := parityEntriesByName[tc.name]
		if !ok || strings.TrimSpace(entry.HighlightQuery) == "" {
			continue
		}
		out[tc.name] = true
	}
	return out
}()

// smokeParityLanguages is the default merge-blocking parity slice. Keep it
// intentionally small and representative; GLR coverage is enforced separately
// by dedicated canary tests.
var smokeParityLanguages = map[string]bool{
	"bash":       true,
	"c":          true,
	"c_sharp":    true,
	"go":         true,
	"html":       true,
	"java":       true,
	"javascript": true,
	"python":     true,
	"rust":       true,
	"tsx":        true,
	"typescript": true,
	"yaml":       true,
}

func parityMode() string {
	raw := strings.TrimSpace(os.Getenv("GTS_PARITY_MODE"))
	switch strings.ToLower(raw) {
	case "", "smoke":
		return "smoke"
	case "top50", "tier1":
		return "top50"
	case "all", "full", "exhaustive":
		return "exhaustive"
	default:
		return "smoke"
	}
}

func parityRunExhaustive() bool {
	return parityMode() == "exhaustive"
}

func parityRunTop50() bool {
	mode := parityMode()
	return mode == "top50" || mode == "exhaustive"
}

func parityRequireExhaustive(t *testing.T, suite string) {
	t.Helper()
	if parityRunExhaustive() {
		return
	}
	t.Skipf("%s requires GTS_PARITY_MODE=exhaustive", suite)
}

func parityRequireTop50(t *testing.T, suite string) {
	t.Helper()
	if parityRunTop50() {
		return
	}
	t.Skipf("%s requires GTS_PARITY_MODE=top50 or exhaustive", suite)
}

func parityIncludeStructuralLanguage(name string) bool {
	if !curatedStructuralLanguages[name] {
		return false
	}
	if parityRunExhaustive() {
		return true
	}
	if parityMode() == "top50" {
		return top50ParityLanguageSet[name]
	}
	return smokeParityLanguages[name]
}

func parityIncludeHighlightLanguage(name string) bool {
	if !curatedHighlightLanguages[name] {
		return false
	}
	if parityRunExhaustive() {
		return true
	}
	if parityMode() == "top50" {
		return top50ParityLanguageSet[name]
	}
	return smokeParityLanguages[name]
}

// parityCompareFields gates FieldName comparison in compareNodes (a Go tree
// vs the C oracle) and compareGoNodes (Go incremental-parse output vs Go
// fresh-parse output, i.e. incremental-parse field correctness). Field
// parity is on by default: the reference runtime's
// !field_map->inherited filter (node.c:673-687) is part of the tree shape
// the locked C oracle defines, not an optional extra, so a parity run that
// silently skips it is not exercising the gate its name promises. Set
// GTS_PARITY_COMPARE_FIELDS to a falsy value (0/false/no/off) to opt back
// out for bisection.
var parityCompareFields = func() bool {
	raw := strings.TrimSpace(os.Getenv("GTS_PARITY_COMPARE_FIELDS"))
	switch strings.ToLower(raw) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}()

// parityCompareHasError gates HasError comparison in compareNodes (task
// #95). compareNodes checked type, span, IsNamed, IsMissing, child count,
// and field name, but never the error flag. That blind spot let two
// error-flag regressions through this week's gates (task #94). Set
// GTS_PARITY_COMPARE_HAS_ERROR to a truthy value (1/true/yes/on) to opt
// in, the same opt-in shape GTS_PARITY_COMPARE_FIELDS had before commit
// c16741ebf made field comparison the default. See the task #95 report
// for the measurement pass and the default-on decision.
var parityCompareHasError = func() bool {
	raw := strings.TrimSpace(os.Getenv("GTS_PARITY_COMPARE_HAS_ERROR"))
	switch strings.ToLower(raw) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}()

var parityIgnoreKnownSkips = func() bool {
	raw := strings.TrimSpace(os.Getenv("GTS_PARITY_IGNORE_KNOWN_SKIPS"))
	switch strings.ToLower(raw) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}()

var parityParallel = func() bool {
	raw := strings.TrimSpace(os.Getenv("GTS_PARITY_PARALLEL"))
	switch strings.ToLower(raw) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}()

func parityMaybeParallel(t *testing.T) {
	t.Helper()
	if parityParallel {
		t.Parallel()
	}
}

var parityExcludedLanguages = func() map[string]struct{} {
	raw := strings.TrimSpace(os.Getenv("GTS_PARITY_SKIP_LANGS"))
	if raw == "" {
		return nil
	}
	out := map[string]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		out[name] = struct{}{}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}()

func parityLanguageExcluded(name string) bool {
	if len(parityExcludedLanguages) == 0 {
		return false
	}
	_, ok := parityExcludedLanguages[name]
	return ok
}

func paritySkipReason(name string) string {
	if parityIgnoreKnownSkips {
		return ""
	}
	if reason, ok := knownDegradedStructural[name]; ok {
		return "known degraded structural parity: " + reason
	}
	if meta, ok := paritySkips[name]; ok {
		return meta.skipReason
	}
	return ""
}

// parityNoErrorSkipReason returns a skip reason for the no-error gate. Some
// structural backlog entries still have useful no-error signal, so keep those
// running while fresh/incremental structural parity remains skipped.
func parityNoErrorSkipReason(name string) string {
	if _, ok := knownDegradedNoErrorClean[name]; ok {
		return ""
	}
	return paritySkipReason(name)
}

type nodeSnapshot struct {
	Type       string
	StartByte  uint32
	EndByte    uint32
	IsNamed    bool
	IsMissing  bool
	HasError   bool
	ChildCount int
}

func snapshotGo(n *gotreesitter.Node, lang *gotreesitter.Language) nodeSnapshot {
	return nodeSnapshot{
		Type:       dumpV1GoType(n, lang),
		StartByte:  n.StartByte(),
		EndByte:    n.EndByte(),
		IsNamed:    n.IsNamed(),
		IsMissing:  n.IsMissing(),
		HasError:   n.HasError(),
		ChildCount: n.ChildCount(),
	}
}

func snapshotC(n *sitter.Node) nodeSnapshot {
	return nodeSnapshot{
		Type:       n.Kind(),
		StartByte:  uint32(n.StartByte()),
		EndByte:    uint32(n.EndByte()),
		IsNamed:    n.IsNamed(),
		IsMissing:  n.IsMissing(),
		HasError:   n.HasError(),
		ChildCount: int(n.ChildCount()),
	}
}

// paritySnapshotNode is a nodeSnapshot together with the field name under
// which its parent holds it and its snapshot children. The production
// compare and digest walks are streaming (see compareNodesWithHasError
// and parityD8GoDigest); snapshot trees remain for tests, which can feed
// synthetic trees (for example one differing only in an inner node's
// HasError) that no real parse produces.
type paritySnapshotNode struct {
	Snapshot nodeSnapshot
	Field    string
	Children []*paritySnapshotNode
}

func paritySnapshotTreeGo(n *gotreesitter.Node, lang *gotreesitter.Language) *paritySnapshotNode {
	if n == nil {
		return nil
	}
	out := &paritySnapshotNode{Snapshot: snapshotGo(n, lang)}
	for i := 0; i < n.ChildCount(); i++ {
		child := paritySnapshotTreeGo(n.Child(i), lang)
		if child != nil && parityCompareFields {
			child.Field = n.FieldNameForChild(i, lang)
		}
		out.Children = append(out.Children, child)
	}
	return out
}

func paritySnapshotTreeC(n *sitter.Node) *paritySnapshotNode {
	if n == nil {
		return nil
	}
	out := &paritySnapshotNode{Snapshot: snapshotC(n)}
	for i := 0; uint(i) < n.ChildCount(); i++ {
		child := paritySnapshotTreeC(n.Child(uint(i)))
		if child != nil && parityCompareFields {
			child.Field = n.FieldNameForChild(uint32(i))
		}
		out.Children = append(out.Children, child)
	}
	return out
}

// compareSnapshotTrees walks two snapshot trees in lockstep, appending any
// divergence with a breadcrumb path. HasError is compared only when
// compareHasError is set; the D8 detail pass sets it so a digest mismatch
// caused by an inner node's HasError always names that node.
func compareSnapshotTrees(left, right *paritySnapshotNode, path string, compareHasError bool, leftLabel, rightLabel string, errs *[]string) {
	if left == nil || right == nil {
		if left != right {
			*errs = append(*errs, fmt.Sprintf("%s: nil mismatch %s=%v %s=%v", path, leftLabel, left == nil, rightLabel, right == nil))
		}
		return
	}
	ls := left.Snapshot
	rs := right.Snapshot
	if ls.Type != rs.Type {
		*errs = append(*errs, fmt.Sprintf("%s: Type %s=%q %s=%q", path, leftLabel, ls.Type, rightLabel, rs.Type))
	}
	if ls.StartByte != rs.StartByte {
		*errs = append(*errs, fmt.Sprintf("%s: StartByte %s=%d %s=%d", path, leftLabel, ls.StartByte, rightLabel, rs.StartByte))
	}
	if ls.EndByte != rs.EndByte {
		*errs = append(*errs, fmt.Sprintf("%s: EndByte %s=%d %s=%d", path, leftLabel, ls.EndByte, rightLabel, rs.EndByte))
	}
	if ls.IsNamed != rs.IsNamed {
		*errs = append(*errs, fmt.Sprintf("%s: IsNamed %s=%v %s=%v", path, leftLabel, ls.IsNamed, rightLabel, rs.IsNamed))
	}
	if ls.IsMissing != rs.IsMissing {
		*errs = append(*errs, fmt.Sprintf("%s: IsMissing %s=%v %s=%v", path, leftLabel, ls.IsMissing, rightLabel, rs.IsMissing))
	}
	if compareHasError && ls.HasError != rs.HasError {
		*errs = append(*errs, fmt.Sprintf("%s: HasError %s=%v %s=%v", path, leftLabel, ls.HasError, rightLabel, rs.HasError))
	}
	if ls.ChildCount != rs.ChildCount {
		if leftLabel == "go" && rightLabel == "c" {
			*errs = append(*errs, fmt.Sprintf("%s: ChildCount %s=%d %s=%d (%sType=%q %sType=%q %sBytes=[%d-%d] %sBytes=[%d-%d])", path, leftLabel, ls.ChildCount, rightLabel, rs.ChildCount, leftLabel, ls.Type, rightLabel, rs.Type, leftLabel, ls.StartByte, ls.EndByte, rightLabel, rs.StartByte, rs.EndByte))
		} else {
			*errs = append(*errs, fmt.Sprintf("%s: ChildCount %s=%d %s=%d", path, leftLabel, ls.ChildCount, rightLabel, rs.ChildCount))
		}
		return
	}
	for i := 0; i < len(left.Children) && i < len(right.Children); i++ {
		childPath := fmt.Sprintf("%s[%d]", path, i)
		if parityCompareFields && left.Children[i] != nil && right.Children[i] != nil && left.Children[i].Field != right.Children[i].Field {
			*errs = append(*errs, fmt.Sprintf("%s: FieldName %s=%q %s=%q", childPath, leftLabel, left.Children[i].Field, rightLabel, right.Children[i].Field))
		}
		compareSnapshotTrees(left.Children[i], right.Children[i], childPath, compareHasError, leftLabel, rightLabel, errs)
	}
}

// parityD8SnapshotDifferences is the D8 detail walk over snapshot trees: it
// always compares HasError (compareHasError=true), independent of
// GTS_PARITY_COMPARE_HAS_ERROR.
func parityD8SnapshotDifferences(left, right *paritySnapshotNode, path string, errs *[]string) {
	compareSnapshotTrees(left, right, path, true, "go", "c", errs)
}

// parityCompareVisitHook, when non-nil, is called once per node pair the
// streaming compare walks reach. It is a test-only probe (nil otherwise)
// that lets a test prove the walk stops at a ChildCount mismatch instead
// of visiting the whole tree.
var parityCompareVisitHook func()

// compareNodes walks both trees recursively in lockstep. Any divergence is
// appended to errs with a breadcrumb path for diagnosis.
func compareNodes(goNode *gotreesitter.Node, goLang *gotreesitter.Language, cNode *sitter.Node, path string, errs *[]string) {
	compareNodesWithHasError(goNode, goLang, cNode, path, parityCompareHasError, errs)
}

// compareNodesWithHasError is compareNodes with an explicit HasError gate
// instead of the GTS_PARITY_COMPARE_HAS_ERROR default. The D8 detail pass
// calls it with compareHasError=true. It walks both trees streaming, in
// lockstep and depth-first, building no snapshot tree: it stops descending
// at the first ChildCount mismatch, as the pre-snapshot walk did, and
// produces the same messages as compareSnapshotTrees.
func compareNodesWithHasError(goNode *gotreesitter.Node, goLang *gotreesitter.Language, cNode *sitter.Node, path string, compareHasError bool, errs *[]string) {
	if parityCompareVisitHook != nil {
		parityCompareVisitHook()
	}
	if goNode == nil || cNode == nil {
		// The pre-snapshot walk panicked in snapshotGo on a nil node, so
		// nil input always failed; keep failing, even for (nil, nil),
		// instead of silently passing.
		*errs = append(*errs, fmt.Sprintf("%s: nil mismatch go=%v c=%v", path, goNode == nil, cNode == nil))
		return
	}
	gs := snapshotGo(goNode, goLang)
	cs := snapshotC(cNode)
	if gs.Type != cs.Type {
		*errs = append(*errs, fmt.Sprintf("%s: Type go=%q c=%q", path, gs.Type, cs.Type))
	}
	if gs.StartByte != cs.StartByte {
		*errs = append(*errs, fmt.Sprintf("%s: StartByte go=%d c=%d", path, gs.StartByte, cs.StartByte))
	}
	if gs.EndByte != cs.EndByte {
		*errs = append(*errs, fmt.Sprintf("%s: EndByte go=%d c=%d", path, gs.EndByte, cs.EndByte))
	}
	if gs.IsNamed != cs.IsNamed {
		*errs = append(*errs, fmt.Sprintf("%s: IsNamed go=%v c=%v", path, gs.IsNamed, cs.IsNamed))
	}
	if gs.IsMissing != cs.IsMissing {
		*errs = append(*errs, fmt.Sprintf("%s: IsMissing go=%v c=%v", path, gs.IsMissing, cs.IsMissing))
	}
	if compareHasError && gs.HasError != cs.HasError {
		*errs = append(*errs, fmt.Sprintf("%s: HasError go=%v c=%v", path, gs.HasError, cs.HasError))
	}
	if gs.ChildCount != cs.ChildCount {
		*errs = append(*errs, fmt.Sprintf("%s: ChildCount go=%d c=%d (goType=%q cType=%q goBytes=[%d-%d] cBytes=[%d-%d])", path, gs.ChildCount, cs.ChildCount, gs.Type, cs.Type, gs.StartByte, gs.EndByte, cs.StartByte, cs.EndByte))
		return
	}
	for i := 0; i < gs.ChildCount; i++ {
		childPath := fmt.Sprintf("%s[%d]", path, i)
		if parityCompareFields {
			goField := goNode.FieldNameForChild(i, goLang)
			cField := cNode.FieldNameForChild(uint32(i))
			if goField != cField {
				*errs = append(*errs, fmt.Sprintf("%s: FieldName go=%q c=%q", childPath, goField, cField))
			}
		}
		compareNodesWithHasError(goNode.Child(i), goLang, cNode.Child(uint(i)), childPath, compareHasError, errs)
	}
}

// compareGoNodes walks two gotreesitter trees recursively in lockstep.
func compareGoNodes(left *gotreesitter.Node, lang *gotreesitter.Language, right *gotreesitter.Node, path string, errs *[]string) {
	compareGoNodesWithHasError(left, lang, right, path, false, errs)
}

// compareGoNodesWithHasError is compareGoNodes with an explicit HasError
// gate. The historical compareGoNodes never compared HasError; the D8
// detail pass calls this variant with compareHasError=true.
func compareGoNodesWithHasError(left *gotreesitter.Node, lang *gotreesitter.Language, right *gotreesitter.Node, path string, compareHasError bool, errs *[]string) {
	if parityCompareVisitHook != nil {
		parityCompareVisitHook()
	}
	if left == nil || right == nil {
		if left != right {
			*errs = append(*errs, fmt.Sprintf("%s: nil mismatch left=%v right=%v", path, left == nil, right == nil))
		}
		return
	}
	ls := snapshotGo(left, lang)
	rs := snapshotGo(right, lang)
	if ls.Type != rs.Type {
		*errs = append(*errs, fmt.Sprintf("%s: Type left=%q right=%q", path, ls.Type, rs.Type))
	}
	if ls.StartByte != rs.StartByte {
		*errs = append(*errs, fmt.Sprintf("%s: StartByte left=%d right=%d", path, ls.StartByte, rs.StartByte))
	}
	if ls.EndByte != rs.EndByte {
		*errs = append(*errs, fmt.Sprintf("%s: EndByte left=%d right=%d", path, ls.EndByte, rs.EndByte))
	}
	if ls.IsNamed != rs.IsNamed {
		*errs = append(*errs, fmt.Sprintf("%s: IsNamed left=%v right=%v", path, ls.IsNamed, rs.IsNamed))
	}
	if ls.IsMissing != rs.IsMissing {
		*errs = append(*errs, fmt.Sprintf("%s: IsMissing left=%v right=%v", path, ls.IsMissing, rs.IsMissing))
	}
	if compareHasError && ls.HasError != rs.HasError {
		*errs = append(*errs, fmt.Sprintf("%s: HasError left=%v right=%v", path, ls.HasError, rs.HasError))
	}
	if ls.ChildCount != rs.ChildCount {
		*errs = append(*errs, fmt.Sprintf("%s: ChildCount left=%d right=%d", path, ls.ChildCount, rs.ChildCount))
		return
	}
	for i := 0; i < ls.ChildCount; i++ {
		childPath := fmt.Sprintf("%s[%d]", path, i)
		if parityCompareFields {
			leftField := left.FieldNameForChild(i, lang)
			rightField := right.FieldNameForChild(i, lang)
			if leftField != rightField {
				*errs = append(*errs, fmt.Sprintf("%s: FieldName left=%q right=%q", childPath, leftField, rightField))
			}
		}
		compareGoNodesWithHasError(left.Child(i), lang, right.Child(i), childPath, compareHasError, errs)
	}
}

func parseWithGo(tc parityCase, src []byte, oldTree *gotreesitter.Tree) (*gotreesitter.Tree, *gotreesitter.Language, error) {
	entry, ok := parityEntriesByName[tc.name]
	if !ok {
		return nil, nil, fmt.Errorf("missing gotreesitter registry entry for %q", tc.name)
	}
	report, ok := paritySupportForName(tc.name)
	if !ok {
		return nil, nil, fmt.Errorf("missing parse support report for %q", tc.name)
	}

	lang := entry.Language()
	parser := gotreesitter.NewParser(lang)
	_ = tc.candidateRoute

	var tree *gotreesitter.Tree
	var parseErr error
	if oldTree == nil {
		switch report.Backend {
		case grammars.ParseBackendTokenSource:
			if entry.TokenSourceFactory == nil {
				return nil, nil, fmt.Errorf("token source backend without factory for %q", tc.name)
			}
			tree, parseErr = parser.ParseWithTokenSource(src, entry.TokenSourceFactory(src, lang))
		case grammars.ParseBackendDFA, grammars.ParseBackendDFAPartial:
			tree, parseErr = parser.Parse(src)
		default:
			return nil, nil, fmt.Errorf("unsupported parse backend %q for %q", report.Backend, tc.name)
		}
	} else {
		switch report.Backend {
		case grammars.ParseBackendTokenSource:
			if entry.TokenSourceFactory == nil {
				return nil, nil, fmt.Errorf("token source backend without factory for %q", tc.name)
			}
			tree, parseErr = parser.ParseIncrementalWithTokenSource(src, oldTree, entry.TokenSourceFactory(src, lang))
		case grammars.ParseBackendDFA, grammars.ParseBackendDFAPartial:
			tree, parseErr = parser.ParseIncremental(src, oldTree)
		default:
			return nil, nil, fmt.Errorf("unsupported incremental backend %q for %q", report.Backend, tc.name)
		}
	}
	if parseErr != nil {
		return nil, nil, fmt.Errorf("gotreesitter parse error: %w", parseErr)
	}

	if tree == nil || tree.RootNode() == nil {
		return nil, nil, fmt.Errorf("gotreesitter returned nil tree")
	}
	return tree, lang, nil
}

func releaseGoTree(tree *gotreesitter.Tree) {
	if tree != nil {
		tree.Release()
	}
}

func scheduleParityMemoryScavenge(t *testing.T) {
	t.Helper()
	if parityParallel {
		return
	}
	t.Cleanup(func() {
		runtime.GC()
		debug.FreeOSMemory()
	})
}

// parityCSetupFault is a test-only fault-injection hook. When non-nil, the
// C-setup stages in runParityCaseMode and runHighlightParityForSourceMode
// consult it with the stage name ("load", "setlanguage", "parse", or
// "query"); a non-nil return replaces that stage's successful result so
// the subprocess probe can prove the required/diagnostic decision at the
// real call sites. It is nil in every non-probe run.
var parityCSetupFault func(lang, stage string) error

func parityCSetupFaultErr(lang, stage string) error {
	if parityCSetupFault == nil {
		return nil
	}
	return parityCSetupFault(lang, stage)
}

// paritySetupVerdict is the single skip-or-fail decision for a C-setup
// error. Required mode fails on every error. Diagnostic mode skips only
// errors parityReferenceSkipReason classifies (ABI mismatch, incompatible
// version, undefined symbol), plus any highlight query compilation error
// at the "query" stage, whose historical diagnostic behaviour is to skip.
// It returns fail=true for errors the caller must report with t.Fatalf
// (or, in required highlight mode, through failRequired).
func paritySetupVerdict(required bool, stage string, err error) (skipReason string, fail bool) {
	if err == nil {
		return "", false
	}
	if required {
		return "", true
	}
	if stage == "query" {
		return err.Error(), false
	}
	if reason := parityReferenceSkipReason(err); reason != "" {
		return reason, false
	}
	return "", true
}

// runParityCase is the diagnostic entry point shared by exploratory
// witnesses. Required fresh/incremental comparisons use
// runParityCaseRequired, which fails on every C reference setup error
// instead of skipping (A10-11).
func runParityCase(t *testing.T, tc parityCase, label string, src []byte) {
	t.Helper()
	runParityCaseMode(t, tc, label, src, false)
}

func runParityCaseRequired(t *testing.T, tc parityCase, label string, src []byte) {
	t.Helper()
	runParityCaseMode(t, tc, label, src, true)
}

func runParityCaseMode(t *testing.T, tc parityCase, label string, src []byte, required bool) {
	t.Helper()

	cLang, err := ParityCLanguage(tc.name)
	if err == nil {
		err = parityCSetupFaultErr(tc.name, "load")
	}
	if err != nil {
		skipReason, fail := paritySetupVerdict(required, "load", err)
		if skipReason != "" {
			t.Skipf("[%s/%s] skip C reference parser: %s", tc.name, label, skipReason)
		}
		if fail {
			t.Fatalf("[%s/%s] load C parser from languages.lock: %v", tc.name, label, err)
		}
	}
	goTree, goLang, err := parseWithGo(tc, src, nil)
	if err != nil {
		t.Fatalf("[%s/%s] gotreesitter parse error: %v", tc.name, label, err)
	}
	defer releaseGoTree(goTree)

	cParser := sitter.NewParser()
	defer cParser.Close()
	err = cParser.SetLanguage(cLang)
	if err == nil {
		err = parityCSetupFaultErr(tc.name, "setlanguage")
	}
	if err != nil {
		skipReason, fail := paritySetupVerdict(required, "setlanguage", err)
		if skipReason != "" {
			t.Skipf("[%s/%s] skip C reference parser SetLanguage: %s", tc.name, label, skipReason)
		}
		if fail {
			t.Fatalf("[%s/%s] C parser SetLanguage error: %v", tc.name, label, err)
		}
	}
	cTree := cParser.Parse(src, nil)
	if cTree == nil || cTree.RootNode() == nil {
		t.Fatalf("[%s/%s] C reference parser returned nil tree", tc.name, label)
	}
	defer cTree.Close()
	goRoot := goTree.RootNode()
	cRoot := cTree.RootNode()
	goRuntime := goTree.ParseRuntime()

	var errs []string
	compareNodes(goRoot, goLang, cRoot, "root", &errs)
	if len(errs) == 0 {
		return
	}

	const maxErrors = 20
	shown := errs
	extra := 0
	if len(errs) > maxErrors {
		shown = errs[:maxErrors]
		extra = len(errs) - maxErrors
	}
	msg := strings.Join(shown, "\n  ")
	if extra > 0 {
		msg += fmt.Sprintf("\n  ... and %d more", extra)
	}
	goSummary := fmt.Sprintf(
		"go_root type=%q end=%d/%d hasError=%v %s",
		goRoot.Type(goLang), goRoot.EndByte(), len(src), goRoot.HasError(), goRuntime.Summary(),
	)
	cSummary := fmt.Sprintf(
		"c_root type=%q end=%d/%d hasError=%v",
		cRoot.Kind(), cRoot.EndByte(), len(src), cRoot.HasError(),
	)
	t.Errorf("[%s/%s] %d node divergence(s):\n  %s\n  %s\n  %s", tc.name, label, len(errs), msg, goSummary, cSummary)
}

// parityReferenceSkipReason classifies C reference setup errors for
// explicitly diagnostic/exploratory callers only (A10-11). Required fresh,
// incremental, and curated comparisons must not skip on these errors; they
// fail through runParityCaseRequired, TestParityIncrementalParse, or the
// curated highlight required path.
func parityReferenceSkipReason(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if strings.Contains(msg, "ABI version") || strings.Contains(msg, "Incompatible language version") ||
		strings.Contains(msg, "undefined symbol") {
		return msg
	}
	return ""
}

func normalizedSource(name, src string) []byte {
	_ = name
	return []byte(src)
}

// safeEditOffset chooses one insertion offset for a single-byte whitespace edit.
func safeEditOffset(src []byte) int {
	insertAt := -1

	for i := len(src) - 1; i >= 0; i-- {
		if src[i] == ' ' || src[i] == '\t' {
			insertAt = i
			break
		}
	}
	if insertAt < 0 && len(src) > 0 && src[0] == '<' {
		for i := 0; i+1 < len(src); i++ {
			if src[i] == '>' && src[i+1] == '<' {
				insertAt = i + 1
				break
			}
		}
	}
	if insertAt < 0 {
		for i := len(src) - 1; i >= 0; i-- {
			switch src[i] {
			case '\n', '}', ';', ')', ']', '>', '<':
				insertAt = i
			}
			if insertAt >= 0 {
				break
			}
		}
	}
	if insertAt < 0 {
		insertAt = len(src)
	}
	return insertAt
}

type incrementalEditCandidate struct {
	label       string
	start       int
	oldEnd      int
	replacement []byte
}

func (c incrementalEditCandidate) newEnd() int {
	return c.start + len(c.replacement)
}

func applyEditCandidate(src []byte, c incrementalEditCandidate) []byte {
	if c.start < 0 {
		c.start = 0
	}
	if c.start > len(src) {
		c.start = len(src)
	}
	if c.oldEnd < c.start {
		c.oldEnd = c.start
	}
	if c.oldEnd > len(src) {
		c.oldEnd = len(src)
	}
	outLen := len(src) - (c.oldEnd - c.start) + len(c.replacement)
	edited := make([]byte, outLen)
	pos := 0
	pos += copy(edited[pos:], src[:c.start])
	pos += copy(edited[pos:], c.replacement)
	copy(edited[pos:], src[c.oldEnd:])
	return edited
}

func replacementByteForIncrementalParity(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '8':
		return b + 1, true
	case b == '9':
		return '0', true
	case b >= 'a' && b <= 'y':
		return b + 1, true
	case b == 'z':
		return 'a', true
	case b >= 'A' && b <= 'Y':
		return b + 1, true
	case b == 'Z':
		return 'A', true
	default:
		return 0, false
	}
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_'
}

// incrementalEditOffsets returns preferred insertion offsets for incremental
// parity tests. It tries syntax-local edits first, then falls back to all
// interior offsets so the test can find a fresh-parity-safe site.
func incrementalEditOffsets(src []byte) []int {
	if len(src) == 0 {
		return []int{0}
	}

	offsets := make([]int, 0, len(src)+8)
	seen := make([]bool, len(src)+1)
	add := func(pos int) {
		if pos < 0 || pos > len(src) || seen[pos] {
			return
		}
		seen[pos] = true
		offsets = append(offsets, pos)
	}

	add(safeEditOffset(src))

	// For markup-like sources, prefer edits in text content (outside tags).
	if src[0] == '<' {
		inTag := false
		for i := 0; i < len(src); i++ {
			switch src[i] {
			case '<':
				inTag = true
			case '>':
				inTag = false
			default:
				if !inTag && i > 0 && isWordByte(src[i-1]) && isWordByte(src[i]) {
					add(i)
				}
			}
		}
	}

	// Prefer edits inside existing word runs across languages.
	for i := 1; i < len(src); i++ {
		if isWordByte(src[i-1]) && isWordByte(src[i]) {
			add(i)
		}
	}

	// Exhaustive fallback over interior positions, biased toward tail.
	for i := len(src) - 1; i >= 1; i-- {
		add(i)
	}
	add(len(src))
	return offsets
}

// incrementalEditCandidates returns preferred one-byte edits for incremental
// parity checks. It tries insertion sites first, then safe one-byte
// replacements (digits/letters) as a fallback for token-source backends where
// insertion-only edits can produce non-comparable fresh parses.
func incrementalEditCandidates(src []byte) []incrementalEditCandidate {
	offsets := incrementalEditOffsets(src)
	candidates := make([]incrementalEditCandidate, 0, len(offsets)+len(src)/2)
	for _, pos := range offsets {
		candidates = append(candidates, incrementalEditCandidate{
			label:       fmt.Sprintf("insert-space@%d", pos),
			start:       pos,
			oldEnd:      pos,
			replacement: []byte{' '},
		})
	}

	seenReplace := make([]bool, len(src))
	addReplace := func(i int) {
		if i < 0 || i >= len(src) || seenReplace[i] {
			return
		}
		repl, ok := replacementByteForIncrementalParity(src[i])
		if !ok || repl == src[i] {
			return
		}
		seenReplace[i] = true
		candidates = append(candidates, incrementalEditCandidate{
			label:       fmt.Sprintf("replace@%d:%q->%q", i, src[i], repl),
			start:       i,
			oldEnd:      i + 1,
			replacement: []byte{repl},
		})
	}

	// Prefer replacing digits first (usually syntax-safe in smoke samples),
	// then letters.
	for i := 0; i < len(src); i++ {
		if src[i] >= '0' && src[i] <= '9' {
			addReplace(i)
		}
	}
	for i := 0; i < len(src); i++ {
		if isWordByte(src[i]) {
			addReplace(i)
		}
	}

	return candidates
}

// parityCompletionFailure reports why a gate run must fail its completion
// check, or "" when every selected case completed. Zero selected (for
// example an unmatched -run subtest filter) fails too: completed ==
// selected == 0 would otherwise pass without comparing any inputs.
func parityCompletionFailure(gate string, selected, completed int) string {
	if selected == 0 {
		return fmt.Sprintf("%s completion: completed %d of %d selected cases: no cases selected", gate, completed, selected)
	}
	if completed != selected {
		return fmt.Sprintf("%s completion: completed %d of %d selected cases", gate, completed, selected)
	}
	return ""
}

// TestParityFreshParse verifies that fresh parse trees match the CGo binding
// on the currently CI-gated language set.
func TestParityFreshParse(t *testing.T) {
	var selected, completed int64
	// Check in Cleanup: with GTS_PARITY_PARALLEL=1 parallel subtests run
	// after this function returns, so a check here would see zero.
	// A known-mismatch skip (paritySkipReason) exits via t.Skipf before
	// completed increments, so Cleanup counts it as incomplete; that is
	// harmless while maxParitySkips/maxKnownDegradedStructural are 0 and
	// stricter if a skip is ever reintroduced.
	t.Cleanup(func() {
		if failure := parityCompletionFailure("TestParityFreshParse", int(atomic.LoadInt64(&selected)), int(atomic.LoadInt64(&completed))); failure != "" {
			t.Errorf("%s", failure)
		}
	})
	for _, tc := range parityCases {
		if parityLanguageExcluded(tc.name) {
			continue
		}
		if !parityIncludeStructuralLanguage(tc.name) {
			continue
		}
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Count selected inside the subtest (before Parallel) so a
			// -run filter matching no subtest leaves selected == 0.
			atomic.AddInt64(&selected, 1)
			parityMaybeParallel(t)
			scheduleParityMemoryScavenge(t)
			if reason := paritySkipReason(tc.name); reason != "" {
				t.Skipf("known mismatch: %s", reason)
			}
			runParityCaseRequired(t, tc, "fresh", normalizedSource(tc.name, tc.source))
			atomic.AddInt64(&completed, 1)
		})
	}
}

func TestParityCompactConvergedSplitCorpus(t *testing.T) {
	parityRequireExhaustive(t, "compact converged-split corpus parity")
	tests := []struct {
		name       string
		corpusPath string
		source     string
	}{
		{name: "bash", corpusPath: "../testdata/compact_converged_split/bash.sh"},
		{name: "erlang", corpusPath: "../testdata/compact_converged_split/erlang.erl"},
		{name: "haskell", source: grammars.ParseSmokeSample("haskell")},
		{name: "javascript", corpusPath: "../testdata/compact_converged_split/javascript.js"},
		{name: "python", source: "def greet(name):\n    return f\"hello {name}\"\n\nprint(greet(\"world\"))\n"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := []byte(test.source)
			if test.corpusPath != "" {
				var err error
				source, err = os.ReadFile(test.corpusPath)
				if err != nil {
					t.Fatalf("read converged-split witness: %v", err)
				}
			}

			runParityCaseRequired(t, parityCase{
				name:   test.name,
				source: string(source),
			}, "compact-converged-split", source)
		})
	}
}

// selectRequiredIncrementalEditSites returns the predetermined required
// edit sites for incremental parity (A10-02). Selection depends only on the
// candidate list and the exhaustive flag, never on parse outcomes: the
// ordinary case requires the first deterministic candidate, and the
// exhaustive HTML case requires every predetermined candidate.
func selectRequiredIncrementalEditSites(candidates []incrementalEditCandidate, allSites bool) []incrementalEditCandidate {
	if allSites {
		out := make([]incrementalEditCandidate, len(candidates))
		copy(out, candidates)
		return out
	}
	if len(candidates) == 0 {
		return nil
	}
	return []incrementalEditCandidate{candidates[0]}
}

// executeRequiredIncrementalSites runs execute exactly once per required
// site, in order, and collects every divergence. A mismatch on one site
// never discards that site in favour of a later passing one, and an empty
// required set is itself a failure (A10-02).
func executeRequiredIncrementalSites(sites []incrementalEditCandidate, execute func(incrementalEditCandidate) []string) []string {
	if len(sites) == 0 {
		return []string{"no required incremental edit sites predetermined from candidates"}
	}
	if execute == nil {
		return []string{"no incremental edit executor configured"}
	}
	var failures []string
	for _, site := range sites {
		for _, err := range execute(site) {
			failures = append(failures, fmt.Sprintf("%s start=%d oldEnd=%d newEnd=%d: %s", site.label, site.start, site.oldEnd, site.newEnd(), err))
		}
	}
	return failures
}

// parityD8TreeRecord is one side of a D8 comparison: a structural digest of
// the tree plus its root error flag.
type parityD8TreeRecord struct {
	Digest   string
	HasError bool
	Missing  bool
}

// parityD8Inputs carries the four independently produced results of one edit
// step. Following C/parser.c:2157 (the old_tree branch retains the old
// root for reuse), the C incremental result must be built from a C old tree
// parsed from the same pre-edit bytes and edited with the same edit, not
// from a fresh parse.
type parityD8Inputs struct {
	Witness       string
	GoIncremental parityD8TreeRecord
	GoFresh       parityD8TreeRecord
	CIncremental  parityD8TreeRecord
	CFresh        parityD8TreeRecord
}

// parityD8UsesErrorBranch reports whether the D8 error half applies: the Go
// incremental tree has an error. If it has none, it must be the fresh tree,
// also where C's incremental tree differs from C's fresh one.
func parityD8UsesErrorBranch(in parityD8Inputs) bool {
	return in.GoIncremental.HasError
}

// parityD8Differences applies docs/v1-design.md D8 to one edit step. Clean
// steps require Go incremental == Go fresh and Go fresh == C fresh. Error
// steps require Go incremental == C incremental and Go fresh == C fresh
// separately, because pinned C's own incremental and fresh recovery results
// may differ. The digest hashes every node's HasError, not only the root's,
// so an inner HasError difference fails the digest comparison even when
// GTS_PARITY_COMPARE_HAS_ERROR is unset; root HasError disagreement between
// corresponding Go and C results is likewise always a failure. The detail
// pass in executeSite therefore compares HasError at every node.
func parityD8Differences(in parityD8Inputs) []string {
	witness := in.Witness
	if witness == "" {
		witness = "parity-d8"
	}
	var diffs []string
	named := []struct {
		label string
		rec   parityD8TreeRecord
	}{
		{"go incremental", in.GoIncremental},
		{"go fresh", in.GoFresh},
		{"c incremental", in.CIncremental},
		{"c fresh", in.CFresh},
	}
	for _, n := range named {
		if n.rec.Missing {
			diffs = append(diffs, fmt.Sprintf("[%s] %s result missing", witness, n.label))
		}
	}
	if !in.GoFresh.Missing && !in.CFresh.Missing && in.GoFresh.HasError != in.CFresh.HasError {
		diffs = append(diffs, fmt.Sprintf("[%s] fresh HasError go=%t c=%t", witness, in.GoFresh.HasError, in.CFresh.HasError))
	}
	digestDiff := func(label string, a, b parityD8TreeRecord) {
		if a.Missing || b.Missing {
			return
		}
		if a.Digest != b.Digest {
			diffs = append(diffs, fmt.Sprintf("[%s] %s digest go=%s c=%s", witness, label, a.Digest, b.Digest))
		}
	}
	if parityD8UsesErrorBranch(in) {
		if !in.CIncremental.Missing && !in.CIncremental.HasError {
			diffs = append(diffs, fmt.Sprintf("[%s] incremental HasError go=true c=false", witness))
		}
		digestDiff("incremental go vs c incremental", in.GoIncremental, in.CIncremental)
		digestDiff("fresh go vs c fresh", in.GoFresh, in.CFresh)
	} else {
		if !in.GoIncremental.Missing && !in.GoFresh.Missing && in.GoIncremental.HasError != in.GoFresh.HasError {
			diffs = append(diffs, fmt.Sprintf("[%s] clean incremental HasError go=%t fresh=%t", witness, in.GoIncremental.HasError, in.GoFresh.HasError))
		}
		digestDiff("incremental go vs fresh go", in.GoIncremental, in.GoFresh)
		digestDiff("fresh go vs c fresh", in.GoFresh, in.CFresh)
	}
	return diffs
}

// parityD8SnapshotDigest hashes a snapshot tree in pre-order. It hashes
// every node's HasError, not only the root's.
func parityD8SnapshotDigest(root *paritySnapshotNode) string {
	h := sha256.New()
	var walk func(n *paritySnapshotNode)
	walk = func(n *paritySnapshotNode) {
		if n == nil {
			return
		}
		s := n.Snapshot
		digestField := ""
		if parityCompareFields {
			digestField = n.Field
		}
		fmt.Fprintf(h, "%q\x00%q\x00%d\x00%d\x00%t\x00%t\x00%t\x00%d\x00", s.Type, digestField, s.StartByte, s.EndByte, s.IsNamed, s.IsMissing, s.HasError, s.ChildCount)
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(root)
	return hex.EncodeToString(h.Sum(nil))
}

// parityD8GoDigest hashes a Go tree in pre-order, streaming the walk the
// same way parityD8SnapshotDigest hashes a snapshot tree (every node's
// HasError included), without building the snapshot tree first.
func parityD8GoDigest(tree *gotreesitter.Tree, lang *gotreesitter.Language) string {
	if tree == nil || tree.RootNode() == nil {
		return parityD8SnapshotDigest(nil)
	}
	h := sha256.New()
	var walk func(n *gotreesitter.Node, field string)
	walk = func(n *gotreesitter.Node, field string) {
		s := snapshotGo(n, lang)
		digestField := ""
		if parityCompareFields {
			digestField = field
		}
		fmt.Fprintf(h, "%q\x00%q\x00%d\x00%d\x00%t\x00%t\x00%t\x00%d\x00", s.Type, digestField, s.StartByte, s.EndByte, s.IsNamed, s.IsMissing, s.HasError, s.ChildCount)
		for i := 0; i < s.ChildCount; i++ {
			childField := ""
			if parityCompareFields {
				childField = n.FieldNameForChild(i, lang)
			}
			walk(n.Child(i), childField)
		}
	}
	walk(tree.RootNode(), "")
	return hex.EncodeToString(h.Sum(nil))
}

// parityD8CDigest hashes a C tree in pre-order, streaming the walk the
// same way parityD8SnapshotDigest hashes a snapshot tree.
func parityD8CDigest(tree *sitter.Tree) string {
	if tree == nil || tree.RootNode() == nil {
		return parityD8SnapshotDigest(nil)
	}
	h := sha256.New()
	var walk func(n *sitter.Node, field string)
	walk = func(n *sitter.Node, field string) {
		s := snapshotC(n)
		digestField := ""
		if parityCompareFields {
			digestField = field
		}
		fmt.Fprintf(h, "%q\x00%q\x00%d\x00%d\x00%t\x00%t\x00%t\x00%d\x00", s.Type, digestField, s.StartByte, s.EndByte, s.IsNamed, s.IsMissing, s.HasError, s.ChildCount)
		for i := 0; i < s.ChildCount; i++ {
			childField := ""
			if parityCompareFields {
				childField = n.FieldNameForChild(uint32(i))
			}
			walk(n.Child(uint(i)), childField)
		}
	}
	walk(tree.RootNode(), "")
	return hex.EncodeToString(h.Sum(nil))
}

func parityD8RecordGo(tree *gotreesitter.Tree, lang *gotreesitter.Language) parityD8TreeRecord {
	if tree == nil || tree.RootNode() == nil {
		return parityD8TreeRecord{Missing: true}
	}
	return parityD8TreeRecord{Digest: parityD8GoDigest(tree, lang), HasError: tree.RootNode().HasError()}
}

func parityD8RecordC(tree *sitter.Tree) parityD8TreeRecord {
	if tree == nil || tree.RootNode() == nil {
		return parityD8TreeRecord{Missing: true}
	}
	return parityD8TreeRecord{Digest: parityD8CDigest(tree), HasError: tree.RootNode().HasError()}
}

// TestIncrementalParityRejectsFailedCandidate pins the A10-02 rule: the
// required edit sites are predetermined from the candidate list before any
// edited source is parsed, so a candidate's parity outcome can never change
// its membership in the mandatory set, and an empty set fails.
func TestIncrementalParityRejectsFailedCandidate(t *testing.T) {
	candidates := []incrementalEditCandidate{
		{label: "site-a", start: 1, oldEnd: 1, replacement: []byte{' '}},
		{label: "site-b", start: 3, oldEnd: 4, replacement: []byte{'x'}},
		{label: "site-c", start: 5, oldEnd: 5, replacement: []byte{' '}},
	}
	ordinary := selectRequiredIncrementalEditSites(candidates, false)
	if len(ordinary) != 1 || ordinary[0].label != "site-a" {
		t.Fatalf("ordinary selection = %v, want [site-a]", ordinary)
	}
	all := selectRequiredIncrementalEditSites(candidates, true)
	if len(all) != 3 || all[0].label != "site-a" || all[1].label != "site-b" || all[2].label != "site-c" {
		t.Fatalf("exhaustive selection = %v, want [site-a site-b site-c]", all)
	}
	if got := selectRequiredIncrementalEditSites(nil, false); len(got) != 0 {
		t.Fatalf("empty candidate selection = %v, want empty", got)
	}
	run := func(sites []incrementalEditCandidate, failing map[string]bool) (failures, executed []string) {
		failures = executeRequiredIncrementalSites(sites, func(c incrementalEditCandidate) []string {
			executed = append(executed, c.label)
			if failing[c.label] {
				return []string{"controlled divergence"}
			}
			return nil
		})
		return failures, executed
	}
	join := func(ss []string) string { return strings.Join(ss, ";") }
	twoSites := selectRequiredIncrementalEditSites(candidates[:2], true)
	failures, executed := run(twoSites, map[string]bool{"site-a": true})
	if len(failures) == 0 || !strings.Contains(join(failures), "site-a") {
		t.Fatalf("[failure, success] failures = %v, want a site-a failure", failures)
	}
	if join(executed) != "site-a;site-b" {
		t.Fatalf("[failure, success] executed = %v, want both required sites executed", executed)
	}
	failures, executed = run(twoSites, map[string]bool{"site-a": true, "site-b": true})
	if !strings.Contains(join(failures), "site-a") || !strings.Contains(join(failures), "site-b") {
		t.Fatalf("[failure, failure] failures = %v, want both sites reported", failures)
	}
	if join(executed) != "site-a;site-b" {
		t.Fatalf("[failure, failure] executed = %v, want both required sites executed", executed)
	}
	failures, executed = run(selectRequiredIncrementalEditSites(nil, true), nil)
	if len(failures) == 0 {
		t.Fatalf("empty required set failures = %v, want a failure", failures)
	}
	if len(executed) != 0 {
		t.Fatalf("empty required set executed = %v, want none", executed)
	}
	failures, executed = run(twoSites, nil)
	if len(failures) != 0 {
		t.Fatalf("[success, success] failures = %v, want none", failures)
	}
	if join(executed) != "site-a;site-b" {
		t.Fatalf("[success, success] executed = %v, want both required sites executed", executed)
	}
	again := selectRequiredIncrementalEditSites(candidates, false)
	if len(again) != 1 || again[0].label != "site-a" {
		t.Fatalf("ordinary selection after outcomes = %v, want [site-a]", again)
	}
}

func TestParityD8ErrorHistory(t *testing.T) {
	rec := func(digest string, hasError bool) parityD8TreeRecord {
		return parityD8TreeRecord{Digest: digest, HasError: hasError}
	}
	cases := []struct {
		name      string
		in        parityD8Inputs
		wantErr   bool
		wantError bool
	}{
		{
			name: "error branch distinct C histories match corresponding Go",
			in: parityD8Inputs{
				Witness:       "w/old-error",
				GoIncremental: rec("incr", true), GoFresh: rec("fresh", true),
				CIncremental: rec("incr", true), CFresh: rec("fresh", true),
			},
			wantError: true,
		},
		{
			name: "error branch Go substituting fresh for incremental fails",
			in: parityD8Inputs{
				Witness:       "w/substituted",
				GoIncremental: rec("fresh", true), GoFresh: rec("fresh", true),
				CIncremental: rec("incr", true), CFresh: rec("fresh", true),
			},
			wantErr: true, wantError: true,
		},
		{
			name: "error branch result error selects branch",
			in: parityD8Inputs{
				Witness:       "w/result-error",
				GoIncremental: rec("incr", true), GoFresh: rec("fresh", false),
				CIncremental: rec("incr", true), CFresh: rec("fresh", false),
			},
			wantError: true,
		},
		{
			name: "HasError-only difference fails",
			in: parityD8Inputs{
				Witness:       "w/haserror-only",
				GoIncremental: rec("same", false), GoFresh: rec("same", false),
				CIncremental: rec("same", false), CFresh: rec("same", true),
			},
			wantErr: true,
		},
		{
			name: "clean incremental fresh difference fails",
			in: parityD8Inputs{
				Witness:       "w/clean-diff",
				GoIncremental: rec("a", false), GoFresh: rec("b", false),
				CIncremental: rec("a", false), CFresh: rec("b", false),
			},
			wantErr: true,
		},
		{
			name: "repair with C's incremental tree fails",
			in: parityD8Inputs{
				Witness:       "w/repair-c-tree",
				GoIncremental: rec("incr", false), GoFresh: rec("fresh", false),
				CIncremental: rec("incr", false), CFresh: rec("fresh", false),
			},
			wantErr: true,
		},
		{
			name: "repair with the fresh tree passes where C reports an error",
			in: parityD8Inputs{
				Witness:       "w/repair-fresh-tree",
				GoIncremental: rec("fresh", false), GoFresh: rec("fresh", false),
				CIncremental: rec("incr", true), CFresh: rec("fresh", false),
			},
		},
		{
			name: "error that only the Go incremental tree has fails",
			in: parityD8Inputs{
				Witness:       "w/only-go",
				GoIncremental: rec("same", true), GoFresh: rec("same", false),
				CIncremental: rec("same", false), CFresh: rec("same", false),
			},
			wantErr: true, wantError: true,
		},
		{
			name: "clean matching results pass",
			in: parityD8Inputs{
				Witness:       "w/clean",
				GoIncremental: rec("same", false), GoFresh: rec("same", false),
				CIncremental: rec("same", false), CFresh: rec("same", false),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parityD8UsesErrorBranch(tc.in); got != tc.wantError {
				t.Fatalf("usesErrorBranch = %t, want %t", got, tc.wantError)
			}
			diffs := parityD8Differences(tc.in)
			if tc.wantErr && len(diffs) == 0 {
				t.Fatalf("differences = %v, want a failure", diffs)
			}
			if !tc.wantErr && len(diffs) != 0 {
				t.Fatalf("differences = %v, want none", diffs)
			}
		})
	}
}

// parityIncrementalD8Hook is a test-only hook consulted by the incremental
// gate's executeSite after the four D8 records are built and before
// parityD8Differences runs. It receives the authentic incremental and fresh
// C trees so a fault probe can verify CIncremental provenance (on a clean
// case the incremental and fresh records are indistinguishable) as well as
// mutate the inputs. It is nil in every non-probe run.
var parityIncrementalD8Hook func(lang, label string, in *parityD8Inputs, cIncrTree, cFreshTree *sitter.Tree)

// parityD8DetailDifferences is the detail pass executeSite runs when the
// D8 digests already differ: it names the node(s) responsible by comparing
// HasError at every node (a literal true, independent of
// GTS_PARITY_COMPARE_HAS_ERROR), pairing Go incremental with C incremental
// and Go fresh with C fresh on the error branch, or Go incremental with Go
// fresh plus Go fresh with C fresh on the clean branch. Routing it through
// this named function lets TestParityIncrementalD8WiringSource pin the
// exact calls executeSite depends on (FU-035).
func parityD8DetailDifferences(inputs parityD8Inputs, goIncrTree *gotreesitter.Tree, goIncrLang *gotreesitter.Language, goFreshTree *gotreesitter.Tree, goFreshLang *gotreesitter.Language, cIncrTree, cFreshTree *sitter.Tree) []string {
	var details []string
	if parityD8UsesErrorBranch(inputs) {
		compareNodesWithHasError(goIncrTree.RootNode(), goIncrLang, cIncrTree.RootNode(), "root/incremental", true, &details)
		compareNodesWithHasError(goFreshTree.RootNode(), goFreshLang, cFreshTree.RootNode(), "root/fresh", true, &details)
	} else {
		compareGoNodesWithHasError(goIncrTree.RootNode(), goIncrLang, goFreshTree.RootNode(), "root", true, &details)
		compareNodesWithHasError(goFreshTree.RootNode(), goFreshLang, cFreshTree.RootNode(), "root", true, &details)
	}
	return details
}

// TestParityIncrementalParse verifies that gotreesitter incremental parse
// matches pinned C on edited source under the D8 split (A10-02, A10-03).
// The required edit sites are predetermined from incrementalEditCandidates
// before any edited source is parsed: the first candidate for the ordinary
// case, and every candidate for exhaustive HTML. Outcomes never change
// site membership, and each required site is executed exactly once.
func TestParityIncrementalParse(t *testing.T) {
	var selected, completed int64
	// Check in Cleanup: with GTS_PARITY_PARALLEL=1 parallel subtests run
	// after this function returns, so a check here would see zero.
	// A known-mismatch skip (paritySkipReason) exits via t.Skipf before
	// completed increments, so Cleanup counts it as incomplete; that is
	// harmless while maxParitySkips/maxKnownDegradedStructural are 0 and
	// stricter if a skip is ever reintroduced.
	t.Cleanup(func() {
		if failure := parityCompletionFailure("TestParityIncrementalParse", int(atomic.LoadInt64(&selected)), int(atomic.LoadInt64(&completed))); failure != "" {
			t.Errorf("%s", failure)
		}
	})
	for _, tc := range parityCases {
		if parityLanguageExcluded(tc.name) {
			continue
		}
		if !parityIncludeStructuralLanguage(tc.name) {
			continue
		}
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Count selected inside the subtest (before Parallel) so a
			// -run filter matching no subtest leaves selected == 0.
			atomic.AddInt64(&selected, 1)
			parityMaybeParallel(t)
			scheduleParityMemoryScavenge(t)
			if reason := paritySkipReason(tc.name); reason != "" {
				t.Skipf("known mismatch: %s", reason)
			}

			src := normalizedSource(tc.name, tc.source)
			candidates := incrementalEditCandidates(src)
			scanAllSites := tc.name == "html" && parityRunExhaustive()
			requiredSites := selectRequiredIncrementalEditSites(candidates, scanAllSites)

			cLang, err := ParityCLanguage(tc.name)
			if err != nil {
				t.Fatalf("[%s/incremental] load C parser from languages.lock: %v", tc.name, err)
			}

			cParser := sitter.NewParser()
			defer cParser.Close()
			if err := cParser.SetLanguage(cLang); err != nil {
				t.Fatalf("[%s/incremental] C parser SetLanguage error: %v", tc.name, err)
			}

			executeSite := func(candidate incrementalEditCandidate) []string {
				candidateEdited := applyEditCandidate(src, candidate)
				edit := gotreesitter.InputEdit{
					StartByte:   uint32(candidate.start),
					OldEndByte:  uint32(candidate.oldEnd),
					NewEndByte:  uint32(candidate.newEnd()),
					StartPoint:  pointAtOffset(src, candidate.start),
					OldEndPoint: pointAtOffset(src, candidate.oldEnd),
					NewEndPoint: pointAtOffset(candidateEdited, candidate.newEnd()),
				}
				witness := fmt.Sprintf("%s/incremental %s", tc.name, candidate.label)

				goOldTree, _, err := parseWithGo(tc, src, nil)
				if err != nil {
					return []string{fmt.Sprintf("initial gotreesitter parse: %v", err)}
				}
				goOldTree.Edit(edit)
				goIncrTree, goIncrLang, err := parseWithGo(tc, candidateEdited, goOldTree)
				if err != nil {
					releaseGoTree(goOldTree)
					return []string{fmt.Sprintf("gotreesitter incremental parse: %v", err)}
				}
				goFreshTree, goFreshLang, err := parseWithGo(tc, candidateEdited, nil)
				if err != nil {
					releaseGoTree(goIncrTree)
					releaseGoTree(goOldTree)
					return []string{fmt.Sprintf("gotreesitter fresh parse: %v", err)}
				}

				// C history per C/parser.c:2157: build C's old tree from the
				// same pre-edit bytes, apply the same edit, then reparse
				// incrementally; do not substitute C's fresh result.
				cOldTree := cParser.Parse(src, nil)
				if cOldTree == nil || cOldTree.RootNode() == nil {
					if cOldTree != nil {
						cOldTree.Close()
					}
					releaseGoTree(goFreshTree)
					releaseGoTree(goIncrTree)
					releaseGoTree(goOldTree)
					return []string{"C reference parser returned nil tree for pre-edit source"}
				}
				cOldTree.Edit(gradSitterEdit(edit))
				cIncrTree := cParser.Parse(candidateEdited, cOldTree)
				cFreshTree := cParser.Parse(candidateEdited, nil)

				inputs := parityD8Inputs{
					Witness:       witness,
					GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang),
					GoFresh:       parityD8RecordGo(goFreshTree, goFreshLang),
					CIncremental:  parityD8RecordC(cIncrTree),
					CFresh:        parityD8RecordC(cFreshTree),
				}
				if parityIncrementalD8Hook != nil {
					parityIncrementalD8Hook(tc.name, candidate.label, &inputs, cIncrTree, cFreshTree)
				}
				failures := parityD8Differences(inputs)
				if len(failures) > 0 && cIncrTree != nil && cIncrTree.RootNode() != nil && cFreshTree != nil && cFreshTree.RootNode() != nil {
					failures = append(failures, parityD8DetailDifferences(inputs, goIncrTree, goIncrLang, goFreshTree, goFreshLang, cIncrTree, cFreshTree)...)
				}

				if cIncrTree != nil {
					cIncrTree.Close()
				}
				if cFreshTree != nil {
					cFreshTree.Close()
				}
				cOldTree.Close()
				releaseGoTree(goFreshTree)
				releaseGoTree(goIncrTree)
				releaseGoTree(goOldTree)
				return failures
			}

			failures := executeRequiredIncrementalSites(requiredSites, executeSite)
			if scanAllSites {
				t.Logf("[%s/incremental] required edit sites=%d/%d", tc.name, len(requiredSites), len(candidates))
			}
			if len(failures) > 0 {
				const maxErrors = 20
				shown := failures
				extra := 0
				if len(failures) > maxErrors {
					shown = failures[:maxErrors]
					extra = len(failures) - maxErrors
				}
				msg := strings.Join(shown, "\n  ")
				if extra > 0 {
					msg += fmt.Sprintf("\n  ... and %d more", extra)
				}
				t.Fatalf("[%s/incremental] %d required divergence(s):\n  %s", tc.name, len(failures), msg)
			}
			atomic.AddInt64(&completed, 1)
		})
	}
}

func TestParityPythonIncrementalRepetitionFoldDelete(t *testing.T) {
	source := []byte("from contextlib import suppress\n" +
		"from copy import deepcopy\n" +
		"from enum import Enum\n" +
		"from errno import EACCES\n" +
		"from functools import partial\n")
	offset := strings.LastIndex(string(source), "import partial") + len("impor")
	if offset < len("impor") || source[offset] != 't' {
		t.Fatal("locked Python incremental witness missing final import byte")
	}
	edited := make([]byte, 0, len(source)-1)
	edited = append(edited, source[:offset]...)
	edited = append(edited, source[offset+1:]...)

	goLang := freshLoadedLanguage(t, "python")
	goParser := gotreesitter.NewParser(goLang)
	oldTree, err := goParser.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseGoTree(oldTree)
	oldTree.Edit(gotreesitter.InputEdit{
		StartByte:   uint32(offset),
		OldEndByte:  uint32(offset + 1),
		NewEndByte:  uint32(offset),
		StartPoint:  pointAtOffset(source, offset),
		OldEndPoint: pointAtOffset(source, offset+1),
		NewEndPoint: pointAtOffset(edited, offset),
	})
	_, freshBefore, incrBefore := bind.RouteCounters()
	fbBefore := bind.IncrFallbacks()
	goTree, profile, err := goParser.ParseIncrementalProfiled(edited, oldTree)
	_, freshAfter, incrAfter := bind.RouteCounters()
	fbAfter := bind.IncrFallbacks()
	if err != nil {
		t.Fatal(err)
	}
	defer releaseGoTree(goTree)
	if incrAfter-incrBefore != 1 || freshAfter-freshBefore != 0 || fbAfter["incr_not_certified"]-fbBefore["incr_not_certified"] != 0 {
		t.Fatalf("python incremental: served incr=%d fresh=%d incr_not_certified=%d, want 1, 0, 0", incrAfter-incrBefore, freshAfter-freshBefore, fbAfter["incr_not_certified"]-fbBefore["incr_not_certified"])
	}
	if profile.ReuseUnsupported || profile.ReuseUnsupportedReason != "" || profile.ReusedSubtrees == 0 {
		t.Fatalf("python incremental: did not reuse old subtrees: %+v", profile)
	}

	cLang, err := ParityCLanguage("python")
	if err != nil {
		t.Fatal(err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	cTree := cParser.Parse(edited, nil)
	if cTree == nil || cTree.RootNode() == nil {
		t.Fatal("C reference parser returned nil tree")
	}
	defer cTree.Close()

	var errs []string
	compareNodes(goTree.RootNode(), goLang, cTree.RootNode(), "root", &errs)
	if len(errs) > 0 {
		t.Fatalf("Python incremental tree differs from locked C oracle: %s", errs[0])
	}
}

func TestParityPythonIncrementalDedentCheckpointFallback(t *testing.T) {
	source, err := os.ReadFile("corpus_structural/python_sample.py")
	if err != nil {
		t.Fatal(err)
	}
	const offset = 500
	if source[offset] != 'n' {
		t.Fatalf("locked Python DEDENT witness changed at byte %d: got %q, want n", offset, source[offset])
	}
	edited := append(append([]byte(nil), source[:offset]...), source[offset+1:]...)
	tc := parityCase{name: "python", source: string(source)}
	oldTree, _, err := parseWithGo(tc, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseGoTree(oldTree)
	oldTree.Edit(gotreesitter.InputEdit{
		StartByte:   offset,
		OldEndByte:  offset + 1,
		NewEndByte:  offset,
		StartPoint:  pointAtOffset(source, offset),
		OldEndPoint: pointAtOffset(source, offset+1),
		NewEndPoint: pointAtOffset(edited, offset),
	})
	goTree, goLang, err := parseWithGo(tc, edited, oldTree)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseGoTree(goTree)

	cLang, err := ParityCLanguage("python")
	if err != nil {
		t.Fatal(err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	cTree := cParser.Parse(edited, nil)
	if cTree == nil || cTree.RootNode() == nil {
		t.Fatal("C reference parser returned nil tree")
	}
	defer cTree.Close()

	var errs []string
	compareNodes(goTree.RootNode(), goLang, cTree.RootNode(), "root", &errs)
	if len(errs) > 0 {
		t.Fatalf("Python incremental DEDENT fallback differs from locked C oracle: %s", errs[0])
	}
}

func TestParityPythonDerivedScannerIncremental(t *testing.T) {
	cases := []struct {
		name   string
		lang   func() *gotreesitter.Language
		source []byte
	}{
		{name: "bitbake", lang: grammars.BitbakeLanguage, source: []byte("NAME = \"example\"\nPV = \"1\"\n")},
		{name: "python", lang: grammars.PythonLanguage, source: []byte("value = 1\n")},
		{name: "mojo", lang: grammars.MojoLanguage, source: []byte("fn main():\n    print(1)\n")},
		{name: "starlark", lang: grammars.StarlarkLanguage, source: []byte("value = 1\n")},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			offset := bytes.IndexByte(tc.source, '1')
			if offset < 0 {
				t.Fatalf("locked %s scanner witness is malformed", tc.name)
			}
			edited := append([]byte(nil), tc.source...)
			edited[offset] = 'x'
			edit := gotreesitter.InputEdit{
				StartByte:   uint32(offset),
				OldEndByte:  uint32(offset + 1),
				NewEndByte:  uint32(offset + 1),
				StartPoint:  pointAtOffset(tc.source, offset),
				OldEndPoint: pointAtOffset(tc.source, offset+1),
				NewEndPoint: pointAtOffset(edited, offset+1),
			}

			goLang := tc.lang()
			goParser := gotreesitter.NewParser(goLang)
			oldTree, err := goParser.Parse(tc.source)
			if err != nil {
				t.Fatal(err)
			}
			defer releaseGoTree(oldTree)
			oldTree.Edit(edit)
			goTree, profile, err := goParser.ParseIncrementalProfiled(edited, oldTree)
			if err != nil {
				t.Fatal(err)
			}
			defer releaseGoTree(goTree)
			// The shipped certificates govern core reuse, including for
			// scanners whose legacy SupportsIncrementalReuse returns false.
			if profile.ReuseUnsupported || profile.ReuseUnsupportedReason != "" ||
				!profile.OldTreeReuseRoute || profile.ReusedSubtrees == 0 || profile.ReusedBytes == 0 {
				t.Fatalf("%s expected certified scanner reuse: %+v", tc.name, profile)
			}

			cLang, err := ParityCLanguage(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			cParser := sitter.NewParser()
			defer cParser.Close()
			if err := cParser.SetLanguage(cLang); err != nil {
				t.Fatal(err)
			}
			cOld := cParser.Parse(tc.source, nil)
			if cOld == nil || cOld.RootNode().HasError() {
				t.Fatal("expected clean pinned C input")
			}
			defer cOld.Close()
			cOld.Edit(gradSitterEdit(edit))
			// These edits are clean, so the incremental result must
			// match both routes in the pinned runtime.
			for _, route := range []struct {
				name string
				old  *sitter.Tree
			}{{"incremental", cOld}, {"fresh", nil}} {
				cTree := cParser.Parse(edited, route.old)
				if cTree == nil || cTree.RootNode().HasError() {
					t.Fatalf("expected clean %s C tree", route.name)
				}
				defer cTree.Close()
				var errs []string
				compareNodes(goTree.RootNode(), goLang, cTree.RootNode(), "root", &errs)
				if len(errs) > 0 {
					t.Fatalf("%s differs from pinned C %s: %s", tc.name, route.name, errs[0])
				}
			}
		})
	}
}

// TestParityHasNoErrors checks that well-formed inputs for CI-gated languages
// do not produce error nodes.
func TestParityHasNoErrors(t *testing.T) {
	for _, tc := range parityCases {
		if parityLanguageExcluded(tc.name) {
			continue
		}
		if !parityIncludeStructuralLanguage(tc.name) {
			continue
		}
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			parityMaybeParallel(t)
			scheduleParityMemoryScavenge(t)
			if reason := parityNoErrorSkipReason(tc.name); reason != "" {
				t.Skipf("known mismatch: %s", reason)
			}
			tree, _, err := parseWithGo(tc, normalizedSource(tc.name, tc.source), nil)
			if err != nil {
				t.Fatalf("[%s/errors] gotreesitter parse error: %v", tc.name, err)
			}
			defer releaseGoTree(tree)
			if tree.RootNode().HasError() {
				t.Errorf("[%s] RootNode().HasError() = true on well-formed input", tc.name)
			}
		})
	}
}
