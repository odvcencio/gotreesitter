//go:build !grammar_subset

package grammarruntime

import (
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// C references are src/scanner.c and src/tag.h of the pinned tree-sitter-angular commit.

func angularValidMask(toks ...int) []bool {
	v := make([]bool, angularTokenCount)
	for _, t := range toks {
		v[t] = true
	}
	return v
}

func angularSymOf(tok int) gotreesitter.Symbol { return angularDefaultSymTable[tok] }

func angularWithTimeout(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("scan did not finish within 10s")
	}
}

// TestAngularScannerIsRegisteredAndBindsThroughTheCore pins the scanmode registration.
func TestAngularScannerIsRegisteredAndBindsThroughTheCore(t *testing.T) {
	checkRegisteredScanner(t, "angular", AngularExternalScanner{}, true, func(payload any) bool { return payload.(*angularState).On() })
}

// TestAngularCustomTag128AndInterpolationFollowC verifies C/src/tag.h:134-139
// (INTERPOLATION=126, CUSTOM=128, END_=129) and C/src/scanner.c:32-119 unsigned-byte wire format.
func TestAngularCustomTag128AndInterpolationFollowC(t *testing.T) {
	sc := AngularExternalScanner{}
	st := cFaithfulPayload(sc)

	portWantScan(t, "custom tag", portScan(sc, st, "app-card>", angularValidMask(angularTokStartTagName)), true, angularSymOf(angularTokStartTagName), 8)
	portWantScan(t, "interpolation open", portScan(sc, st, "{{", angularValidMask(angularTokInterpolationStart)), true, angularSymOf(angularTokInterpolationStart), 2)

	buf := make([]byte, 64)
	n := sc.Serialize(st, buf)
	want := append([]byte{2, 0, 2, 0, byte(angularExactCustom), 8}, []byte("APP-CARD")...)
	want = append(want, byte(angularExactInterpolation))
	if string(buf[:n]) != string(want) {
		t.Fatalf("state %v, want %v", buf[:n], want)
	}

	back := cFaithfulPayload(sc)
	sc.Deserialize(back, buf[:n])
	portWantScan(t, "interpolation close", portScan(sc, back, "}}", angularValidMask(angularTokInterpolationEnd)), true, angularSymOf(angularTokInterpolationEnd), 2)
	portWantScan(t, "custom close", portScan(sc, back, "app-card>", angularValidMask(angularTokEndTagName)), true, angularSymOf(angularTokEndTagName), 8)
}

// TestAngularSelfClosingAndEmptyQuotedStringFollowC covers C/src/scanner.c:299-310 and :393-404.
func TestAngularSelfClosingAndEmptyQuotedStringFollowC(t *testing.T) {
	sc := AngularExternalScanner{}
	portWantScan(t, "empty stack self-close", portScanAt(sc, cFaithfulPayload(sc), "T/>", 1, angularValidMask(angularTokSelfClosingTagDelim)), true, angularSymOf(angularTokStartTagName), 3)
	portWantScan(t, "empty quoted string", portScan(sc, cFaithfulPayload(sc), `""`, angularValidMask(angularTokEmptyQuotedString)), true, angularSymOf(angularTokEmptyQuotedString), 2)
	portWantScan(t, "control flow start", portScan(sc, cFaithfulPayload(sc), "@if", angularValidMask(angularTokControlFlowStart)), true, angularSymOf(angularTokControlFlowStart), 1)
}

// TestAngularSerializeLimitFollowC verifies C/src/scanner.c:32-119 truncation at 1024 bytes
// and CheckpointIncomplete reporting.
func TestAngularSerializeLimitFollowC(t *testing.T) {
	sc := AngularExternalScanner{}
	st := sc.Create().(*angularState)
	st.SetCFaithful(true)
	for i := 0; i < 5; i++ {
		st.exactTags = append(st.exactTags, angularExactTag{typ: angularExactCustom, name: bytesRepeat('A', 255)})
	}
	buf := make([]byte, 4096)
	n := sc.Serialize(st, buf)
	if n != 775 || buf[0] != 3 || buf[2] != 5 {
		t.Fatalf("state length %d written %d held %d, want 775, 3, 5", n, buf[0], buf[2])
	}
	if !st.CheckpointIncomplete() {
		t.Fatal("truncated tag stack reported complete checkpoint")
	}
	back := sc.Create().(*angularState)
	back.SetCFaithful(true)
	sc.Deserialize(back, buf[:n])
	if len(back.exactTags) != 5 || back.exactTags[3].typ != angularExactEnd {
		t.Fatalf("deserialized %d tags, want 5 with END_ (129) padding", len(back.exactTags))
	}
}

// TestAngularEmptyInputAndNoFinalNewlineTerminate exercises empty and unterminated inputs under a timeout.
func TestAngularEmptyInputAndNoFinalNewlineTerminate(t *testing.T) {
	sc := AngularExternalScanner{}
	angularWithTimeout(t, func() {
		inputs := []string{"", "<", "</", "<!", "<!--", "<!-- x", "<div", "{{", "}}", "@", `"`, `""`, "a"}
		for _, src := range inputs {
			for mask := 0; mask < 1<<angularTokenCount; mask += 53 {
				valid := make([]bool, angularTokenCount)
				for i := range valid {
					valid[i] = mask&(1<<i) != 0
				}
				portScan(sc, cFaithfulPayload(sc), src, valid)
			}
		}
	})
}
