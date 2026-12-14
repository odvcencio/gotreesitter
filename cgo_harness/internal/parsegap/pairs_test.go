package parsegap

import "testing"

func key(run, sample, sha string) SampleKey {
	return SampleKey{RunID: run, Language: "go", Corpus: "go_real", Sample: sample, SourceSHA256: sha}
}

func TestPairedModeRatios(t *testing.T) {
	// Witness from A11-34: A pairs at 10x, B has only a C arm.
	rows := []Row{
		{Key: key("r1", "a.go", "sha-a"), Mode: "cgo_full", MedianNS: 10, Clean: true},
		{Key: key("r1", "a.go", "sha-a"), Mode: "go_full", MedianNS: 100, Clean: true},
		{Key: key("r1", "b.go", "sha-b"), Mode: "cgo_full", MedianNS: 990, Clean: true},
		{Key: key("r1", "b.go", "sha-b"), Mode: "go_full", MedianNS: 0, Error: "boom", Clean: true},
	}
	got := PairedRatio(rows, "go_full", "cgo_full")
	if !got.OK || got.Ratio != 10 || got.Matched != 1 || got.Missing != 1 {
		t.Fatalf("witness PairedRatio = %+v, want ratio 10 matched 1 missing 1", got)
	}
	// Reverse the failing arm.
	rows2 := []Row{
		{Key: key("r1", "a.go", "sha-a"), Mode: "cgo_full", MedianNS: 10},
		{Key: key("r1", "a.go", "sha-a"), Mode: "go_full", MedianNS: 100},
		{Key: key("r1", "b.go", "sha-b"), Mode: "cgo_full", MedianNS: 0, Error: "boom"},
		{Key: key("r1", "b.go", "sha-b"), Mode: "go_full", MedianNS: 990},
	}
	got = PairedRatio(rows2, "go_full", "cgo_full")
	if !got.OK || got.Ratio != 10 || got.Matched != 1 || got.Missing != 1 {
		t.Fatalf("reversed PairedRatio = %+v, want ratio 10 matched 1 missing 1", got)
	}
	// Mismatched hashes for the same sample path never pair.
	rows3 := []Row{
		{Key: key("r1", "a.go", "sha-1"), Mode: "cgo_full", MedianNS: 10},
		{Key: key("r1", "a.go", "sha-2"), Mode: "go_full", MedianNS: 100},
	}
	got = PairedRatio(rows3, "go_full", "cgo_full")
	if got.OK || got.Matched != 0 {
		t.Fatalf("mismatched-hash PairedRatio = %+v, want unavailable with 0 matched", got)
	}
	// Different runs never pair across runs.
	rows4 := []Row{
		{Key: key("r1", "a.go", "sha-a"), Mode: "cgo_full", MedianNS: 10},
		{Key: key("r2", "a.go", "sha-a"), Mode: "go_full", MedianNS: 100},
	}
	got = PairedRatio(rows4, "go_full", "cgo_full")
	if got.OK || got.Matched != 0 {
		t.Fatalf("cross-run PairedRatio = %+v, want unavailable", got)
	}
	// Single-run historical rows with empty run ids / one-sided hash fill in.
	rows5 := []Row{
		{Key: key("only-run", "a.go", "sha-a"), Mode: "cgo_full", MedianNS: 10},
		{Key: key("", "a.go", ""), Mode: "go_full", MedianNS: 100},
	}
	got = PairedRatio(rows5, "go_full", "cgo_full")
	if !got.OK || got.Ratio != 10 || got.Matched != 1 {
		t.Fatalf("single-run fill PairedRatio = %+v, want ratio 10 matched 1", got)
	}
	// Ambiguous duplicate successful rows for one mode are excluded.
	rows6 := []Row{
		{Key: key("r1", "a.go", "sha-a"), Mode: "cgo_full", MedianNS: 10},
		{Key: key("r1", "a.go", "sha-a"), Mode: "go_full", MedianNS: 100},
		{Key: key("r1", "a.go", "sha-a"), Mode: "go_full", MedianNS: 200},
	}
	got = PairedRatio(rows6, "go_full", "cgo_full")
	if got.OK || got.Matched != 0 {
		t.Fatalf("ambiguous duplicate PairedRatio = %+v, want unavailable", got)
	}
	// No pairs at all is unavailable, not zero.
	got = PairedRatio(nil, "go_full", "cgo_full")
	if got.OK || got.Ratio != 0 {
		t.Fatalf("empty PairedRatio = %+v, want unavailable zero", got)
	}
	// Clean filter splits independently.
	rows7 := []Row{
		{Key: key("r1", "a.go", "sha-a"), Mode: "cgo_full", MedianNS: 10, Clean: true},
		{Key: key("r1", "a.go", "sha-a"), Mode: "go_full", MedianNS: 15, Clean: true},
		{Key: key("r1", "b.go", "sha-b"), Mode: "cgo_full", MedianNS: 10, Clean: false},
		{Key: key("r1", "b.go", "sha-b"), Mode: "go_full", MedianNS: 1000, Clean: false},
	}
	if got := PairedRatio(FilterClean(rows7, true), "go_full", "cgo_full"); !got.OK || got.Ratio != 1.5 {
		t.Fatalf("clean PairedRatio = %+v, want 1.5", got)
	}
	if got := PairedRatio(FilterClean(rows7, false), "go_full", "cgo_full"); !got.OK || got.Ratio != 100 {
		t.Fatalf("error PairedRatio = %+v, want 100", got)
	}
	// Failures count once per sample identity.
	failRows := []Row{
		{Key: key("r1", "a.go", "sha-a"), Mode: "cgo_full", Error: "x"},
		{Key: key("r1", "a.go", "sha-a"), Mode: "go_full", Error: "x"},
		{Key: key("r1", "a.go", "sha-a"), Mode: "go_parse_query", Error: "x"},
	}
	if n := UniqueFailureCount(failRows, func(r Row) bool { return r.Error != "" }); n != 1 {
		t.Fatalf("UniqueFailureCount = %d, want 1", n)
	}
}

func TestRejectedSampleIdentitiesCountFailuresAndMissing(t *testing.T) {
	rows := []Row{
		{Key: key("r1", "a.go", "sha-a"), Mode: "cgo_full", MedianNS: 100, Clean: true},
		{Key: key("r1", "a.go", "sha-a"), Mode: "go_full", MedianNS: 100, Clean: true},
		{Key: key("r1", "b.go", "sha-b1"), Mode: "go_full", MedianNS: 10, ParityError: "boom"},
		{Key: key("r1", "b.go", "sha-b2"), Mode: "cgo_full", MedianNS: 10},
	}
	if n := UniqueFailureCount(rows, func(r Row) bool { return r.ParityError != "" }); n != 1 {
		t.Fatalf("UniqueFailureCount = %d, want 1 (rejected rows must count)", n)
	}
	got := PairedRatio(rows, "go_full", "cgo_full")
	if !got.OK || got.Ratio != 1 || got.Matched != 1 || got.Missing < 1 {
		t.Fatalf("PairedRatio = %+v, want ratio 1 matched 1 missing >=1", got)
	}
}

func TestRejectedAmbiguousBlankRunIDCountsOnce(t *testing.T) {
	rows := []Row{
		{Key: key("r1", "a.go", "sha-a"), Mode: "cgo_full", MedianNS: 100, Clean: true},
		{Key: key("r1", "a.go", "sha-a"), Mode: "go_full", MedianNS: 100, Clean: true},
		{Key: key("r1", "b.go", "sha-b1"), Mode: "go_full", MedianNS: 10, ParityError: "boom"},
		{Key: key("", "b.go", "sha-b2"), Mode: "cgo_full", MedianNS: 10, ParityError: "boom"},
	}
	if n := UniqueFailureCount(rows, func(r Row) bool { return r.ParityError != "" }); n != 1 {
		t.Fatalf("UniqueFailureCount = %d, want 1 (blank-run rejected row must share the r1 identity)", n)
	}
	got := PairedRatio(rows, "go_full", "cgo_full")
	if !got.OK || got.Ratio != 1 || got.Matched != 1 || got.Missing != 1 {
		t.Fatalf("PairedRatio = %+v, want ratio 1 matched 1 missing 1", got)
	}
}
