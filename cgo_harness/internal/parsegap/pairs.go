package parsegap

// SampleKey identifies one corpus sample within one report run. Rows for
// different modes pair only when every field matches (after the
// normalization in NormalizeRows fills a single unambiguous run id or
// source hash from sibling rows).
type SampleKey struct {
	RunID        string
	Language     string
	Corpus       string
	Sample       string
	SourceSHA256 string
}

// Row is the timing-relevant projection of a report row used for pairing.
type Row struct {
	Key             SampleKey
	Mode            string
	MedianNS        int64
	Error           string
	Clean           bool
	ParityError     string
	QueryFailed     bool
	HighlightFailed bool
}

// Result is a paired ratio over the intersection of successful rows for
// two modes. OK is false when no sample pairs, in which case Ratio is 0
// and callers must report the ratio as unavailable rather than zero.
type Result struct {
	Ratio   float64
	Matched int
	Missing int
	OK      bool
}

type sampleID struct {
	run, lang, corpus, sample string
}

func identityOf(key SampleKey) sampleID {
	return sampleID{key.RunID, key.Language, key.Corpus, key.Sample}
}

// NormalizeRows fills missing run ids and source hashes when the input
// unambiguously provides exactly one value, and drops rows whose identity
// cannot be disambiguated (multiple run ids with an empty one present, or
// multiple distinct source hashes for one sample). Rows with conflicting
// hashes for the same run/language/corpus/sample are dropped so they can
// never pair across different source bytes.
func NormalizeRows(rows []Row) []Row {
	kept, _ := normalizeRows(rows)
	return kept
}

func normalizeRows(rows []Row) ([]Row, []Row) {
	runs := map[string]struct{}{}
	for _, r := range rows {
		if r.Key.RunID != "" {
			runs[r.Key.RunID] = struct{}{}
		}
	}
	singleRun := ""
	multiRun := len(runs) > 1
	if len(runs) == 1 {
		for id := range runs {
			singleRun = id
		}
	}
	hashes := map[sampleID]map[string]struct{}{}
	for _, r := range rows {
		run := r.Key.RunID
		if run == "" {
			run = singleRun
		}
		id := sampleID{run, r.Key.Language, r.Key.Corpus, r.Key.Sample}
		if hashes[id] == nil {
			hashes[id] = map[string]struct{}{}
		}
		if r.Key.SourceSHA256 != "" {
			hashes[id][r.Key.SourceSHA256] = struct{}{}
		}
	}
	ambiguous := map[sampleID]bool{}
	singleHash := map[sampleID]string{}
	for id, set := range hashes {
		if len(set) > 1 {
			ambiguous[id] = true
		} else if len(set) == 1 {
			for h := range set {
				singleHash[id] = h
			}
		}
	}
	out := make([]Row, 0, len(rows))
	rejected := make([]Row, 0)
	for _, r := range rows {
		run := r.Key.RunID
		if run == "" {
			if multiRun {
				rejected = append(rejected, r)
				continue
			}
			run = singleRun
		}
		id := sampleID{run, r.Key.Language, r.Key.Corpus, r.Key.Sample}
		r.Key.RunID = run
		if ambiguous[id] {
			rejected = append(rejected, r)
			continue
		}
		if h, ok := singleHash[id]; ok {
			r.Key.SourceSHA256 = h
		}
		out = append(out, r)
	}
	return out, rejected
}

func successful(r Row) bool {
	return r.Error == "" && r.MedianNS > 0
}

// PairedRatio sums numerator and denominator medians over samples that
// have a successful row for both modes, and only those samples. Duplicate
// successful rows for one mode and sample identity are ambiguous: that
// sample is excluded from the intersection and counted as missing.
// Missing counts sample identities present for exactly one of the two
// modes (after normalization) plus ambiguous and rejected identities.
func PairedRatio(rows []Row, numeratorMode, denominatorMode string) Result {
	var rejectedRows []Row
	rows, rejectedRows = normalizeRows(rows)
	type index struct {
		byMode map[string]map[SampleKey]int64
		keys   map[SampleKey]struct{}
	}
	idx := map[string]*index{}
	ambiguous := map[SampleKey]map[string]bool{}
	for _, r := range rows {
		if r.Mode != numeratorMode && r.Mode != denominatorMode {
			continue
		}
		if idx[r.Mode] == nil {
			idx[r.Mode] = &index{byMode: map[string]map[SampleKey]int64{}, keys: map[SampleKey]struct{}{}}
		}
		// Track all keys for the mode (successful distinguished below).
		if !successful(r) {
			continue
		}
		m := idx[r.Mode]
		if _, dup := m.byMode[r.Mode][r.Key]; dup {
			if ambiguous[r.Key] == nil {
				ambiguous[r.Key] = map[string]bool{}
			}
			ambiguous[r.Key][r.Mode] = true
			continue
		}
		if m.byMode[r.Mode] == nil {
			m.byMode[r.Mode] = map[SampleKey]int64{}
		}
		m.byMode[r.Mode][r.Key] = r.MedianNS
		m.keys[r.Key] = struct{}{}
	}
	// Keys present (successful) for either mode, for missing counts.
	union := map[SampleKey]struct{}{}
	for mode, m := range idx {
		_ = mode
		for k := range m.keys {
			union[k] = struct{}{}
		}
	}
	// Also count identities that appear at all for either mode so a
	// failed arm still counts as one incomplete sample.
	for _, r := range rows {
		if r.Mode == numeratorMode || r.Mode == denominatorMode {
			union[r.Key] = struct{}{}
		}
	}
	numIdx := idx[numeratorMode]
	denIdx := idx[denominatorMode]
	var numSum, denSum int64
	matched := 0
	if numIdx != nil && denIdx != nil {
		for k, nv := range numIdx.byMode[numeratorMode] {
			if ambiguous[k][numeratorMode] || ambiguous[k][denominatorMode] {
				continue
			}
			dv, ok := denIdx.byMode[denominatorMode][k]
			if !ok {
				continue
			}
			numSum += nv
			denSum += dv
			matched++
		}
	}
	missing := len(union) - matched
	if missing < 0 {
		missing = 0
	}
	unionIDs := make(map[sampleID]struct{}, len(union))
	for k := range union {
		unionIDs[identityOf(k)] = struct{}{}
	}
	rejectedIDs := map[sampleID]struct{}{}
	for _, r := range rejectedRows {
		if r.Mode != numeratorMode && r.Mode != denominatorMode {
			continue
		}
		id := identityOf(r.Key)
		if _, ok := unionIDs[id]; ok {
			continue
		}
		rejectedIDs[id] = struct{}{}
	}
	missing += len(rejectedIDs)
	if matched == 0 || denSum <= 0 {
		return Result{Matched: matched, Missing: missing, OK: false}
	}
	return Result{Ratio: float64(numSum) / float64(denSum), Matched: matched, Missing: missing, OK: true}
}

// FilterClean returns only rows whose Clean flag equals clean.
func FilterClean(rows []Row, clean bool) []Row {
	out := make([]Row, 0, len(rows))
	for _, r := range rows {
		if r.Clean == clean {
			out = append(out, r)
		}
	}
	return out
}

// UniqueFailureCount counts sample identities (after normalization, including
// identities rejected by normalization) for which any row satisfies failed,
// once per identity regardless of how many mode rows repeat the failure.
func UniqueFailureCount(rows []Row, failed func(Row) bool) int {
	if failed == nil {
		return 0
	}
	kept, rejected := normalizeRows(rows)
	seen := map[sampleID]struct{}{}
	for _, r := range kept {
		if failed(r) {
			seen[identityOf(r.Key)] = struct{}{}
		}
	}
	for _, r := range rejected {
		if failed(r) {
			seen[identityOf(r.Key)] = struct{}{}
		}
	}
	return len(seen)
}
