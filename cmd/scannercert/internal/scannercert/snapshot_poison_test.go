package scannercert

import (
	"bytes"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

// claimingScanner claims four serialized bytes but writes only the first.
type claimingScanner struct{}

func (claimingScanner) Create() any             { return nil }
func (claimingScanner) Destroy(any)             {}
func (claimingScanner) Deserialize(any, []byte) {}
func (claimingScanner) Scan(any, *gts.ExternalLexer, []bool) bool {
	return false
}
func (claimingScanner) Serialize(_ any, buf []byte) int {
	buf[0] = 0x2A
	return 4
}

// exactScanner writes every byte it claims.
type exactScanner struct{}

func (exactScanner) Create() any             { return nil }
func (exactScanner) Destroy(any)             {}
func (exactScanner) Deserialize(any, []byte) {}
func (exactScanner) Scan(any, *gts.ExternalLexer, []bool) bool {
	return false
}
func (exactScanner) Serialize(_ any, buf []byte) int {
	copy(buf, []byte{1, 2, 3, 4})
	return 4
}

func TestSnapshotClaimedButUnwrittenBytesAreUnstable_Scenario(t *testing.T) {
	_, unstable, overflow := snapshot(claimingScanner{}, nil, make([]byte, 16), make([]byte, 16))
	if !unstable {
		t.Fatal("snapshot = stable, want claimed-but-unwritten bytes reported unstable")
	}
	if overflow {
		t.Fatal("snapshot overflow = true, want false")
	}

	state, unstable, overflow := snapshot(exactScanner{}, nil, make([]byte, 16), make([]byte, 16))
	if unstable || overflow {
		t.Fatalf("exact scanner snapshot unstable=%v overflow=%v, want stable", unstable, overflow)
	}
	if !bytes.Equal(state, []byte{1, 2, 3, 4}) {
		t.Fatalf("state = %v, want [1 2 3 4]", state)
	}
}

func TestCountStoppedEarlyMismatches_Scenario(t *testing.T) {
	want := []parsed{{stoppedEarly: false}, {stoppedEarly: true}, {stoppedEarly: false}}
	got := []parsed{{stoppedEarly: true}, {stoppedEarly: true}, {stoppedEarly: false}}
	if n := countStoppedEarlyMismatches(want, got); n != 1 {
		t.Fatalf("countStoppedEarlyMismatches = %d, want 1 (only the recorded pass stopped early on source 0)", n)
	}
	if n := countStoppedEarlyMismatches(want, want); n != 0 {
		t.Fatalf("countStoppedEarlyMismatches(want, want) = %d, want 0", n)
	}
}
