//go:build !grammar_subset

package grammarruntime

import (
	"encoding/binary"
	"encoding/hex"
	"reflect"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

// Reproducers for the differences between the first Haskell port and the pinned
// C scanner (tree-sitter-haskell 0975ef72fc3c47b530309ca93937d7d143523628,
// src/scanner.c), taken from a 200,000-call scandiff run. Each case names a
// scandiff difference kind. Two causes produced them all:
//   - the saved state used a private byte layout; C saves the Persist struct
//     image (src/scanner.c:3388-3393, :3417-3432);
//   - character classes came from Go's unicode package; C uses the bitmaps of
//     src/unicode.h (is_space_char at :2500 does not accept a tab, and a byte
//     that is not UTF-8 is lookahead -1, which is no symbol character).
type haskellCParityCase struct {
	name, srcHex string
	off          int
	mask         string
	stateHex     string
	found        bool
	symbol       gotreesitter.Symbol
	start, end   uint32
	frontier     uint32
	wantStateHex string
}

func hsDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestHaskellScannerCParityReproducers(t *testing.T) {
	cases := []haskellCParityCase{
		{"mask-column", "09ff", 1, "0001000000000000000000100000000000000000000000000", "01000000000000000000000000000000000000000000000008000000", false, 0, 0, 0, 6, ""},
		{"mask-end", "720a", 1, "0000000000000010000000000000000000000000000000000", "2300000000000000000000000000000000000000000000000000000007000000000000000700000000000000000000000d000000040000000e000000070000000000000007000000000000000700000000000000060000000000000007000000000000000100000021000000070000000000000000000000230000000700000000000000070000000000000007000000000000000600000000000000000000000d000000040000000e0000000200000010000000030000002000000002000000280000000700000000000000070000000000000006000000000000000000000004000000020000001500000007000000000000000700000000000000040000002500000007000000000000000700000000000000000000003000000000000000380000000700000000000000", true, 122, 1, 1, 2, "2200000000000000000000000000000000000000000000000000000007000000000000000700000000000000000000000d000000040000000e000000070000000000000007000000000000000700000000000000060000000000000007000000000000000100000021000000070000000000000000000000230000000700000000000000070000000000000007000000000000000600000000000000000000000d000000040000000e000000020000001000000003000000200000000200000028000000070000000000000007000000000000000600000000000000000000000400000002000000150000000700000000000000070000000000000004000000250000000700000000000000070000000000000000000000300000000000000038000000"},
		{"mask-found", "09", 1, "0000000000000000000000000000000010000000000000000", "01000000000000000000000000000000000000000000000008000000", false, 0, 0, 0, 2, ""},
		{"mask-lookahead", "7665", 1, "0000000000000000000100000000000000000000000000010", "01000000000000000000000000000000000000000000000000000000", false, 0, 0, 0, 3, ""},
		{"mask-point", "720a", 1, "0000000000000010000000000000000000000000000000000", "2300000000000000000000000000000000000000000000000000000007000000000000000700000000000000000000000d000000040000000e000000070000000000000007000000000000000700000000000000060000000000000007000000000000000100000021000000070000000000000000000000230000000700000000000000070000000000000007000000000000000600000000000000000000000d000000040000000e0000000200000010000000030000002000000002000000280000000700000000000000070000000000000006000000000000000000000004000000020000001500000007000000000000000700000000000000040000002500000007000000000000000700000000000000000000003000000000000000380000000700000000000000", true, 122, 1, 1, 2, "2200000000000000000000000000000000000000000000000000000007000000000000000700000000000000000000000d000000040000000e000000070000000000000007000000000000000700000000000000060000000000000007000000000000000100000021000000070000000000000000000000230000000700000000000000070000000000000007000000000000000600000000000000000000000d000000040000000e000000020000001000000003000000200000000200000028000000070000000000000007000000000000000600000000000000000000000400000002000000150000000700000000000000070000000000000004000000250000000700000000000000070000000000000000000000300000000000000038000000"},
		{"mask-start", "720a", 1, "0000000000000010000000000000000000000000000000000", "2300000000000000000000000000000000000000000000000000000007000000000000000700000000000000000000000d000000040000000e000000070000000000000007000000000000000700000000000000060000000000000007000000000000000100000021000000070000000000000000000000230000000700000000000000070000000000000007000000000000000600000000000000000000000d000000040000000e0000000200000010000000030000002000000002000000280000000700000000000000070000000000000006000000000000000000000004000000020000001500000007000000000000000700000000000000040000002500000007000000000000000700000000000000000000003000000000000000380000000700000000000000", true, 122, 1, 1, 2, "2200000000000000000000000000000000000000000000000000000007000000000000000700000000000000000000000d000000040000000e000000070000000000000007000000000000000700000000000000060000000000000007000000000000000100000021000000070000000000000000000000230000000700000000000000070000000000000007000000000000000600000000000000000000000d000000040000000e000000020000001000000003000000200000000200000028000000070000000000000007000000000000000600000000000000000000000400000002000000150000000700000000000000070000000000000004000000250000000700000000000000070000000000000000000000300000000000000038000000"},
		{"mask-state", "41", 1, "0001101111101010111110000101000000010011101101101", "01000000000000000000000000000000000000000000000000000000", true, 133, 1, 1, 2, "01000000000000000000000000000000000000000000000000000000"},
		{"mask-symbol", "0a28293d", 1, "0001111110101010101001110001010100110101100011010", "0e00000000000000000000000000000000000000000000000000000007000000000000000700000000000000000000000d000000040000000e000000070000000000000007000000000000000700000000000000060000000000000007000000000000000100000021000000070000000000000000000000230000000700000000000000", true, 122, 1, 1, 2, "0d00000000000000000000000000000000000000000000000000000007000000000000000700000000000000000000000d000000040000000e00000007000000000000000700000000000000070000000000000006000000000000000700000000000000010000002100000007000000000000000000000023000000"},
		{"midchar-found", "e280a8", 1, "0000000000000000000000000000100000000000000000000", "020000000000000000000000000000000000000000000000000000000700000000000000", false, 0, 0, 0, 6, ""},
		{"ordinary-column", "09ff", 1, "0000001010000000100011110000000000000000000000001", "01000000000000000000000000000000000000000000000008000000", false, 0, 0, 0, 6, ""},
		{"ordinary-end", "09ff", 0, "0100000001100000001011111010110010000010110000111", "", true, 110, 1, 1, 6, "01000000000000000000000000000000000000000000000008000000"},
		{"ordinary-found", "09ff", 1, "0100000001100001010111110000000000000100000000001", "01000000000000000000000000000000000000000000000008000000", false, 0, 0, 0, 6, ""},
		{"ordinary-lookahead", "ff", 0, "0100000001100000001011111010110010000010110000111", "", true, 110, 0, 0, 5, "01000000000000000000000000000000000000000000000000000000"},
		{"ordinary-point", "09ff", 0, "0100000001100000001011111010110010000010110000111", "", true, 110, 1, 1, 6, "01000000000000000000000000000000000000000000000008000000"},
		{"ordinary-start", "09ff", 0, "0100000001100000001011111010110010000010110000111", "", true, 110, 1, 1, 6, "01000000000000000000000000000000000000000000000008000000"},
		{"ordinary-state", "", 0, "0100000001100000001011111010110010000010110000111", "", true, 110, 0, 0, 1, "01000000000000000000000000000000000000000000000000000000"},
		{"ordinary-symbol", "ff", 0, "0100000001100000001011111010110010000010110000111", "", true, 110, 0, 0, 5, "01000000000000000000000000000000000000000000000000000000"},
	}
	sc := haskellExternalScanner{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := hsDecodeHex(t, tc.srcHex)
			payload := sc.Create().(*hsState)
			defer sc.Destroy(payload)
			sc.Deserialize(payload, hsDecodeHex(t, tc.stateHex))
			valid := make([]bool, len(tc.mask))
			for i := range valid {
				valid[i] = tc.mask[i] == '1'
			}
			row, col := uint32(0), uint32(0)
			for i := 0; i < tc.off; i++ {
				if src[i] == '\n' {
					row, col = row+1, 0
				} else {
					col++
				}
			}
			lexer := newPortParityLexer(src, tc.off, row, col)
			portInstallObserver(lexer)
			ok := sc.Scan(payload, lexer, valid)
			r := portObserve(lexer, ok)
			if r.ok != tc.found || r.frontier != tc.frontier || (tc.found && (!r.hasTok || r.sym != tc.symbol || r.start != tc.start || r.end != tc.end)) {
				t.Fatalf("got found=%v symbol=%d start=%d end=%d frontier=%d; want found=%v symbol=%d start=%d end=%d frontier=%d",
					r.ok, r.sym, r.start, r.end, r.frontier, tc.found, tc.symbol, tc.start, tc.end, tc.frontier)
			}
			if tc.found {
				buf := make([]byte, 4096)
				n := sc.Serialize(payload, buf)
				if got := hex.EncodeToString(buf[:n]); got != tc.wantStateHex {
					t.Fatalf("saved state %s; want %s", got, tc.wantStateHex)
				}
			}
		})
	}
}

// C src/scanner.c:3417-3432: the saved state is the Persist struct image: 20
// bytes of header, then 8 bytes per context, and nothing when it exceeds the
// 1,024-byte runtime buffer.
func TestHaskellScannerStateLayoutMatchesC(t *testing.T) {
	st := &hsState{
		newline:  hsNewline{state: hsNProcess, end: 8, indent: 7, eof: true, skipSemi: true},
		contexts: []hsContext{{sort: 1, indent: 3}, {sort: 9, indent: 0}},
	}
	buf := make([]byte, 4096)
	n := hsSerialize(st, buf)
	const want = "02000000" + "02000000" + "08000000" + "07000000" + "01000100" + "01000000" + "03000000" + "09000000" + "00000000"
	if got := hex.EncodeToString(buf[:n]); got != want {
		t.Fatalf("serialize = %s; want %s", got, want)
	}
	var back hsState
	hsDeserialize(&back, buf[:n])
	if back.newline != st.newline || len(back.contexts) != 2 || back.contexts[0] != st.contexts[0] || back.contexts[1] != st.contexts[1] {
		t.Fatalf("round trip = %+v", back)
	}
	sc := haskellExternalScanner{}
	big := &hsState{contexts: make([]hsContext, 126)} // 20 + 126*8 = 1028 > 1024
	if n := sc.Serialize(big, buf); n != 0 || !big.CheckpointIncomplete() {
		t.Fatalf("oversized checkpoint: length=%d incomplete=%v, want 0 and true", n, big.CheckpointIncomplete())
	}
	ok := &hsState{contexts: make([]hsContext, 125)} // exactly 1,020 bytes
	if n := sc.Serialize(ok, buf); n != 1020 || ok.CheckpointIncomplete() {
		t.Fatalf("125-context checkpoint: length=%d incomplete=%v, want 1020 and false", n, ok.CheckpointIncomplete())
	}
	// An empty saved state is the start of a file (C :3437-3441).
	hsDeserialize(&back, nil)
	if back.newline.state != hsNResume || len(back.contexts) != 0 {
		t.Fatalf("empty state = %+v", back)
	}
	// A count that the buffer cannot hold fails closed instead of reading past it.
	hsDeserialize(&back, hsDecodeHex(t, "ffffffff0000000000000000000000000000000000"))
	if back.newline.state != hsNResume || len(back.contexts) != 0 {
		t.Fatalf("forged count = %+v", back)
	}
}

// Empty input and input without a final newline end each scan quickly, with a
// timeout (AGENTS.md section 11, item 2).
func TestHaskellScannerEmptyAndUnterminatedInput(t *testing.T) {
	sc := haskellExternalScanner{}
	all := make([]bool, hsTokenCount)
	for i := range all {
		all[i] = true
	}
	all[hsFAIL] = false
	for _, src := range []string{"", "x", "main = 1", "module M where\nf = 1", "{-", "{- c", "--", "\"abc", "'a", "#if", "\xff", "\x00"} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			payload := sc.Create()
			defer sc.Destroy(payload)
			for off := 0; off <= len(src); off++ {
				lexer := newPortParityLexer([]byte(src), off, 0, uint32(off))
				portInstallObserver(lexer)
				sc.Scan(payload, lexer, all)
				sc.Deserialize(payload, nil)
			}
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("scan of %q did not finish", src)
		}
	}
}

func hsMakeSerialized(n int) []byte {
	st := &hsState{
		newline:  hsNewline{state: hsNProcess, end: 8, indent: 7, eof: true, noSemi: false, skipSemi: true, unsafe: false},
		contexts: make([]hsContext, n),
	}
	for i := range st.contexts {
		st.contexts[i] = hsContext{sort: uint8(i%7 + 1), indent: uint32(i * 2)}
	}
	buf := make([]byte, hsSerializationBufferSize)
	sz := hsSerialize(st, buf)
	out := make([]byte, sz)
	copy(out, buf[:sz])
	return out
}

func hsDeserializeReference(state *hsState, buf []byte) {
	if len(buf) == 0 || len(buf) > hsSerializationBufferSize {
		state.contexts = state.contexts[:0]
		state.newline = hsNewline{state: hsNResume}
		return
	}
	var padded [hsSerializationBufferSize]byte
	copy(padded[:], buf)
	n := binary.LittleEndian.Uint32(padded[0:])
	if n > hsMaxCContexts {
		state.contexts = state.contexts[:0]
		state.newline = hsNewline{state: hsNResume}
		return
	}
	buf = padded[:]
	state.newline.state = uint8(binary.LittleEndian.Uint32(buf[4:]))
	state.newline.end = int(binary.LittleEndian.Uint32(buf[8:]))
	state.newline.indent = binary.LittleEndian.Uint32(buf[12:])
	state.newline.eof = buf[16] != 0
	state.newline.noSemi = buf[17] != 0
	state.newline.skipSemi = buf[18] != 0
	state.newline.unsafe = buf[19] != 0
	if cap(state.contexts) < int(n) {
		state.contexts = make([]hsContext, n)
	} else {
		state.contexts = state.contexts[:n]
	}
	i := hsSerializeHeaderSize
	for j := range state.contexts {
		state.contexts[j].sort = uint8(binary.LittleEndian.Uint32(buf[i:]))
		state.contexts[j].indent = binary.LittleEndian.Uint32(buf[i+4:])
		i += hsSerializeContextSize
	}
}

func TestHaskellDeserializeFastPathAndEdges(t *testing.T) {
	// Full serialized round-trips with zero allocations when capacity suffices.
	for _, n := range []int{0, 1, 8, hsMaxCContexts} {
		data := hsMakeSerialized(n)
		got := hsState{contexts: make([]hsContext, 0, n)}
		want := hsState{contexts: make([]hsContext, 0, n)}
		hsDeserialize(&got, data)
		hsDeserializeReference(&want, data)
		if got.newline != want.newline || !reflect.DeepEqual(got.contexts, want.contexts) {
			t.Fatalf("n=%d mismatch: got=%+v want=%+v", n, got, want)
		}
		if allocs := testing.AllocsPerRun(100, func() { hsDeserialize(&got, data) }); allocs != 0 {
			t.Fatalf("n=%d allocs = %v, want 0", n, allocs)
		}
	}

	// Short/truncated buffers must match zero-padded 1024-byte deserialization.
	shortCases := []struct {
		name string
		buf  []byte
	}{
		{"len-1", []byte{0x02}},
		{"len-4", []byte{0x02, 0x00, 0x00, 0x00}},
		{"len-19", []byte{0x02, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x05, 0x00, 0x00, 0x00, 0x03, 0x00, 0x00, 0x00, 0x01, 0x00, 0x01}},
		{"len-20-n2", func() []byte {
			b := make([]byte, hsSerializeHeaderSize)
			binary.LittleEndian.PutUint32(b[0:], 2)
			binary.LittleEndian.PutUint32(b[4:], hsNProcess)
			binary.LittleEndian.PutUint32(b[8:], 9)
			binary.LittleEndian.PutUint32(b[12:], 4)
			b[16], b[17], b[18], b[19] = 1, 0, 1, 1
			return b
		}()},
		{"len-23-n2", func() []byte {
			b := make([]byte, 23)
			binary.LittleEndian.PutUint32(b[0:], 2)
			binary.LittleEndian.PutUint32(b[4:], hsNProcess)
			b[20] = 0x03
			return b
		}()},
	}
	for _, tc := range shortCases {
		var got, want hsState
		hsDeserialize(&got, tc.buf)
		hsDeserializeReference(&want, tc.buf)
		if got.newline != want.newline || !reflect.DeepEqual(got.contexts, want.contexts) {
			t.Fatalf("%s mismatch: got=%+v want=%+v", tc.name, got, want)
		}
	}

	// Empty, oversized, and overflowing context count reset to hsNResume with 0 contexts.
	resetCases := []struct {
		name string
		buf  []byte
	}{
		{"empty", nil},
		{"len-0", []byte{}},
		{"oversized-1025", make([]byte, hsSerializationBufferSize+1)},
		{"count-overflow", func() []byte {
			b := make([]byte, hsSerializeHeaderSize)
			binary.LittleEndian.PutUint32(b[0:], hsMaxCContexts+1)
			return b
		}()},
	}
	for _, tc := range resetCases {
		st := hsState{
			newline:  hsNewline{state: hsNProcess, indent: 7, skipSemi: true},
			contexts: []hsContext{{sort: 1, indent: 2}},
		}
		hsDeserialize(&st, tc.buf)
		if st.newline != (hsNewline{state: hsNResume}) || len(st.contexts) != 0 {
			t.Fatalf("%s reset = %+v, want hsNResume with 0 contexts", tc.name, st)
		}
	}
}

func BenchmarkHaskellDeserialize(b *testing.B) {
	for _, tc := range []struct {
		name string
		n    int
	}{
		{"ctx-0", 0},
		{"ctx-1", 1},
		{"ctx-8", 8},
		{"ctx-125", hsMaxCContexts},
	} {
		data := hsMakeSerialized(tc.n)
		b.Run(tc.name, func(b *testing.B) {
			st := hsState{contexts: make([]hsContext, 0, tc.n)}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				hsDeserialize(&st, data)
			}
		})
	}
}
