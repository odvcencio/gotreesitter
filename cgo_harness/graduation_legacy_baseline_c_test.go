//go:build cgo && treesitter_c_parity

package cgoharness

import "testing"

func TestGraduationTimeBaselineComparison_Scenario(t *testing.T) {
	cases := []struct {
		name     string
		route    float64
		baseline float64
		negative bool
		wantBase float64
		wantPass bool
	}{
		{"route faster", 10, 12, false, 12, true},
		{"equal medians pass", 12, 12, false, 12, true},
		{"route slower", 13, 12, false, 12, false},
		{"negative makes baseline instant", 10, 12, true, 0, false},
	}
	for _, tc := range cases {
		gotBase, gotPass := gradTimeCell(tc.route, tc.baseline, tc.negative)
		if gotBase != tc.wantBase || gotPass != tc.wantPass {
			t.Fatalf("%s: gradTimeCell(%v, %v, %v) = (%v, %v), want (%v, %v)", tc.name, tc.route, tc.baseline, tc.negative, gotBase, gotPass, tc.wantBase, tc.wantPass)
		}
	}
	t.Setenv("GRAD_NEGATIVE", "10")
	if !gradNeg(10) || gradNeg(9) {
		t.Fatal("GRAD_NEGATIVE=10 does not select only item 10")
	}
	_, pass := gradTimeCell(10, 12, gradNeg(10))
	if pass {
		t.Fatal("GRAD_NEGATIVE=10 cell passed, want fail (baseline made faster)")
	}
	t.Setenv("GRAD_NEGATIVE", "")
	if _, pass := gradTimeCell(10, 12, gradNeg(10)); !pass {
		t.Fatal("cell without GRAD_NEGATIVE failed, want pass")
	}
}

func TestGradParseBaselineTimes_Scenario(t *testing.T) {
	out := "noise line\n" +
		"GRADTIME label=fresh size_kib=32 seed=1 ms=10.500000\n" +
		"GRADTIME label=edit size_kib=32 seed=1 ms=3.250000 edit_ms=0.500000 reparse_ms=2.750000\n" +
		"GRADTIME label=fresh size_kib=32 seed=2 ms=9.500000\n" +
		"GRADTIME label=edit size_kib=32 seed=2 ms=4.250000 edit_ms=0.250000 reparse_ms=4.000000\n" +
		"GRADTIME label=broken ms=notanumber\n"
	times := gradParseBaselineTimes(out)
	if len(times["fresh"]) != 2 || len(times["edit"]) != 2 || len(times["broken"]) != 0 {
		t.Fatalf("times = %+v", times)
	}
	if got := times["edit"][0]; got.ms != 3.25 || got.editMS != 0.5 || got.reparseMS != 2.75 {
		t.Fatalf("first edit timing = %+v", got)
	}
	vals := []float64{times["fresh"][0].ms, times["fresh"][1].ms}
	if got := gradMedian(vals); got != 10.5 {
		t.Fatalf("fresh median = %v, want 10.5", got)
	}
}
