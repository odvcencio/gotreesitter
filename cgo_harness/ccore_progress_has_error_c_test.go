//go:build cgo && treesitter_c_parity

package cgoharness

// Differential for the has_error flag passed to the progress callback.
//
// Pinned C keeps self->has_error and passes it to the progress callback
// (C/parser.c:1588, parse_state.has_error = self->has_error). It is
// recomputed only at the end of ts_parser__recover (C/parser.c:1473-1481):
// true only when EVERY stack version is in error. The Go core recomputes
// the same flag on its fast paths (see internal/ccore/recover.go
// recomputeHasError).
//
// The two sides poll at different cadences, by design. C calls
// ts_parser__check_progress on every pass of the loop in
// ts_parser__advance (C/parser.c:1654, once per 100 passes), while the Go
// core calls checkProgress once per advance call (see the comment above
// the call in internal/ccore/parser.go). Both report the position of the
// stack version and the parser's has_error flag at that moment.
//
// Right after a damaged token, two stack versions can exist at the same
// byte offset: the version that skipped the token (still reporting true
// before its next recovery step) and the recovered version (false). The
// two sides can poll different versions there, so the flag is not a
// function of the offset near the damage and a sweep over the damage
// position cannot decide it. The comparison therefore stays within one
// parse, and leaves out the neighbourhoods where several versions
// coexist.
//
// For each parse, let dmgStart and dmgEnd be the byte offsets where the
// damage starts and ends (for clean_array there is no damage; for
// unterminated_array dmgStart = dmgEnd = len(src)), and let W = 16. A
// sample is excluded when its offset lies in [dmgStart-1, dmgStart+W],
// in [dmgEnd-W, dmgEnd+W], or at or after len(src)-W. For each
// remaining Go sample at offset x, take c1 = the last remaining C
// sample with offset <= x and c2 = the first remaining C sample with
// offset >= x. The Go sample is decided when both exist, c1 and c2
// report the same flag, and no excluded window lies between them (they
// are on the same side of every damage window). A decided Go sample
// must report that same flag. Clean inputs must never report true on
// either side.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestCcoreProgressHasErrorMatchesC(t *testing.T) {
	defer ccoreRouteCertify(t)()

	entry := grammars.DetectLanguageByName("json")
	if entry == nil || entry.Language() == nil {
		t.Fatal("json grammar unavailable")
	}
	lang := entry.Language()
	cLang, err := COracleLanguage("json")
	if err != nil {
		t.Fatal(err)
	}

	type progressCall struct {
		offset   uint32
		hasError bool
	}
	type progressResult struct {
		calls []progressCall
		err   error
	}

	// parseStats accumulates the comparison over the parses of one
	// family (or the single stray_closer_first parse). goSamples and
	// excluded count Go samples; decided counts decided Go samples,
	// including mismatches; decidedTrue counts decided samples whose
	// bracketing C flag is true. cAny and goAny cover every sample,
	// excluded or not.
	type parseStats struct {
		goSamples     int
		excluded      int
		decided       int
		decidedTrue   int
		mismatches    int
		mismatchLines []string
		cAny          bool
		goAny         bool
	}

	const w = 16

	// compareParse applies the within-parse rule for one parse. n is
	// the sweep index used in mismatch lines (0 for the single fixed
	// parse). hasDamage is false only for clean_array, which has no
	// damage windows; the tail window still applies there.
	compareParse := func(cCalls, goCalls []progressCall, srcLen, dmgStart, dmgEnd, n int, hasDamage bool, stats *parseStats) {
		excluded := func(offset int) bool {
			if offset >= srcLen-w {
				return true
			}
			if !hasDamage {
				return false
			}
			if offset >= dmgStart-1 && offset <= dmgStart+w {
				return true
			}
			if offset >= dmgEnd-w && offset <= dmgEnd+w {
				return true
			}
			return false
		}
		sameRegion := func(a, b int) bool {
			if !hasDamage {
				return true
			}
			if a < dmgStart-1 && b < dmgStart-1 {
				return true
			}
			if a > dmgStart+w && a < dmgEnd-w && b > dmgStart+w && b < dmgEnd-w {
				return true
			}
			if a > dmgEnd+w && b > dmgEnd+w {
				return true
			}
			return false
		}

		var cKept []progressCall
		for _, c := range cCalls {
			if c.hasError {
				stats.cAny = true
			}
			if !excluded(int(c.offset)) {
				cKept = append(cKept, c)
			}
		}
		for _, gc := range goCalls {
			if gc.hasError {
				stats.goAny = true
			}
			stats.goSamples++
			x := int(gc.offset)
			if excluded(x) {
				stats.excluded++
				continue
			}
			c1 := -1
			c2 := -1
			for i, c := range cKept {
				if int(c.offset) <= x {
					c1 = i
				}
				if c2 < 0 && int(c.offset) >= x {
					c2 = i
				}
			}
			if c1 < 0 || c2 < 0 {
				continue
			}
			cFlag := cKept[c1].hasError
			if cKept[c2].hasError != cFlag {
				continue
			}
			if !sameRegion(int(cKept[c1].offset), int(cKept[c2].offset)) {
				continue
			}
			stats.decided++
			if cFlag {
				stats.decidedTrue++
			}
			if gc.hasError != cFlag {
				stats.mismatches++
				if len(stats.mismatchLines) < 10 {
					stats.mismatchLines = append(stats.mismatchLines, fmt.Sprintf("n=%d offset=%d go=%t c=%t (c samples at %d and %d)", n, x, gc.hasError, cFlag, cKept[c1].offset, cKept[c2].offset))
				}
			}
		}
	}

	runC := func(src []byte) progressResult {
		cp := sitter.NewParser()
		defer cp.Close()
		if err := cp.SetLanguage(cLang); err != nil {
			return progressResult{err: err}
		}
		var calls []progressCall
		tree := cp.ParseWithOptions(func(i int, _ sitter.Point) []byte {
			if i < len(src) {
				return src[i:]
			}
			return nil
		}, nil, &sitter.ParseOptions{ProgressCallback: func(s sitter.ParseState) bool {
			calls = append(calls, progressCall{offset: s.CurrentByteOffset, hasError: s.HasError})
			return false
		}})
		if tree != nil {
			tree.Close()
		}
		return progressResult{calls: calls}
	}

	runGo := func(src []byte) progressResult {
		p := g.NewParser(lang)
		var calls []progressCall
		p.SetProgressCallback(func(s g.ParseState) bool {
			calls = append(calls, progressCall{offset: s.CurrentByteOffset, hasError: s.HasError})
			return false
		})
		tree, err := p.Parse(src)
		if tree != nil {
			tree.Release()
		}
		if err != nil {
			return progressResult{calls: calls, err: err}
		}
		return progressResult{calls: calls}
	}

	// runBoth runs both parsers on src with a 60 second deadline covering
	// both parses (one sweep input, or the single fixed input below).
	runBoth := func(t *testing.T, label string, src []byte) ([]progressCall, []progressCall) {
		deadline := time.After(60 * time.Second)
		run := func(side string, fn func() progressResult) progressResult {
			done := make(chan progressResult, 1)
			go func() { done <- fn() }()
			select {
			case r := <-done:
				if r.err != nil {
					t.Fatalf("%s %s: %v", label, side, r.err)
				}
				return r
			case <-deadline:
				t.Fatalf("%s %s: exceeded 60s deadline", label, side)
				return progressResult{}
			}
		}
		cRes := run("C", func() progressResult { return runC(src) })
		goRes := run("Go", func() progressResult { return runGo(src) })
		return cRes.calls, goRes.calls
	}

	// A valid JSON array of 400 numbers: [0,1,...,399]. Used by the
	// stray_closer_first subtest below.
	var numbers strings.Builder
	numbers.WriteByte('[')
	for i := 0; i < 400; i++ {
		if i > 0 {
			numbers.WriteByte(',')
		}
		fmt.Fprintf(&numbers, "%d", i)
	}
	numbers.WriteByte(']')
	array400 := []byte(numbers.String())

	type family struct {
		name  string
		clean bool
		build func(n int) ([]byte, int, int)
	}

	// build returns the input, dmgStart and dmgEnd. For the first four
	// families the damage starts after "[" and n copies of "1,", so
	// dmgStart = 1+2n and dmgEnd = dmgStart plus the damage length
	// (1, 2, 1 and 300 bytes respectively). For unterminated_array
	// dmgStart = dmgEnd = len(src); for clean_array there is no damage
	// and the returned offsets are unused.
	families := []family{
		{
			name: "stray_closer_in_array",
			build: func(n int) ([]byte, int, int) {
				dmgStart := 1 + 2*n
				src := []byte("[" + strings.Repeat("1,", n) + "}" + strings.Repeat(",2", 400) + "]")
				return src, dmgStart, dmgStart + 1
			},
		},
		{
			name: "unknown_char_in_array",
			build: func(n int) ([]byte, int, int) {
				dmgStart := 1 + 2*n
				// "\u00ff" is U+00FF, the two-byte UTF-8 character.
				src := []byte("[" + strings.Repeat("1,", n) + "\u00ff" + strings.Repeat(",2", 400) + "]")
				return src, dmgStart, dmgStart + 2
			},
		},
		{
			name: "invalid_byte_in_array",
			build: func(n int) ([]byte, int, int) {
				dmgStart := 1 + 2*n
				// "\xff" is the single byte 0xff, invalid UTF-8.
				src := []byte("[" + strings.Repeat("1,", n) + "\xff" + strings.Repeat(",2", 400) + "]")
				return src, dmgStart, dmgStart + 1
			},
		},
		{
			name: "many_stray_closers_in_array",
			build: func(n int) ([]byte, int, int) {
				dmgStart := 1 + 2*n
				src := []byte("[" + strings.Repeat("1,", n) + strings.Repeat("}", 300) + strings.Repeat(",2", 400) + "]")
				return src, dmgStart, dmgStart + 300
			},
		},
		{
			name: "unterminated_array",
			build: func(n int) ([]byte, int, int) {
				src := []byte("[" + strings.Repeat("1,", 300+n))
				return src, len(src), len(src)
			},
		},
		{
			name:  "clean_array",
			clean: true,
			build: func(n int) ([]byte, int, int) {
				src := []byte("[" + strings.Repeat("1,", 300+n) + "1]")
				return src, 0, 0
			},
		},
	}

	for _, fam := range families {
		t.Run(fam.name, func(t *testing.T) {
			var stats parseStats
			parses := 0
			for n := 0; n < 120; n++ {
				src, dmgStart, dmgEnd := fam.build(n)
				parses++
				label := fmt.Sprintf("%s n=%d", fam.name, n)
				cCalls, goCalls := runBoth(t, label, src)
				compareParse(cCalls, goCalls, len(src), dmgStart, dmgEnd, n, !fam.clean, &stats)
			}

			fmt.Printf("CCOREPROGRESS family=%s parses=%d go_samples=%d excluded=%d decided=%d decided_true=%d mismatches=%d c_any=%t go_any=%t\n",
				fam.name, parses, stats.goSamples, stats.excluded, stats.decided, stats.decidedTrue, stats.mismatches, stats.cAny, stats.goAny)

			if stats.mismatches > 0 {
				t.Errorf("%s: has_error differs at %d decided sample(s) (first %d): %s",
					fam.name, stats.mismatches, len(stats.mismatchLines), strings.Join(stats.mismatchLines, "; "))
			}
			if stats.decided < 100 {
				t.Errorf("%s: the sweep decided too few samples (%d decided, want at least 100)", fam.name, stats.decided)
			}
			if fam.name == "many_stray_closers_in_array" && stats.decidedTrue == 0 {
				t.Errorf("%s: no decided sample has flag true", fam.name)
			}
			if fam.clean && (stats.cAny || stats.goAny) {
				t.Errorf("%s: clean input reported has_error=true (C any=%t Go any=%t); want never true",
					fam.name, stats.cAny, stats.goAny)
			}
		})
	}

	t.Run("stray_closer_first", func(t *testing.T) {
		src := append([]byte("}\n"), array400...)
		cCalls, goCalls := runBoth(t, "stray_closer_first", src)
		var stats parseStats
		compareParse(cCalls, goCalls, len(src), 0, 1, 0, true, &stats)

		fmt.Printf("CCOREPROGRESS family=stray_closer_first parses=1 go_samples=%d excluded=%d decided=%d decided_true=%d mismatches=%d c_any=%t go_any=%t\n",
			stats.goSamples, stats.excluded, stats.decided, stats.decidedTrue, stats.mismatches, stats.cAny, stats.goAny)

		if stats.mismatches > 0 {
			t.Errorf("stray_closer_first: has_error differs at %d decided sample(s) (first %d): %s",
				stats.mismatches, len(stats.mismatchLines), strings.Join(stats.mismatchLines, "; "))
		}
	})
}
