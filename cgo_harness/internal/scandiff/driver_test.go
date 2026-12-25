//go:build cgo

package scandiff

// Tests of the driver's own admission and crash-guard contracts, against the
// fake C scanner in fake_scanner_testhelper.go. No real grammar is loaded; the
// vendored runtime objects come from the blank coracle import.
//
// TestScannerGuardsRestoreProcessHandlers runs its body in a subprocess: it
// replaces a signal disposition (a process-wide property) and raises signals
// on purpose, so neither may happen in the test binary itself.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	// Link in the vendored runtime objects (ts_lexer_*) this package calls.
	_ "github.com/tree-sitter/go-tree-sitter" // the vendored runtime (module replaced by ./internal/coracle)
)

func sdTestNewDriver(t *testing.T) *Driver {
	t.Helper()
	d, err := New(fakeLanguageForTest(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

// sdTestCall runs one Call under a bounded timeout: a hang is a test failure,
// never a stuck test binary.
func sdTestCall(t *testing.T, d *Driver, mask []bool, state []byte) Record {
	t.Helper()
	done := make(chan Record, 1)
	go func() { done <- d.Call(0, 0, 0, mask, state) }()
	select {
	case r := <-done:
		return r
	case <-time.After(20 * time.Second):
		t.Fatal("driver Call hung past the test timeout")
		return Record{}
	}
}

func sdTestMask() []bool { return []bool{true, true} }

// TestDriverGivesARowOfTheTable: the runtime passes a pointer into the table
// of valid tokens, so a scanner that reads one entry too many sees the next
// row. Behind a mask that is no row there are zeros.
func TestDriverGivesARowOfTheTable(t *testing.T) {
	d := sdTestNewDriver(t)
	if n := d.RowCount(); n != 3 {
		t.Fatalf("RowCount = %d, want 3", n)
	}
	d.SetSource([]byte("abcdef"))
	fakeSetModeForTest(4, 0)
	defer fakeSetModeForTest(0, 0)
	if r := sdTestCall(t, d, []bool{true, true}, nil); !r.Found {
		t.Error("the entry behind row 1 is not set, want the first entry of row 2")
	}
	if r := sdTestCall(t, d, []bool{false, true}, nil); r.Found {
		t.Error("the entry behind a mask that is no row is set, want zero")
	}
}

// TestDriverRejectsOversizedState: a state longer than the serialization
// contract (C/parser.h:14, 1,024 bytes; C/parser.c:409) must be rejected
// before the scanner is invoked at all, and must not look like a scanner
// crash. Boundary lengths (0 and 1,024) are admitted unchanged, including
// intentionally damaged states of at most 1,024 bytes.
func TestDriverRejectsOversizedState(t *testing.T) {
	if MaxStateLen != 1024 {
		t.Fatalf("MaxStateLen = %d, want the C contract value 1024 (C/parser.h:14)", MaxStateLen)
	}
	for n, ok := range map[int]bool{0: true, 1024: true, 1025: false, 2049: false, -1: false} {
		if err := ValidateStateLen(n); (err == nil) != ok {
			t.Fatalf("ValidateStateLen(%d) err=%v, want admitted=%v", n, err, ok)
		}
	}

	d := sdTestNewDriver(t)
	d.SetSource([]byte("abcdef"))
	mask := sdTestMask()

	for _, n := range []int{0, 1024} {
		d.Reset()
		fakeResetCountersForTest()
		fakeSetModeForTest(0, 0)
		rec := sdTestCall(t, d, mask, bytes.Repeat([]byte{0x61}, n))
		if rec.Crash != 0 || !rec.Found || rec.InvalidInput != "" || rec.GuardFailed {
			t.Fatalf("state length %d: crash=%d found=%v invalid=%q guardFailed=%v, want an admitted call",
				n, rec.Crash, rec.Found, rec.InvalidInput, rec.GuardFailed)
		}
		c := fakeGetCountsForTest()
		if c.Deser != 1 || c.DeserLen != n {
			t.Fatalf("state length %d: deserialize calls=%d len=%d, want 1 call with the admitted length unchanged",
				n, c.Deser, c.DeserLen)
		}
		if n == 0 && c.DeserNull == 0 {
			t.Fatal("an empty state must reach deserialize as data=NULL, length=0 (C/parser.c:433-438)")
		}
	}

	for _, n := range []int{1025, 2048, 2049} {
		d.Reset()
		fakeResetCountersForTest()
		rec := sdTestCall(t, d, mask, bytes.Repeat([]byte{0x61}, n))
		if rec.Crash != 0 {
			t.Fatalf("state length %d: crash=%d, want invalid input reported separately from a crash", n, rec.Crash)
		}
		if rec.InvalidInput == "" || rec.GuardFailed {
			t.Fatalf("state length %d: invalid=%q guardFailed=%v, want the rejection reported as invalid input", n, rec.InvalidInput, rec.GuardFailed)
		}
		if rec.Found {
			t.Fatalf("state length %d: the oversized state was admitted and scanned", n)
		}
		c := fakeGetCountsForTest()
		if c.Create != 0 || c.Deser != 0 || c.Scan != 0 {
			t.Fatalf("state length %d: the fake scanner observed create=%d deserialize=%d scan=%d calls, want none",
				n, c.Create, c.Deser, c.Scan)
		}
	}
}

// sdTestSignals names the signals the driver guards (driver.go:
// sd_signals), built from this platform's syscall constants so the
// restore check inspects the same signals on every platform (on darwin
// SIGBUS is 10, not Linux's 7).
var sdTestSignals = []struct {
	sig  int
	name string
}{
	{int(syscall.SIGSEGV), "SIGSEGV"},
	{int(syscall.SIGBUS), "SIGBUS"},
	{int(syscall.SIGABRT), "SIGABRT"},
	{int(syscall.SIGFPE), "SIGFPE"},
	{int(syscall.SIGILL), "SIGILL"},
	{int(syscall.SIGTRAP), "SIGTRAP"},
}

// TestScannerSignalTableMatchesDriverSignals: the test signal table must
// name exactly the signals the driver guards (its C sd_signals array), in
// order, on this platform. A hardcoded table from another platform (for
// example Linux SIGBUS=7 on darwin, where SIGBUS is 10) fails here.
func TestScannerSignalTableMatchesDriverSignals(t *testing.T) {
	want := driverSignalCountForTest()
	if len(sdTestSignals) != want {
		t.Fatalf("sdTestSignals has %d entries, driver sd_signals has %d", len(sdTestSignals), want)
	}
	for i, s := range sdTestSignals {
		if got := driverSignalAtForTest(i); got != s.sig {
			t.Fatalf("sdTestSignals[%d] %s = %d, driver sd_signals[%d] = %d", i, s.name, s.sig, i, got)
		}
	}
}

// TestScannerGuardsRestoreProcessHandlers runs in a subprocess (see the file
// comment). Two drivers are released at the same instant; the fake scanner
// waits for a partner to enter beside it, so any overlap is observed. After
// successful calls and after a controlled crash recovery, every guarded
// signal's disposition must be the one in effect before the calls.
func TestScannerGuardsRestoreProcessHandlers(t *testing.T) {
	if os.Getenv("SCANDIFF_GUARD_CHILD") == "1" {
		sdTestGuardChild(t)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0],
		"-test.run=^TestScannerGuardsRestoreProcessHandlers$", "-test.v", "-test.timeout=90s")
	cmd.Env = append(os.Environ(), "SCANDIFF_GUARD_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("guard child failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "GUARD_CHILD_OK") {
		t.Fatalf("guard child did not report success:\n%s", out)
	}
}

func sdTestGuardChild(t *testing.T) {
	// Establish a known, non-default original disposition for SIGSEGV: the
	// guard must preserve it, not replace it permanently with the default.
	fakeInstallDummyForTest(int(syscall.SIGSEGV))
	if got, want := fakeHandlerAddrForTest(int(syscall.SIGSEGV)), fakeDummyAddrForTest(); got != want {
		t.Fatalf("setup: SIGSEGV disposition %x, want the dummy handler %x", got, want)
	}
	baseline := map[int]uintptr{}
	for _, s := range sdTestSignals {
		baseline[s.sig] = fakeHandlerAddrForTest(s.sig)
	}
	checkRestored := func(when string) {
		for _, s := range sdTestSignals {
			if got := fakeHandlerAddrForTest(s.sig); got != baseline[s.sig] {
				t.Fatalf("%s: %s disposition is %x, want the original %x", when, s.name, got, baseline[s.sig])
			}
		}
	}

	d1 := sdTestNewDriver(t)
	d2 := sdTestNewDriver(t)
	d1.SetSource([]byte("abcdef"))
	d2.SetSource([]byte("abcdef"))
	mask := sdTestMask()

	// Overlapping entry attempt: both goroutines are released together and
	// the fake scanner lingers waiting for a partner inside scan.
	fakeResetCountersForTest()
	fakeSetModeForTest(3, 150)
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([][]Record, 2)
	for i, d := range []*Driver{d1, d2} {
		wg.Add(1)
		go func(slot int, drv *Driver) {
			defer wg.Done()
			<-start
			for k := 0; k < 3; k++ {
				results[slot] = append(results[slot], drv.Call(0, 0, 0, mask, nil))
			}
		}(i, d)
	}
	close(start)
	wg.Wait()
	c := fakeGetCountsForTest()
	if c.MaxActive > 1 {
		t.Fatalf("overlapping guarded calls: %d scanners inside scan at once, want at most 1", c.MaxActive)
	}
	if c.HandlerSeen == 0 {
		t.Fatal("the fake scanner never observed the guard handler installed during scan")
	}
	for slot, rs := range results {
		if len(rs) != 3 {
			t.Fatalf("driver %d: %d results, want 3", slot, len(rs))
		}
		for _, r := range rs {
			if r.Crash != 0 || !r.Found {
				t.Fatalf("driver %d: crash=%d found=%v, want a successful call", slot, r.Crash, r.Found)
			}
		}
	}
	checkRestored("after concurrent successful calls")

	// Controlled recovery: a crash inside scan comes back as a crash record,
	// and the original dispositions are restored afterwards too.
	fakeSetModeForTest(1, 0)
	d1.Reset()
	fakeResetCountersForTest()
	rec := d1.Call(0, 0, 0, mask, nil)
	if rec.Crash != int(syscall.SIGSEGV) || rec.CrashPhase != 3 {
		t.Fatalf("controlled crash: crash=%d phase=%d, want signal %d in scan (phase 3)", rec.Crash, rec.CrashPhase, int(syscall.SIGSEGV))
	}
	checkRestored("after controlled crash recovery")

	// Subsequent calls on both drivers succeed, including a boundary-length
	// (damaged) state.
	fakeResetCountersForTest()
	fakeSetModeForTest(0, 0)
	for i, d := range []*Driver{d1, d2} {
		rec := d.Call(0, 0, 0, mask, bytes.Repeat([]byte{0x62}, 1024))
		if rec.Crash != 0 || !rec.Found {
			t.Fatalf("driver %d after recovery: crash=%d found=%v, want a successful call", i, rec.Crash, rec.Found)
		}
	}
	checkRestored("after post-recovery calls")
	fmt.Println("GUARD_CHILD_OK")
}
