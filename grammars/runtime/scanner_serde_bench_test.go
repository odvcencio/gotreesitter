//go:build !grammar_subset

package grammarruntime

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

func buildTlaContextBytes(jlists [][2]int, proofs []int32, lastProof int32, seenProof bool) []byte {
	var b []byte
	b = binary.LittleEndian.AppendUint16(b, uint16(len(jlists)))
	for _, jl := range jlists {
		b = append(b, uint8(jl[0]))
		b = binary.LittleEndian.AppendUint16(b, uint16(jl[1]))
	}
	b = binary.LittleEndian.AppendUint16(b, uint16(len(proofs)))
	for _, p := range proofs {
		b = binary.LittleEndian.AppendUint32(b, uint32(p))
	}
	b = binary.LittleEndian.AppendUint32(b, uint32(lastProof))
	if seenProof {
		b = append(b, 1)
	} else {
		b = append(b, 0)
	}
	return b
}

func buildTlaNestedBytes(enclosing [][]byte, current []byte) []byte {
	var b []byte
	b = binary.LittleEndian.AppendUint16(b, uint16(len(enclosing)+1))
	for _, ctx := range enclosing {
		b = binary.LittleEndian.AppendUint32(b, uint32(len(ctx)))
	}
	b = binary.LittleEndian.AppendUint32(b, uint32(len(current)))
	for _, ctx := range enclosing {
		b = append(b, ctx...)
	}
	b = append(b, current...)
	return b
}

func buildRubyHeredocBytes(words ...string) []byte {
	var b []byte
	b = append(b, 0) // literalDepth
	b = append(b, byte(len(words)))
	for i, w := range words {
		b = append(b, 1, 1, byte(i&1)) // endWordIndentationAllowed, allowsInterpolation, started
		b = binary.NativeEndian.AppendUint32(b, uint32(len(w)))
		b = append(b, w...)
	}
	return b
}

func buildHclBytes(ids ...string) []byte {
	var b []byte
	b = binary.LittleEndian.AppendUint32(b, uint32(len(ids)))
	for _, id := range ids {
		b = binary.LittleEndian.AppendUint32(b, uint32(hclCtxHeredocTemplate))
		b = binary.LittleEndian.AppendUint32(b, uint32(len(id)))
		b = append(b, id...)
	}
	return b
}

func buildDockerfileBytes(inHeredoc, stripping bool, delims ...string) []byte {
	var b []byte
	if inHeredoc {
		b = append(b, 1)
	} else {
		b = append(b, 0)
	}
	if stripping {
		b = append(b, 1)
	} else {
		b = append(b, 0)
	}
	for _, d := range delims {
		b = append(b, d...)
		b = append(b, 0)
	}
	b = append(b, 0)
	return b
}

func buildCrystalHeredocBytes(ids ...string) []byte {
	var b []byte
	b = append(b, 0, 0, 0) // hasLeadingWhitespace, previousLineContinued, nLit
	b = append(b, byte(len(ids)))
	for i, id := range ids {
		b = append(b, 1, byte(i&1), byte(len(id))) // allowEscapes, started, idLen
		b = append(b, id...)
	}
	return b
}

func buildPhpHeredocBytes(words ...string) []byte {
	var b []byte
	b = append(b, byte(len(words)))
	for _, w := range words {
		b = append(b, 1) // endWordIndentAllowed
		b = binary.LittleEndian.AppendUint32(b, uint32(len(w)))
		for _, r := range w {
			b = binary.LittleEndian.AppendUint32(b, uint32(r))
		}
	}
	return b
}

func serdeFixtureCrystal() []byte {
	return buildCrystalHeredocBytes("EOF_OUTER", "INNER_DOC")
}

func serdeFixturePhp() []byte {
	return buildPhpHeredocBytes("EOF_OUTER", "INNER_DOC")
}

func serdeFixtureSql() []byte {
	return []byte("\x01$body_tag$")
}

func serdeFixtureTlaplus() []byte {
	ctx0 := buildTlaContextBytes([][2]int{{0, 2}, {1, 6}}, []int32{1, 2}, 2, true)
	ctx1 := buildTlaContextBytes([][2]int{{0, 4}}, []int32{1}, 1, false)
	cur := buildTlaContextBytes([][2]int{{1, 8}}, []int32{3}, 3, true)
	return buildTlaNestedBytes([][]byte{ctx0, ctx1}, cur)
}

func serdeFixtureRuby() []byte {
	return buildRubyHeredocBytes("EOF_OUTER", "INNER_DOC")
}

func serdeFixtureHcl() []byte {
	return buildHclBytes("EOF", "SCRIPT_BLOCK")
}

func serdeFixtureDockerfile() []byte {
	return buildDockerfileBytes(true, true, "-EOF", " SCRIPT_END")
}

func TestScannerSerdeRoundTripAndZeroAlloc(t *testing.T) {
	cases := []struct {
		name    string
		scanner gotreesitter.ExternalScanner
		fixture []byte
	}{
		{name: "tlaplus", scanner: tlaplusExternalScanner{}, fixture: serdeFixtureTlaplus()},
		{name: "ruby", scanner: rubyExternalScanner{}, fixture: serdeFixtureRuby()},
		{name: "hcl", scanner: hclExternalScanner{}, fixture: serdeFixtureHcl()},
		{name: "dockerfile", scanner: dockerfileExternalScanner{}, fixture: serdeFixtureDockerfile()},
		{name: "crystal", scanner: crystalExternalScanner{}, fixture: serdeFixtureCrystal()},
		{name: "php", scanner: phpExternalScanner{}, fixture: serdeFixturePhp()},
		{name: "sql", scanner: sqlExternalScanner{}, fixture: serdeFixtureSql()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := tc.scanner.Create()
			defer tc.scanner.Destroy(state)
			buf := make([]byte, 1024)

			// Warm up backing buffers and verify round-trip equality.
			tc.scanner.Deserialize(state, tc.fixture)
			n := tc.scanner.Serialize(state, buf)
			if !bytes.Equal(buf[:n], tc.fixture) {
				t.Fatalf("round-trip mismatch: got %x, want %x", buf[:n], tc.fixture)
			}

			allocs := testing.AllocsPerRun(100, func() {
				tc.scanner.Deserialize(state, tc.fixture)
				written := tc.scanner.Serialize(state, buf)
				if written != n {
					t.Fatalf("serialized length changed: %d != %d", written, n)
				}
			})
			if allocs != 0 {
				t.Fatalf("%s steady-state Deserialize+Serialize allocs = %.2f, want 0", tc.name, allocs)
			}
		})
	}
}

func TestScannerSerdeEdgeCasesAndScanReuse(t *testing.T) {
	t.Run("tlaplus_nested_depth_over_8_and_pcal_cycle", func(t *testing.T) {
		sc := tlaplusExternalScanner{}
		state := sc.Create()
		defer sc.Destroy(state)
		buf := make([]byte, 4096)

		var enclosing [][]byte
		for i := 0; i < 10; i++ {
			enclosing = append(enclosing, buildTlaContextBytes([][2]int{{i & 1, i * 2}}, []int32{int32(i)}, int32(i), i%2 == 0))
		}
		cur := buildTlaContextBytes([][2]int{{0, 4}}, []int32{9}, 9, true)
		fixture := buildTlaNestedBytes(enclosing, cur)

		sc.Deserialize(state, fixture)
		n := sc.Serialize(state, buf)
		if !bytes.Equal(buf[:n], fixture) {
			t.Fatalf("deep nested round-trip mismatch")
		}

		// Undersized Serialize reports incomplete without panicking.
		if got := sc.Serialize(state, buf[:2]); got != 0 {
			t.Fatalf("undersized serialize returned %d, want 0", got)
		}
		if !state.(*tlaNestedScanner).CheckpointIncomplete() {
			t.Fatal("expected CheckpointIncomplete after undersized serialize")
		}

		// Malformed buffer resets cleanly.
		sc.Deserialize(state, []byte{0x05, 0x00})
		n = sc.Serialize(state, buf)
		wantEmpty := buildTlaNestedBytes(nil, buildTlaContextBytes(nil, nil, -1, false))
		if !bytes.Equal(buf[:n], wantEmpty) {
			t.Fatalf("malformed deserialize produced %x, want empty %x", buf[:n], wantEmpty)
		}

		// PcalStart/PcalEnd round-trip preserves enclosing context bytes.
		sc.Deserialize(state, serdeFixtureTlaplus())
		beforeLen := sc.Serialize(state, buf)
		before := append([]byte(nil), buf[:beforeLen]...)

		validStart := make([]bool, tlaTokenCount)
		validStart[tlaTokPcalStart] = true
		validEnd := make([]bool, tlaTokenCount)
		validEnd[tlaTokPcalEnd] = true
		lex := newPortParityLexer([]byte("x"), 0, 0, 0)
		raw := scanner.UnwrapHostLexer(lex)
		src := []byte("x")

		// Warm up slot capacity.
		if !sc.Scan(state, lex, validStart) {
			t.Fatal("PcalStart warmup failed")
		}
		raw.Reset(src, 0, 0, 0)
		if !sc.Scan(state, lex, validEnd) {
			t.Fatal("PcalEnd warmup failed")
		}
		afterLen := sc.Serialize(state, buf)
		if !bytes.Equal(buf[:afterLen], before) {
			t.Fatalf("PcalStart/End altered state: got %x, want %x", buf[:afterLen], before)
		}

		allocs := testing.AllocsPerRun(100, func() {
			raw.Reset(src, 0, 0, 0)
			if !sc.Scan(state, lex, validStart) {
				t.Fatal("PcalStart failed")
			}
			raw.Reset(src, 0, 0, 0)
			if !sc.Scan(state, lex, validEnd) {
				t.Fatal("PcalEnd failed")
			}
		})
		if allocs != 0 {
			t.Fatalf("tlaplus PcalStart/End steady-state allocs = %.2f, want 0", allocs)
		}
	})

	t.Run("ruby_pop_rotate_no_aliasing", func(t *testing.T) {
		sc := rubyExternalScanner{}
		state := sc.Create()
		defer sc.Destroy(state)
		buf := make([]byte, rbyMaxSerialize)

		// Start with 3 heredocs [AAA, BBBBB, CCC], pop AAA, push DDDDDDD.
		// Remaining must be [BBBBB, CCC, DDDDDDD] without aliasing.
		initial := buildRubyHeredocBytes("AAA", "BBBBB", "CCC")
		sc.Deserialize(state, initial)

		validEnd := make([]bool, rbyTokenCount)
		validEnd[rbyTokHeredocContent] = true
		validStart := make([]bool, rbyTokenCount)
		validStart[rbyTokStringStart] = true

		// Pop AAA (empty line matching "AAA\n").
		endSrc := []byte("AAA\n")
		lex := newPortParityLexer(endSrc, 0, 0, 0)
		raw := scanner.UnwrapHostLexer(lex)
		if !sc.Scan(state, lex, validEnd) {
			t.Fatal("expected heredoc end for AAA")
		}
		// Push DDDDDDD (longer than AAA so backing buffer grows cleanly).
		openSrc := []byte("<<-DDDDDDD\n")
		raw.Reset(openSrc, 0, 0, 0)
		if !sc.Scan(state, lex, validStart) {
			t.Fatal("expected heredoc open for DDDDDDD")
		}
		n := sc.Serialize(state, buf)
		// Expected: BBBBB (started=1), CCC (started=0), DDDDDDD (started=0).
		var want []byte
		want = append(want, 0, 3)
		for i, w := range []string{"BBBBB", "CCC", "DDDDDDD"} {
			if i == 2 {
				want = append(want, 1, 1, 0)
			} else {
				want = append(want, 1, 1, byte((i+1)&1))
			}
			want = binary.NativeEndian.AppendUint32(want, uint32(len(w)))
			want = append(want, w...)
		}
		if !bytes.Equal(buf[:n], want) {
			t.Fatalf("after pop+push mismatch:\ngot:  %x\nwant: %x", buf[:n], want)
		}

		// Steady-state pop+push with existing capacity allocates nothing.
		openShort := []byte("<<-EEE\n")
		popB := []byte("BBBBB\n")
		// Warm up open/close.
		raw.Reset(popB, 0, 0, 0)
		if !sc.Scan(state, lex, validEnd) {
			t.Fatal("expected heredoc end for BBBBB")
		}
		raw.Reset(openShort, 0, 0, 0)
		if !sc.Scan(state, lex, validStart) {
			t.Fatal("expected heredoc open for EEE")
		}
		cycleSrc := [][]byte{[]byte("CCC\n"), []byte("<<-FFF\n"), []byte("DDDDDDD\n"), []byte("<<-GGG\n")}
		allocs := testing.AllocsPerRun(50, func() {
			raw.Reset(cycleSrc[0], 0, 0, 0)
			if !sc.Scan(state, lex, validEnd) {
				t.Fatal("pop CCC failed")
			}
			raw.Reset(cycleSrc[1], 0, 0, 0)
			if !sc.Scan(state, lex, validStart) {
				t.Fatal("push FFF failed")
			}
			raw.Reset(cycleSrc[2], 0, 0, 0)
			if !sc.Scan(state, lex, validEnd) {
				t.Fatal("pop DDDDDDD failed")
			}
			raw.Reset(cycleSrc[3], 0, 0, 0)
			if !sc.Scan(state, lex, validStart) {
				t.Fatal("push GGG failed")
			}
			// Restore deterministic state via Deserialize (also 0 allocs).
			sc.Deserialize(state, initial)
		})
		if allocs != 0 {
			t.Fatalf("ruby steady-state pop+push+deserialize allocs = %.2f, want 0", allocs)
		}
	})

	t.Run("ruby_zero_length_heredoc_word", func(t *testing.T) {
		sc := rubyExternalScanner{}
		state := sc.Create()
		defer sc.Destroy(state)
		buf := make([]byte, rbyMaxSerialize)
		fixture := buildRubyHeredocBytes("")
		sc.Deserialize(state, fixture)
		n := sc.Serialize(state, buf)
		if !bytes.Equal(buf[:n], fixture) {
			t.Fatalf("zero-len word round-trip mismatch: got %x, want %x", buf[:n], fixture)
		}
	})

	t.Run("hcl_long_identifier_and_scan_reuse", func(t *testing.T) {
		sc := hclExternalScanner{}
		state := sc.Create()
		defer sc.Destroy(state)
		buf := make([]byte, 1024)

		valid := make([]bool, hclTokenCount)
		valid[hclTokHeredocIdentifier] = true
		longID := strings.Repeat("Z", 80)
		lex := newPortParityLexer([]byte(longID+"\n"), 0, 0, 0)
		raw := scanner.UnwrapHostLexer(lex)
		if !sc.Scan(state, lex, valid) {
			t.Fatal("expected long heredoc identifier scan to succeed")
		}
		n := sc.Serialize(state, buf)
		want := buildHclBytes(longID)
		if !bytes.Equal(buf[:n], want) {
			t.Fatalf("long HCL heredoc mismatch: got %x, want %x", buf[:n], want)
		}

		// Close the long heredoc.
		closeSrc := []byte("\n" + longID + "\n")
		raw.Reset(closeSrc, 0, 0, 0)
		if !sc.Scan(state, lex, valid) {
			t.Fatal("expected long heredoc close to succeed")
		}

		// Steady-state short open/close allocates nothing.
		openShort := []byte("EOF\n")
		closeShort := []byte("\nEOF\n")
		raw.Reset(openShort, 0, 0, 0)
		if !sc.Scan(state, lex, valid) {
			t.Fatal("open warmup failed")
		}
		raw.Reset(closeShort, 0, 0, 0)
		if !sc.Scan(state, lex, valid) {
			t.Fatal("close warmup failed")
		}
		allocs := testing.AllocsPerRun(100, func() {
			raw.Reset(openShort, 0, 0, 0)
			if !sc.Scan(state, lex, valid) {
				t.Fatal("open failed")
			}
			raw.Reset(closeShort, 0, 0, 0)
			if !sc.Scan(state, lex, valid) {
				t.Fatal("close failed")
			}
		})
		if allocs != 0 {
			t.Fatalf("hcl steady-state heredoc open+close allocs = %.2f, want 0", allocs)
		}
	})

	t.Run("dockerfile_long_delim_overflow_nul_and_rotate", func(t *testing.T) {
		sc := dockerfileExternalScanner{}
		state := sc.Create()
		defer sc.Destroy(state)
		buf := make([]byte, 2048)

		validMarker := make([]bool, dockerfileTokenCount)
		validMarker[dockerfileTokMarker] = true
		validEnd := make([]bool, dockerfileTokenCount)
		validEnd[dockerfileTokEnd] = true

		// Delimiter > 64 bytes spills stack buffer cleanly.
		longDelim := strings.Repeat("M", 80)
		lex := newPortParityLexer([]byte("<<-"+longDelim+"\n"), 0, 0, 0)
		raw := scanner.UnwrapHostLexer(lex)
		if !sc.Scan(state, lex, validMarker) {
			t.Fatal("expected long dockerfile marker scan")
		}
		n := sc.Serialize(state, buf)
		want := buildDockerfileBytes(false, true, "-"+longDelim)
		if !bytes.Equal(buf[:n], want) {
			t.Fatalf("long dockerfile marker mismatch: got %x, want %x", buf[:n], want)
		}

		// Overflow >= 510 bytes is ignored without crashing.
		huge := "<<-" + strings.Repeat("Q", 520) + "\n"
		sc.Deserialize(state, nil)
		raw.Reset([]byte(huge), 0, 0, 0)
		if !sc.Scan(state, lex, validMarker) {
			t.Fatal("expected overflow marker scan to return true")
		}
		n = sc.Serialize(state, buf)
		if !bytes.Equal(buf[:n], buildDockerfileBytes(false, false)) {
			t.Fatalf("overflow marker should not push delimiter, got %x", buf[:n])
		}

		// Swap-rotation preserves remaining delimiters without aliasing.
		initial := buildDockerfileBytes(true, true, "-AA", " BBBB", "-CCCCCC")
		sc.Deserialize(state, initial)
		raw.Reset([]byte("AA\n"), 0, 0, 0)
		if !sc.Scan(state, lex, validEnd) {
			t.Fatal("expected AA close")
		}
		raw.Reset([]byte("<<DDDDDDDD\n"), 0, 0, 0)
		if !sc.Scan(state, lex, validMarker) {
			t.Fatal("expected DDDDDDDD open")
		}
		n = sc.Serialize(state, buf)
		wantRotated := buildDockerfileBytes(true, false, " BBBB", "-CCCCCC", " DDDDDDDD")
		if !bytes.Equal(buf[:n], wantRotated) {
			t.Fatalf("dockerfile rotate mismatch:\ngot:  %x\nwant: %x", buf[:n], wantRotated)
		}

		// Steady-state deserialize + pop + push allocates nothing.
		sc.Deserialize(state, initial)
		aaSrc := []byte("AA\n")
		ddSrc := []byte("<<DD\n")
		raw.Reset(aaSrc, 0, 0, 0)
		if !sc.Scan(state, lex, validEnd) {
			t.Fatal("warmup close failed")
		}
		raw.Reset(ddSrc, 0, 0, 0)
		if !sc.Scan(state, lex, validMarker) {
			t.Fatal("warmup open failed")
		}
		allocs := testing.AllocsPerRun(100, func() {
			sc.Deserialize(state, initial)
			raw.Reset(aaSrc, 0, 0, 0)
			if !sc.Scan(state, lex, validEnd) {
				t.Fatal("close failed")
			}
			raw.Reset(ddSrc, 0, 0, 0)
			if !sc.Scan(state, lex, validMarker) {
				t.Fatal("open failed")
			}
		})
		if allocs != 0 {
			t.Fatalf("dockerfile steady-state cycle allocs = %.2f, want 0", allocs)
		}
	})

	t.Run("crystal_pop_rotate_no_aliasing_and_cycle", func(t *testing.T) {
		sc := crystalExternalScanner{}
		state := sc.Create()
		defer sc.Destroy(state)
		buf := make([]byte, 1024)

		initial := buildCrystalHeredocBytes("AAA", "BBBBB", "CCC")
		sc.Deserialize(state, initial)

		// Pop AAA via cryExactScan.
		st := state.(*cryScannerState)
		e := cryExactScan{st: st}
		e.popHeredoc()
		validStart := make([]bool, cryTokenCount)
		validStart[cryExactHeredocStart] = true
		openSrc := []byte("<<-DDDDDDD\n")
		lex := newPortParityLexer(openSrc, 0, 0, 0)
		raw := scanner.UnwrapHostLexer(lex)
		if !sc.Scan(state, lex, validStart) {
			t.Fatal("expected crystal heredoc start")
		}
		n := sc.Serialize(state, buf)
		// pushHeredoc inserts unstarted DDDDDDD before active (started=true) BBBBB,
		// yielding [DDDDDDD, BBBBB, CCC] with no aliasing.
		want := []byte{0, 0, 0, 3, 1, 0, 7, 'D', 'D', 'D', 'D', 'D', 'D', 'D', 1, 1, 5, 'B', 'B', 'B', 'B', 'B', 1, 0, 3, 'C', 'C', 'C'}
		if !bytes.Equal(buf[:n], want) {
			t.Fatalf("crystal rotate mismatch:\ngot:  %x\nwant: %x", buf[:n], want)
		}

		// Steady-state deserialize + pop + push allocates nothing.
		allocs := testing.AllocsPerRun(100, func() {
			sc.Deserialize(state, initial)
			e.popHeredoc()
			raw.Reset(openSrc, 0, 0, 0)
			if !sc.Scan(state, lex, validStart) {
				t.Fatal("crystal heredoc start failed")
			}
		})
		if allocs != 0 {
			t.Fatalf("crystal steady-state cycle allocs = %.2f, want 0", allocs)
		}
	})

	t.Run("php_stale_entries_and_heredoc_cycle", func(t *testing.T) {
		sc := phpExternalScanner{}
		state := sc.Create()
		defer sc.Destroy(state)
		buf := make([]byte, 1024)

		initial := buildPhpHeredocBytes("AAA", "BBBBB")
		sc.Deserialize(state, initial)

		validEnd := make([]bool, phpTokenCount)
		validEnd[phpTokHeredocEnd] = true
		validStart := make([]bool, phpTokenCount)
		validStart[phpTokHeredocStart] = true
		endSrc := []byte("BBBBB;")
		startSrc := []byte("CCCCCC\n")
		lex := newPortParityLexer(endSrc, 0, 0, 0)
		raw := scanner.UnwrapHostLexer(lex)

		// Warm up.
		if !sc.Scan(state, lex, validEnd) {
			t.Fatal("php heredoc end warmup failed")
		}
		raw.Reset(startSrc, 0, 0, 0)
		if !sc.Scan(state, lex, validStart) {
			t.Fatal("php heredoc start warmup failed")
		}
		n := sc.Serialize(state, buf)
		if !bytes.Contains(buf[:n], []byte{'C', 0, 0, 0}) || !bytes.Contains(buf[:n], []byte{'A', 0, 0, 0}) {
			t.Fatalf("php cycle corrupted heredoc stack: %x", buf[:n])
		}

		allocs := testing.AllocsPerRun(100, func() {
			sc.Deserialize(state, initial)
			raw.Reset(endSrc, 0, 0, 0)
			if !sc.Scan(state, lex, validEnd) {
				t.Fatal("php heredoc end failed")
			}
			raw.Reset(startSrc, 0, 0, 0)
			if !sc.Scan(state, lex, validStart) {
				t.Fatal("php heredoc start failed")
			}
		})
		if allocs != 0 {
			t.Fatalf("php steady-state cycle allocs = %.2f, want 0", allocs)
		}
	})

	t.Run("sql_tag_scan_reuse_and_failure_preserves_state", func(t *testing.T) {
		sc := sqlExternalScanner{}
		state := sc.Create()
		defer sc.Destroy(state)

		validStart := make([]bool, sqlTokDollarTagEnd+1)
		validStart[sqlTokDollarTagStart] = true
		validEnd := make([]bool, sqlTokDollarTagEnd+1)
		validEnd[sqlTokDollarTagEnd] = true
		startSrc := []byte("$body$")
		failSrc := []byte("$unclosed")
		lex := newPortParityLexer(startSrc, 0, 0, 0)
		raw := scanner.UnwrapHostLexer(lex)
		buf := make([]byte, 128)

		// Warm up.
		if !sc.Scan(state, lex, validStart) {
			t.Fatal("sql start warmup failed")
		}
		raw.Reset(startSrc, 0, 0, 0)
		if !sc.Scan(state, lex, validEnd) {
			t.Fatal("sql end warmup failed")
		}
		// Failed start scan must preserve previous tag.
		raw.Reset(failSrc, 0, 0, 0)
		if sc.Scan(state, lex, validStart) {
			t.Fatal("expected unclosed dollar tag scan to fail")
		}
		if got := string(state.(*sqlScannerState).tag); got != "$body$" {
			t.Fatalf("failed start scan mutated tag to %q, want $body$", got)
		}

		// >64B tag still succeeds for full parse.
		longTag := "$" + strings.Repeat("a", 80) + "$"
		raw.Reset([]byte(longTag), 0, 0, 0)
		if !sc.Scan(state, lex, validStart) {
			t.Fatal("long sql dollar tag failed")
		}
		if got := string(state.(*sqlScannerState).tag); got != longTag {
			t.Fatalf("long tag mismatch: got %q, want %q", got, longTag)
		}

		// Reset to short tag and verify zero-alloc steady-state cycle.
		sc.Deserialize(state, []byte{0})
		raw.Reset(startSrc, 0, 0, 0)
		if !sc.Scan(state, lex, validStart) {
			t.Fatal("sql start reset failed")
		}
		raw.Reset(startSrc, 0, 0, 0)
		if !sc.Scan(state, lex, validEnd) {
			t.Fatal("sql end reset failed")
		}
		allocs := testing.AllocsPerRun(100, func() {
			sc.Deserialize(state, []byte{0})
			raw.Reset(startSrc, 0, 0, 0)
			if !sc.Scan(state, lex, validStart) {
				t.Fatal("sql start failed")
			}
			_ = sc.Serialize(state, buf)
			raw.Reset(startSrc, 0, 0, 0)
			if !sc.Scan(state, lex, validEnd) {
				t.Fatal("sql end failed")
			}
		})
		if allocs != 0 {
			t.Fatalf("sql steady-state cycle allocs = %.2f, want 0", allocs)
		}
	})

	t.Run("templ_switch_element_scan_zero_alloc", func(t *testing.T) {
		sc := templExternalScanner{}
		state := sc.Create()
		defer sc.Destroy(state)

		validSwitch := make([]bool, templTokenCount)
		validSwitch[templTokSwitchElemText] = true
		src := []byte("hello world case 1:")
		lex := newPortParityLexer(src, 0, 0, 0)
		raw := scanner.UnwrapHostLexer(lex)

		if !sc.Scan(state, lex, validSwitch) {
			t.Fatal("templ switch element warmup failed")
		}
		allocs := testing.AllocsPerRun(100, func() {
			raw.Reset(src, 0, 0, 0)
			if !sc.Scan(state, lex, validSwitch) {
				t.Fatal("templ switch element scan failed")
			}
		})
		if allocs != 0 {
			t.Fatalf("templ switch element scan allocs = %.2f, want 0", allocs)
		}
	})
}

func BenchmarkScannerSerde(b *testing.B) {
	cases := []struct {
		name    string
		scanner gotreesitter.ExternalScanner
		fixture []byte
	}{
		{name: "tlaplus", scanner: tlaplusExternalScanner{}, fixture: serdeFixtureTlaplus()},
		{name: "ruby", scanner: rubyExternalScanner{}, fixture: serdeFixtureRuby()},
		{name: "hcl", scanner: hclExternalScanner{}, fixture: serdeFixtureHcl()},
		{name: "dockerfile", scanner: dockerfileExternalScanner{}, fixture: serdeFixtureDockerfile()},
		{name: "crystal", scanner: crystalExternalScanner{}, fixture: serdeFixtureCrystal()},
		{name: "php", scanner: phpExternalScanner{}, fixture: serdeFixturePhp()},
		{name: "sql", scanner: sqlExternalScanner{}, fixture: serdeFixtureSql()},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			state := tc.scanner.Create()
			defer tc.scanner.Destroy(state)
			buf := make([]byte, 1024)
			tc.scanner.Deserialize(state, tc.fixture)
			_ = tc.scanner.Serialize(state, buf)

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tc.scanner.Deserialize(state, tc.fixture)
				n := tc.scanner.Serialize(state, buf)
				if n == 0 {
					b.Fatal("Serialize returned 0")
				}
			}
		})
	}
}
