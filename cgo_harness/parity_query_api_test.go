//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/query"
	"github.com/odvcencio/gotreesitter/internal/querylangtest"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestParityQueryAPI compares Query with C for each highlight and tags query that gotreesitter
// ships: the steps that it compiles to, its patterns and captures, what C says about each
// pattern and about its captures, and its matches and captures in a sample of the language, in
// C's order.
//
// The exhaustive mode compares all languages, the others those whose C grammar the smoke step
// needs anyway.
func TestParityQueryAPI(t *testing.T) {
	var languages, queries, matches, patterns, cautious int
	for _, entry := range grammars.AllLanguages() {
		if !parityRunExhaustive() && !smokeParityLanguages[entry.Name] && !symbolNameLanguages[entry.Name] && entry.Name != "caddy" {
			continue
		}
		languages++
		t.Run(entry.Name, func(t *testing.T) {
			cLang, err := ParityCLanguage(entry.Name)
			if err != nil {
				t.Fatal(err)
			}
			src := []byte(grammars.ParseSmokeSample(entry.Name))
			goTree, lang, err := parseWithGo(parityCase{name: entry.Name, source: string(src)}, src, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer releaseGoTree(goTree)
			cTree := compactT3ParseC(t, cLang, src)
			defer cTree.Close()
			if entry.HighlightQuery == "" {
				t.Fatal("no highlight query")
			}
			for _, source := range []string{entry.HighlightQuery, grammars.ResolveTagsQuery(entry)} {
				if source != "" {
					m, p, c := compareQueryAPI(t, source, lang, cLang, goTree, cTree, src)
					queries, matches, patterns, cautious = queries+1, matches+m, patterns+p, cautious+c
				}
			}
		})
	}
	if languages < 16 || queries < languages || patterns < 30*languages || matches < 5*languages {
		t.Fatalf("compared %d queries of %d languages with %d patterns and %d matches", queries, languages, patterns, matches)
	}
	// Grammar files do not hold C's ts_primary_state_ids, so the analysis starts in more states than
	// C's and can find a step that is not certain where C finds none.
	if cautious > 23 {
		t.Errorf("%d patterns are less certain than in C, want at most 23 in all languages", cautious)
	}
	t.Logf("compared %d queries of %d languages with %d patterns and %d matches; %d patterns are less certain than in C", queries, languages, patterns, matches, cautious)
}

// cQuantifiers holds the quantifiers of the captures in the order of C's TSQuantifier.
var cQuantifiers = [...]gotreesitter.CaptureQuantifier{
	sitter.CaptureQuantifierZero:       gotreesitter.CaptureQuantifierZero,
	sitter.CaptureQuantifierZeroOrOne:  gotreesitter.CaptureQuantifierZeroOrOne,
	sitter.CaptureQuantifierZeroOrMore: gotreesitter.CaptureQuantifierZeroOrMore,
	sitter.CaptureQuantifierOne:        gotreesitter.CaptureQuantifierOne,
	sitter.CaptureQuantifierOneOrMore:  gotreesitter.CaptureQuantifierOneOrMore,
}

func compareQueryAPI(t *testing.T, source string, lang *gotreesitter.Language, cLang *sitter.Language, goTree *gotreesitter.Tree, cTree *sitter.Tree, src []byte) (matches, patterns, cautious int) {
	t.Helper()
	cq, cErr := sitter.NewQuery(cLang, source)
	if cErr != nil {
		t.Fatalf("C refuses the query: %v", cErr)
	}
	defer cq.Close()
	q, err := gotreesitter.NewQuery(source, lang)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := bind.Config(lang)
	if err != nil {
		t.Fatal(err)
	}
	compiled, compileErr := query.CompileWithOptions(querylangtest.ForLanguage(lang, cfg.Tables), source, query.CompileOptions{AllowImpossiblePatterns: true})
	if compileErr != nil {
		t.Fatal(compileErr)
	}
	// The list of pattern starts is sorted by symbol number, and C gives symbols that share a name
	// other numbers, so compare the entries without their place in the list.
	records := func(records []string) []string {
		records = normalizeParityDupSymIDs(records, lang)
		for i, r := range records {
			if entry, ok := strings.CutPrefix(r, "entry "); ok {
				_, records[i], _ = strings.Cut(entry, " ")
			}
		}
		slices.Sort(records)
		return records
	}
	if d, differs := query.FirstDifference(query.LayerSteps, records(pinnedStepRecords(cq, cLang)), records(compiled.StepRecords())); differs {
		t.Errorf("compiled steps: %s", d)
	}
	if got, want := q.PatternCount(), int(cq.PatternCount()); got != want {
		t.Fatalf("PatternCount = %d, in C %d", got, want)
	}
	if got, want := q.CaptureNames(), cq.CaptureNames(); !slices.Equal(got, want) {
		t.Errorf("CaptureNames = %q, in C %q", got, want)
	}
	skip := map[int]bool{} // patterns with predicates that the Go binding of C does not evaluate
	for p := uint32(0); p < uint32(cq.PatternCount()); p++ {
		start, end := uint32(cq.StartByteForPattern(uint(p))), uint32(cq.EndByteForPattern(uint(p)))
		if got, _ := q.StartByteForPattern(p); got != start {
			t.Errorf("StartByteForPattern(%d) = %d, in C %d", p, got, start)
		}
		if got, _ := q.EndByteForPattern(p); got != end {
			t.Errorf("EndByteForPattern(%d) = %d, in C %d", p, got, end)
		}
		if got, want := q.IsPatternRooted(p), cq.IsPatternRooted(uint(p)); got != want {
			t.Errorf("IsPatternRooted(%d) = %v, in C %v: %s", p, got, want, source[start:end])
		}
		if got, want := q.IsPatternNonLocal(p), cq.IsPatternNonLocal(uint(p)); got != want {
			t.Errorf("IsPatternNonLocal(%d) = %v, in C %v: %s", p, got, want, source[start:end])
		}
		for id, want := range cq.CaptureQuantifiers(uint(p)) {
			if got := q.CaptureQuantifierForID(p, uint32(id)); got != cQuantifiers[want] {
				t.Errorf("CaptureQuantifierForID(%d, %d) = %s, in C %s: %s", p, id, got, cQuantifiers[want], source[start:end])
			}
		}
		for at := start; at < end; at++ {
			if got, want := q.IsPatternGuaranteedAtStep(at), cq.IsPatternGuaranteedAtStep(uint(at)); got && !want {
				t.Errorf("IsPatternGuaranteedAtStep(%d) = true, in C false: %.60q", at, source[at:end])
				break
			} else if want && !got {
				cautious++
				break
			}
		}
		if len(cq.GeneralPredicates(uint(p))) > 0 {
			skip[int(p)] = true
			q.DisablePattern(p)
			cq.DisablePattern(uint(p))
		}
	}
	var captures []string
	for cursor := q.Exec(goTree.RootNode(), lang, src); ; {
		capture, ok := cursor.NextCapture()
		if !ok {
			break
		}
		captures = append(captures, capture.Name+":"+capture.Text(src))
	}
	if want := cCaptureStream(context.Background(), cq, cTree, src); !slices.Equal(captures, want) {
		t.Errorf("NextCapture:\nGo: %q\nC:  %q", captures, want)
	}
	keep := func(matches []exactQueryMatch) []exactQueryMatch {
		return slices.DeleteFunc(matches, func(m exactQueryMatch) bool { return skip[m.PatternIndex] })
	}
	got := keep(collectGoExactQueryMatches(t, lang, goTree, source, src))
	want := keep(collectCExactQueryMatches(t, cLang, cTree, source, src))
	for i := 0; i < max(len(got), len(want)); i++ {
		if i >= len(got) || i >= len(want) || !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("%d matches, in C %d; they differ from match %d on\nGo:\n%s\nC:\n%s", len(got), len(want), i,
				formatExactQueryMatches(got[min(i, len(got)):min(i+2, len(got))]), formatExactQueryMatches(want[min(i, len(want)):min(i+2, len(want))]))
		}
	}
	return len(got), q.PatternCount(), cautious
}
