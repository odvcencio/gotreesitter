package scannercert

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

// ErrNoScanner reports a language without an external scanner.
var ErrNoScanner = errors.New("scannercert: language has no external scanner")

// Certify parses every source of corpus with lang while a recorder stands in
// for lang's external scanner, replays each distinct Scan call from the
// serialized state it began with, and reports how the replays compare.
//
// Certify replaces lang.ExternalScanner for the length of the call and
// restores it before returning, so lang must not be in use elsewhere. The
// parser is pinned to the production route, so GTS_ADMISSION_CANDIDATE
// cannot change which calls the parser makes.
func Certify(lang *gts.Language, corpus *Corpus) (*Report, error) {
	if lang == nil || lang.ExternalScanner == nil {
		return nil, ErrNoScanner
	}
	inner := lang.ExternalScanner
	defer func() { lang.ExternalScanner = inner }()

	want, err := parseAll(lang, corpus.Sources, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("scannercert: %s: %w", corpus.Language, err)
	}
	rec := newRecorder(inner)
	lang.ExternalScanner = rec.install()
	got, err := parseAll(lang, corpus.Sources, rec.begin, nil)
	lang.ExternalScanner = inner
	if err != nil {
		return nil, fmt.Errorf("scannercert: %s: %w", corpus.Language, err)
	}
	parses := compareParses(want, got)
	parses.Sources = len(corpus.Sources)

	a := rec.analyze(inner, symbolNames{lang: lang})
	verdict := a.verdict()
	if parses.Divergent > 0 {
		// The recorder changed the parse (its trees, or whether it stopped
		// early), so the calls it saw are not the production parser's.
		// Whatever the checks found describes the recorded parse, not the
		// scanner's use in production.
		verdict = VerdictNotTransparent
	}
	name := corpus.Language
	if name == "" {
		name = lang.Name
	}
	return &Report{
		Schema:            Schema,
		Language:          name,
		Scanner:           fmt.Sprintf("%T", inner),
		GrammarBlobSHA256: grammarBlobDigest(lang),
		Declared:          declared(inner),
		Environment:       environment(),
		Corpus: CorpusInfo{
			Path: corpus.Path, SampleSHA256: corpus.SampleSHA256,
			SessionSHA256: corpus.SessionSHA256, ManifestSHA256: corpus.ManifestSHA256,
			Sources: len(corpus.Sources), Fetched: fetchedInfo(corpus, got),
		},
		Parses:        parses,
		Calls:         a.calls,
		Checks:        a.checks,
		Informational: a.info,
		Verdict:       verdict,
		Witnesses:     a.witnesses,
	}, nil
}

// compareParses summarizes the recorded parses got against the baseline
// parses want. A source is divergent when its tree or whether it stopped early
// differs, counted once even if both do; Transparent compares trees only.
// Sources is set to len(got).
func compareParses(want, got []parsed) ParseInfo {
	info := ParseInfo{Sources: len(got), SampleHasError: len(got) > 0 && got[0].hasError, Transparent: true}
	for i := range got {
		treeDiffers := i < len(want) && want[i].digest != got[i].digest
		stopDiffers := i < len(want) && want[i].stoppedEarly != got[i].stoppedEarly
		if treeDiffers {
			info.Transparent = false
		}
		if treeDiffers || stopDiffers {
			info.Divergent++
		}
		if got[i].hasError {
			info.ErrorTrees++
		}
		if got[i].stoppedEarly {
			info.StoppedEarly++
		}
	}
	return info
}

// countStoppedEarlyMismatches counts the sources whose baseline and
// recorded parses disagreed about stopping early.
func countStoppedEarlyMismatches(want, got []parsed) int {
	n := 0
	for i := range got {
		if i < len(want) && want[i].stoppedEarly != got[i].stoppedEarly {
			n++
		}
	}
	return n
}

// fetchedInfo copies the corpus's fetched inputs, adding how each one's parse
// ended. It returns an empty list, not nil, so the report encodes [].
func fetchedInfo(corpus *Corpus, got []parsed) []InputInfo {
	out := make([]InputInfo, 0, len(corpus.Fetched))
	for _, in := range corpus.Fetched {
		if in.Source >= 0 && in.Source < len(got) {
			in.HasError, in.StoppedEarly = got[in.Source].hasError, got[in.Source].stoppedEarly
		}
		out = append(out, in)
	}
	return out
}

// parsed is what Certify keeps of one parse: a digest of the whole tree and
// whether the tree contains an error.
type parsed struct {
	digest       string
	hasError     bool
	stoppedEarly bool
}

// parseAll parses each source with one parser. begin, when set, is told the
// index of each source before it is parsed. configure, when set, adjusts the
// parser first; Certify sets neither limits nor flags, and tests use it to
// force a stop.
func parseAll(lang *gts.Language, sources [][]byte, begin func(int), configure func(*gts.Parser)) ([]parsed, error) {
	parser := gts.NewParser(lang)
	if configure != nil {
		configure(parser)
	}
	results := make([]parsed, 0, len(sources))
	for i, source := range sources {
		if begin != nil {
			begin(i)
		}
		result, err := parseOne(parser, lang, source)
		if err != nil {
			return nil, fmt.Errorf("parse source %d: %w", i, err)
		}
		results = append(results, result)
	}
	return results, nil
}

// parseOne turns a scanner panic into an error so Certify can restore the
// language's scanner and name the source that failed.
func parseOne(parser *gts.Parser, lang *gts.Language, source []byte) (result parsed, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	tree, err := parser.Parse(source)
	if err != nil {
		return parsed{}, err
	}
	defer tree.Release()
	root := tree.RootNode()
	if root == nil {
		return parsed{digest: "no tree", stoppedEarly: tree.ParseStoppedEarly()}, nil
	}
	inspection, err := benchfixtures.InspectGoTree(root, lang)
	if err != nil {
		return parsed{}, err
	}
	return parsed{digest: inspection.SHA256, hasError: root.HasError(), stoppedEarly: tree.ParseStoppedEarly()}, nil
}

// grammarBlobDigest returns the hex SHA-256 of the blob the loader decoded
// lang from, or "" when lang was not loaded from a blob.
func grammarBlobDigest(lang *gts.Language) string {
	sum, ok := lang.GrammarBlobSHA256()
	if !ok {
		return ""
	}
	return hex.EncodeToString(sum[:])
}

// declared reports the scanner's own capability claims.
func declared(scanner gts.ExternalScanner) Declared {
	tri := func(present, value bool) string {
		switch {
		case !present:
			return "absent"
		case value:
			return "true"
		}
		return "false"
	}
	var d Declared
	reuse, ok := scanner.(interface{ SupportsIncrementalReuse() bool })
	d.IncrementalReuse = tri(ok, ok && reuse.SupportsIncrementalReuse())
	checkpointed, ok := scanner.(interface{ UsesExternalScannerCheckpoints() bool })
	d.Checkpointed = tri(ok, ok && checkpointed.UsesExternalScannerCheckpoints())
	stateless, ok := scanner.(interface{ ExternalScannerIsStateless() bool })
	d.Stateless = tri(ok, ok && stateless.ExternalScannerIsStateless())
	preserving, ok := scanner.(interface{ PreservesStateOnScanFailure() bool })
	d.PreservesStateOnFailure = tri(ok, ok && preserving.PreservesStateOnScanFailure())
	retaining, ok := scanner.(interface{ RetainsStateOnScanFailure() bool })
	d.RetainsStateOnFailure = tri(ok, ok && retaining.RetainsStateOnScanFailure())
	d.FailureContract = failureContractOf(scanner)
	return d
}

// environmentPrefixes are the variable prefixes the parser and the grammar
// loader read. GOT_ and GTS_ tune the parser. GOTREESITTER_ includes the
// variables that swap in another grammar blob and an order-adapted scanner
// (GOTREESITTER_GRAMMARGEN_BLOB_DIR, GOTREESITTER_GRAMMAR_BLOB_DIR) and the ones
// that limit which grammars load.
var environmentPrefixes = []string{"GOT_", "GTS_", "GOTREESITTER_"}

// environment lists the variables with those prefixes that are set now,
// sorted, without their values.
func environment() []string {
	names := []string{}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		for _, prefix := range environmentPrefixes {
			if strings.HasPrefix(name, prefix) {
				names = append(names, name)
				break
			}
		}
	}
	sort.Strings(names)
	return slices.Compact(names)
}
