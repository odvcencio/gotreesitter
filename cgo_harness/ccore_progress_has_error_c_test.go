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
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestCcoreProgressHasErrorMatchesC(t *testing.T) {
	// ccoreRouteCertify reads GRAD_ERR_REUSE when it certifies
	// (ccore_route_c_test.go:97), so set it first, as the incremental
	// probe did: with the ErrReuse mode the Go route reuses error
	// trees on reparse, as C does (internal/engine/ccore_bind.go,
	// the ErrReuse checks). t.Setenv restores the previous value
	// when the test ends. The fresh parses below have no old tree,
	// so the extra mode bit does not change them.
	t.Setenv("GRAD_ERR_REUSE", "1")
	defer ccoreRouteCertify(t)()

	// Baseline for the route counters (NIT-2). At the end, the core
	// must have served exactly one tree per Go parse this test makes
	// (goParses, counted in runGo and in the incremental subtest),
	// with no new declines.
	declinesBefore, freshBefore, incrBefore := bind.RouteCounters()
	declinesBeforeTotal := int64(0)
	for _, count := range declinesBefore {
		declinesBeforeTotal += count
	}
	goParses := 0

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
	// bracketing C flag is true; n0AfterDamage counts decided samples
	// of the n=0 parse alone whose offset lies after the damaged
	// region (offset > dmgEnd+w). cAny and goAny cover every sample,
	// excluded or not.
	type parseStats struct {
		goSamples     int
		excluded      int
		decided       int
		decidedTrue   int
		n0AfterDamage int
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
			if n == 0 && hasDamage && x > dmgEnd+w {
				stats.n0AfterDamage++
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
		goParses++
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

			fmt.Printf("CCOREPROGRESS family=%s parses=%d go_samples=%d excluded=%d decided=%d decided_true=%d n0_after_damage=%d mismatches=%d c_any=%t go_any=%t\n",
				fam.name, parses, stats.goSamples, stats.excluded, stats.decided, stats.decidedTrue, stats.n0AfterDamage, stats.mismatches, stats.cAny, stats.goAny)

			if stats.mismatches > 0 {
				t.Errorf("%s: has_error differs at %d decided sample(s) (first %d): %s",
					fam.name, stats.mismatches, len(stats.mismatchLines), strings.Join(stats.mismatchLines, "; "))
			}
			if stats.decided < 100 {
				t.Errorf("%s: the sweep decided too few samples (%d decided, want at least 100)", fam.name, stats.decided)
			}
			// MINOR-1: on the base code only the n=0 parse of the three
			// stray families below mismatches (7 decided samples after
			// the damage, each). Keep that power: the n=0 parse alone
			// must still decide at least 5 samples after the damaged
			// region, or a later change to the inputs or to polling
			// could silently remove the samples that catch the defect
			// while the sweep totals above still pass.
			if (fam.name == "stray_closer_in_array" || fam.name == "unknown_char_in_array" || fam.name == "invalid_byte_in_array") && stats.n0AfterDamage < 5 {
				t.Errorf("%s: n=0 parse decided too few samples after the damaged region (%d, want at least 5); those are the samples that catch the base-code defect, so the inputs or polling must keep them", fam.name, stats.n0AfterDamage)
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

		fmt.Printf("CCOREPROGRESS family=stray_closer_first parses=1 go_samples=%d excluded=%d decided=%d decided_true=%d n0_after_damage=%d mismatches=%d c_any=%t go_any=%t\n",
			stats.goSamples, stats.excluded, stats.decided, stats.decidedTrue, stats.n0AfterDamage, stats.mismatches, stats.cAny, stats.goAny)

		if stats.mismatches > 0 {
			t.Errorf("stray_closer_first: has_error differs at %d decided sample(s) (first %d): %s",
				stats.mismatches, len(stats.mismatchLines), strings.Join(stats.mismatchLines, "; "))
		}
		// MINOR-1: this single parse decides only a handful of samples
		// (7 on the current inputs); require at least 5, and at least 5
		// of them after the damaged region (this parse is the n=0 parse,
		// and on the base code its 7 after-damage samples all mismatch).
		if stats.decided < 5 {
			t.Errorf("stray_closer_first: decided too few samples (%d, want at least 5)", stats.decided)
		}
		if stats.n0AfterDamage < 5 {
			t.Errorf("stray_closer_first: n=0 parse decided too few samples after the damaged region (%d, want at least 5); those are the samples that catch the base-code defect, so the input or polling must keep them", stats.n0AfterDamage)
		}
	})

	t.Run("incremental_err_reuse_reparse", func(t *testing.T) {
		// MAJOR-1 regression: an incremental reparse of an error tree
		// reaches the deferred-skip path in recovery, which no fresh
		// parse above can reach (the fresh families have no old tree).
		// Pinned C recomputes has_error in the same call that pushes
		// the skipped token (C/parser.c:1473-1481), so the next poll
		// reads false; the Go core must do the same. Old source is
		// "[1nul\n}\n" + ",2" repeated 150 times + "]"; the edit
		// deletes bytes [3, 5) ("ul"), so the new source is
		// "[1n\n}\n" + ",2" repeated 150 times + "]". The reviewer
		// probe (GRAD_ERR_REUSE=1, set above before certifying, as the
		// probe did) measured C at {100, 200, 300, 307} all false,
		// head Go at {192, 307, 307, 307} all false, and base Go at
		// the same offsets all true.
		oldSrc := []byte("[1nul\n}\n" + strings.Repeat(",2", 150) + "]")
		newSrc := append(append([]byte(nil), oldSrc[:3]...), oldSrc[5:]...)
		pointRC := func(src []byte, off int) (uint32, uint32) {
			var row, col uint32
			for _, b := range src[:off] {
				if b == '\n' {
					row++
					col = 0
				} else {
					col++
				}
			}
			return row, col
		}
		sr, sc := pointRC(oldSrc, 3)
		oer, oec := pointRC(oldSrc, 5)
		ner, nec := pointRC(newSrc, 3)

		var reparseFreshDelta, reparseIncrDelta int64
		var reparseReusedSubtrees uint64
		runCIncr := func() progressResult {
			cp := sitter.NewParser()
			defer cp.Close()
			if err := cp.SetLanguage(cLang); err != nil {
				return progressResult{err: err}
			}
			cOld := cp.Parse(oldSrc, nil)
			if cOld == nil {
				return progressResult{err: fmt.Errorf("C old parse returned no tree")}
			}
			cOld.Edit(&sitter.InputEdit{StartByte: 3, OldEndByte: 5, NewEndByte: 3, StartPosition: sitter.Point{Row: uint(sr), Column: uint(sc)}, OldEndPosition: sitter.Point{Row: uint(oer), Column: uint(oec)}, NewEndPosition: sitter.Point{Row: uint(ner), Column: uint(nec)}})
			var calls []progressCall
			cNew := cp.ParseWithOptions(func(i int, _ sitter.Point) []byte {
				if i < len(newSrc) {
					return newSrc[i:]
				}
				return nil
			}, cOld, &sitter.ParseOptions{ProgressCallback: func(s sitter.ParseState) bool {
				calls = append(calls, progressCall{offset: s.CurrentByteOffset, hasError: s.HasError})
				return false
			}})
			cOld.Close()
			if cNew != nil {
				cNew.Close()
			}
			return progressResult{calls: calls}
		}

		runGoIncr := func() progressResult {
			p := g.NewParser(lang)
			goParses++
			gOld, err := p.Parse(oldSrc)
			if gOld != nil {
				defer gOld.Release()
			}
			if err != nil {
				return progressResult{err: err}
			}
			if gOld == nil {
				return progressResult{err: fmt.Errorf("Go old parse returned no tree")}
			}
			gOld.Edit(g.InputEdit{StartByte: 3, OldEndByte: 5, NewEndByte: 3, StartPoint: g.Point{Row: sr, Column: sc}, OldEndPoint: g.Point{Row: oer, Column: oec}, NewEndPoint: g.Point{Row: ner, Column: nec}})
			var calls []progressCall
			p.SetProgressCallback(func(s g.ParseState) bool {
				calls = append(calls, progressCall{offset: s.CurrentByteOffset, hasError: s.HasError})
				return false
			})
			_, freshBeforeReparse, incrBeforeReparse := bind.RouteCounters()
			goParses++
			gNew, prof, err := p.ParseIncrementalProfiled(newSrc, gOld)
			reparseReusedSubtrees = prof.ReusedSubtrees
			_, freshAfterReparse, incrAfterReparse := bind.RouteCounters()
			reparseFreshDelta = freshAfterReparse - freshBeforeReparse
			reparseIncrDelta = incrAfterReparse - incrBeforeReparse
			if gNew != nil {
				gNew.Release()
			}
			if err != nil {
				return progressResult{calls: calls, err: err}
			}
			return progressResult{calls: calls}
		}

		deadline := time.After(60 * time.Second)
		runIncr := func(side string, fn func() progressResult) progressResult {
			done := make(chan progressResult, 1)
			go func() { done <- fn() }()
			select {
			case r := <-done:
				if r.err != nil {
					t.Fatalf("incremental_err_reuse_reparse %s: %v", side, r.err)
				}
				return r
			case <-deadline:
				t.Fatalf("incremental_err_reuse_reparse %s: exceeded 60s deadline", side)
				return progressResult{}
			}
		}
		cRes := runIncr("C", runCIncr)
		goRes := runIncr("Go", runGoIncr)
		cCalls, goCalls := cRes.calls, goRes.calls

		// The reparse must have been served by the core as an
		// incremental reuse, not as a fresh fallback.
		if reparseIncrDelta != 1 {
			t.Errorf("incremental_err_reuse_reparse: reparse was not served by the core with reuse (servedIncr delta=%d, servedFresh delta=%d, want servedIncr delta=1)", reparseIncrDelta, reparseFreshDelta)
		}
		// The route counter above only proves the core served
		// the reparse incrementally; it does not prove the error tree
		// was reused, which is the only way the deferred-skip path runs.
		if reparseReusedSubtrees == 0 {
			t.Errorf("incremental_err_reuse_reparse: reparse reused nothing (ReusedSubtrees=%d), so the family did not exercise the deferred-skip path", reparseReusedSubtrees)
		}

		// In newSrc the retained damage is the stray '}' at byte 4, so
		// dmgEnd is 5. A Go sample is decided as in the fresh families
		// (bracketing C samples on the same side of the damage window
		// that agree on the flag), but only samples after dmgEnd+w are
		// considered: at or before that offset the two sides may poll
		// different stack versions. There is deliberately no tail
		// exclusion here, unlike the fresh families: the EOF polls at
		// offset 307 are decided (their bracketing C sample at 307
		// agrees with itself) and are part of what catches the defect.
		const dmgEnd = 5
		var cKept []progressCall
		for _, c := range cCalls {
			if int(c.offset) > dmgEnd+w {
				cKept = append(cKept, c)
			}
		}
		decided, decidedFalse, mismatches := 0, 0, 0
		var mismatchLines []string
		for _, gc := range goCalls {
			x := int(gc.offset)
			if x <= dmgEnd+w {
				continue
			}
			c1, c2 := -1, -1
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
			decided++
			if !cFlag && !gc.hasError {
				decidedFalse++
			}
			if gc.hasError != cFlag {
				mismatches++
				if len(mismatchLines) < 10 {
					mismatchLines = append(mismatchLines, fmt.Sprintf("offset=%d go=%t c=%t (c samples at %d and %d)", x, gc.hasError, cFlag, cKept[c1].offset, cKept[c2].offset))
				}
			}
		}

		fmt.Printf("CCOREPROGRESS family=incremental_err_reuse_reparse c_samples=%d go_samples=%d decided=%d decided_false=%d mismatches=%d reparse_fresh_delta=%d reparse_incr_delta=%d reused_subtrees=%d\n", len(cCalls), len(goCalls), decided, decidedFalse, mismatches, reparseFreshDelta, reparseIncrDelta, reparseReusedSubtrees)

		if mismatches > 0 {
			t.Errorf("incremental_err_reuse_reparse: has_error differs at %d decided sample(s) (first %d): %s", mismatches, len(mismatchLines), strings.Join(mismatchLines, "; "))
		}
		if decided < 4 {
			t.Errorf("incremental_err_reuse_reparse: decided too few samples (%d, want at least 4)", decided)
		}
		if decidedFalse < 1 {
			t.Errorf("incremental_err_reuse_reparse: no decided sample where both sides report false (%d, want at least 1)", decidedFalse)
		}
	})

	// NIT-2: every Go parse this test made (the fresh sweeps, the
	// stray_closer_first parse, and the old-tree parse plus the
	// incremental reparse above) must have been served by the core,
	// with no new declines.
	declinesAfter, freshAfter, incrAfter := bind.RouteCounters()
	declinesAfterTotal := int64(0)
	for _, count := range declinesAfter {
		declinesAfterTotal += count
	}
	served := (freshAfter - freshBefore) + (incrAfter - incrBefore)
	if served != int64(goParses) || declinesAfterTotal != declinesBeforeTotal {
		t.Errorf("core served %d of %d Go parses (servedFresh delta=%d servedIncr delta=%d declines delta=%d); every Go parse in this test must be core-served", served, goParses, freshAfter-freshBefore, incrAfter-incrBefore, declinesAfterTotal-declinesBeforeTotal)
	}
}
