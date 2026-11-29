package grammarruntime

import (
	"strings"
	"testing"
)

// The scanner keeps one value, the hash count of the raw string it is in
// (C/scanner.c:275-277), and its checkpoint is that value in four bytes,
// most significant first (C/scanner.c:299-307).
func TestSwiftExternalScannerCheckpointRoundTrip(t *testing.T) {
	scanner := SwiftExternalScanner{}
	if !scanner.UsesExternalScannerCheckpoints() {
		t.Fatal("Swift scanner does not advertise complete checkpoints")
	}

	for _, count := range []uint32{0, 1, 17, 127, 200, 0x00808080, 0xffffffff} {
		original := &swtScannerState{ongoingRawStrHashCount: count}
		buf := make([]byte, 1024)
		if got := scanner.Serialize(original, buf); got != 4 {
			t.Fatalf("count %d: serialized checkpoint bytes = %d, want 4 (also for count 0: a zero length means no checkpoint)", count, got)
		}
		want := []byte{byte(count >> 24), byte(count >> 16), byte(count >> 8), byte(count)}
		if string(buf[:4]) != string(want) {
			t.Fatalf("count %d: checkpoint = %v, want %v", count, buf[:4], want)
		}
		restored := &swtScannerState{ongoingRawStrHashCount: 99}
		scanner.Deserialize(restored, buf[:4])
		if *restored != *original {
			t.Fatalf("count %d: restored scanner state = %+v, want %+v", count, *restored, *original)
		}
	}
}

func TestSwiftExternalScannerRestoreRawStringContinuation(t *testing.T) {
	scanner := SwiftExternalScanner{}
	hashes := strings.Repeat("#", 200)
	var valid [swtTokenCount]bool
	valid[swtTokRawStrPart], valid[swtTokRawStrEndPart] = true, true
	original := scanner.Create()
	open := hashes + `"before\` + hashes + "(name)"
	portWantScan(t, "raw string starts interpolation", portScan(scanner, original, open, valid[:]),
		true, swtDefaultSymTable[swtTokRawStrPart], uint32(len(hashes)+len(`"before`)))

	var checkpoint [4]byte
	n := scanner.Serialize(original, checkpoint[:])
	if n != len(checkpoint) {
		t.Fatalf("checkpoint length = %d, want %d", n, len(checkpoint))
	}
	restored := scanner.Create()
	scanner.Deserialize(restored, checkpoint[:n])
	close := `after"` + hashes
	valid[swtTokRawStrContinuingIndicator] = true
	portWantScan(t, "restored raw string closes", portScan(scanner, restored, close, valid[:]),
		true, swtDefaultSymTable[swtTokRawStrEndPart], uint32(len(close)))
}

// C reads the bytes of a saved state as signed `char` (C/scanner.c:316-321 on
// x86-64): a byte of 0x80 or more sets every bit above its own position, so a
// count of 200 comes back as 0xffffffc8. The port keeps that.
func TestSwiftExternalScannerDeserializeSignedBytes(t *testing.T) {
	scanner := SwiftExternalScanner{}
	for _, tc := range []struct {
		payload []byte
		want    uint32
	}{
		{[]byte{0, 0, 0, 200}, 0xffffffc8},
		{[]byte{0, 0, 0x80, 1}, 0xffff8001},
		{[]byte{0, 0x80, 0, 1}, 0xff800001},
		{[]byte{0xf9, 0x04, 0x6e, 0xfa}, 0xfffffffa},
		{[]byte{0x80, 0, 0, 0}, 0x80000000},
	} {
		state := &swtScannerState{}
		state.SetCFaithful(true)
		scanner.Deserialize(state, tc.payload)
		if state.ongoingRawStrHashCount != tc.want {
			t.Fatalf("payload %x gave %#x, want %#x", tc.payload, state.ongoingRawStrHashCount, tc.want)
		}
	}
}

// A payload under four bytes leaves the state as it is (C/scanner.c:314-316),
// and a longer one is read for its first four bytes.
func TestSwiftExternalScannerDeserializeShortPayload(t *testing.T) {
	scanner := SwiftExternalScanner{}
	state := &swtScannerState{ongoingRawStrHashCount: 7}
	state.SetCFaithful(true)
	for _, short := range [][]byte{nil, {}, {1}, {0, 0, 9}} {
		scanner.Deserialize(state, short)
		if state.ongoingRawStrHashCount != 7 {
			t.Fatalf("payload %v changed the state to %d", short, state.ongoingRawStrHashCount)
		}
	}
	scanner.Deserialize(state, []byte{0, 0, 0, 3, 0xff, 0xff})
	if state.ongoingRawStrHashCount != 3 {
		t.Fatalf("a payload of six bytes gave %d, want 3", state.ongoingRawStrHashCount)
	}
	if got := scanner.Serialize(state, make([]byte, 3)); got != 0 {
		t.Fatalf("a buffer of three bytes took %d bytes", got)
	}
	state.SetCFaithful(false)
	scanner.Deserialize(state, nil)
	if state.ongoingRawStrHashCount != 0 {
		t.Fatalf("empty public snapshot gave count %d, want 0", state.ongoingRawStrHashCount)
	}
}
