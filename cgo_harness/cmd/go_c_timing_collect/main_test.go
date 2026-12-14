package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func testScheduledPosition() scheduledPosition {
	return scheduledPosition{
		BoardID: "board-1", Mode: "production_go_c",
		Window: 7, Cycle: 2, Attempt: 1, Position: 4,
		Label: "Go", Implementation: "go",
		InvocationID: "inv-0007-4",
	}
}

func testReceiptParams(position scheduledPosition) executionReceiptParams {
	return executionReceiptParams{
		Position:          position,
		Argv:              []string{"oracle", "--bench", "--lane", "public_validated", "--fixture", "rewrite", "--source-fd", "6"},
		ArtifactOpened:    descriptorReceipt{FD: 3, OpenFlags: openFlags},
		Frame:             []byte("schema=sample\n"),
		ExitCode:          0,
		EnvironmentSHA256: strings.Repeat("a", 64),
		ExecutionStartNS:  100,
		ExecutionFinishNS: 200,
	}
}

func TestCollectorReceiptBindsPosition(t *testing.T) {
	position := testScheduledPosition()
	receipt, err := buildExecutionReceipt(testReceiptParams(position))
	if err != nil {
		t.Fatalf("buildExecutionReceipt: %v", err)
	}
	if receipt.Schema != "gts-collector-position/v4" {
		t.Fatalf("receipt schema = %q, want gts-collector-position/v4", receipt.Schema)
	}
	if receipt.BoardID != position.BoardID || receipt.Mode != position.Mode ||
		receipt.Window != position.Window || receipt.Cycle != position.Cycle ||
		receipt.Attempt != position.Attempt || receipt.Position != position.Position ||
		receipt.Label != position.Label || receipt.Implementation != position.Implementation ||
		receipt.InvocationID != position.InvocationID {
		t.Fatalf("receipt does not bind scheduled position: %+v", receipt)
	}
	if receipt.ExecutionStartMonotonicNS != 100 || receipt.ExecutionEndMonotonicNS != 200 {
		t.Fatalf("receipt execution interval = %d/%d, want 100/200",
			receipt.ExecutionStartMonotonicNS, receipt.ExecutionEndMonotonicNS)
	}
	encoded, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`"board_id":"board-1"`, `"invocation_id":"inv-0007-4"`, `"window":7`, `"position":4`} {
		if !strings.Contains(string(encoded), fragment) {
			t.Fatalf("encoded receipt %s lacks %s", encoded, fragment)
		}
	}

	invalid := []struct {
		name   string
		mutate func(*scheduledPosition)
	}{
		{"empty board", func(p *scheduledPosition) { p.BoardID = "" }},
		{"empty mode", func(p *scheduledPosition) { p.Mode = "" }},
		{"zero window", func(p *scheduledPosition) { p.Window = 0 }},
		{"zero cycle", func(p *scheduledPosition) { p.Cycle = 0 }},
		{"zero attempt", func(p *scheduledPosition) { p.Attempt = 0 }},
		{"zero position", func(p *scheduledPosition) { p.Position = 0 }},
		{"position above four", func(p *scheduledPosition) { p.Position = 5 }},
		{"empty label", func(p *scheduledPosition) { p.Label = "" }},
		{"empty implementation", func(p *scheduledPosition) { p.Implementation = "" }},
		{"empty invocation", func(p *scheduledPosition) { p.InvocationID = "" }},
		{"invocation with space", func(p *scheduledPosition) { p.InvocationID = "inv 1" }},
	}
	for _, test := range invalid {
		t.Run(test.name, func(t *testing.T) {
			mutated := position
			test.mutate(&mutated)
			if _, err := buildExecutionReceipt(testReceiptParams(mutated)); err == nil {
				t.Fatalf("buildExecutionReceipt accepted invalid scheduled position %+v", mutated)
			}
		})
	}
	t.Run("reversed execution interval", func(t *testing.T) {
		params := testReceiptParams(position)
		params.ExecutionFinishNS = params.ExecutionStartNS - 1
		if _, err := buildExecutionReceipt(params); err == nil {
			t.Fatal("buildExecutionReceipt accepted a reversed execution interval")
		}
	})
	t.Run("zero execution start", func(t *testing.T) {
		params := testReceiptParams(position)
		params.ExecutionStartNS = 0
		if _, err := buildExecutionReceipt(params); err == nil {
			t.Fatal("buildExecutionReceipt accepted a zero execution start")
		}
	})
}

func TestCollectorPacketHelperProcess(t *testing.T) {
	behavior := os.Getenv("GTS_COLLECT_TEST_BEHAVIOR")
	if behavior == "" {
		return
	}
	writePacket := func(data []byte) {
		for len(data) > 0 {
			count, err := syscall.Write(3, data)
			if err != nil {
				return
			}
			data = data[count:]
		}
	}
	switch behavior {
	case "one":
		writePacket([]byte("sample-packet"))
	case "none":
	case "two":
		writePacket([]byte("sample-packet"))
		writePacket([]byte("extra-packet"))
	case "packet-empty-packet":
		writePacket([]byte("sample-packet"))
		_, _ = syscall.Write(3, nil)
		writePacket([]byte("extra-packet"))
	case "packet-then-empty":
		writePacket([]byte("sample-packet"))
		_, _ = syscall.Write(3, nil)
	case "packet-empty-late-extra":
		writePacket([]byte("sample-packet"))
		_, _ = syscall.Write(3, nil)
		grandchild := exec.Command(os.Args[0], "-test.run=^TestCollectorPacketHelperProcess$")
		grandchild.Env = append(os.Environ(), "GTS_COLLECT_TEST_BEHAVIOR=late-extra-writer")
		grandchild.ExtraFiles = []*os.File{os.NewFile(3, "sample-child")}
		if err := grandchild.Start(); err != nil {
			// 97 means grandchild Start failed, distinct from
			// success (0) and the "nonzero" behavior (3), so a
			// start failure cannot pass vacuously as a late packet.
			os.Exit(97)
		}
		// Reap the grandchild after its +200ms write so the extra
		// packet is queued and every peer descriptor is closed
		// before this child exits, instead of orphaning it.
		if err := grandchild.Wait(); err != nil {
			os.Exit(98)
		}
	case "packet-empty-late-extra-start-failure":
		writePacket([]byte("sample-packet"))
		_, _ = syscall.Write(3, nil)
		grandchild := exec.Command("/nonexistent/gts-grandchild")
		grandchild.ExtraFiles = []*os.File{os.NewFile(3, "sample-child")}
		if err := grandchild.Start(); err != nil {
			os.Exit(97)
		}
		os.Exit(98)
	case "late-extra-writer":
		time.Sleep(200 * time.Millisecond)
		writePacket([]byte("extra-packet"))
	case "flood":
		for range 100000 {
			if _, err := syscall.Write(3, []byte("x")); err != nil {
				break
			}
		}
	case "oversized":
		_, _ = syscall.Write(3, make([]byte, 5000))
	case "nonzero":
		writePacket([]byte("sample-packet"))
		os.Exit(3)
	case "hang":
		time.Sleep(30 * time.Second)
	case "packet-then-hang":
		writePacket([]byte("sample-packet"))
		time.Sleep(30 * time.Second)
	}
	os.Exit(0)
}

func TestCollectorPacketProtocol(t *testing.T) {
	tests := []struct {
		name            string
		behavior        string
		timeout         time.Duration
		wantErr         bool
		wantErrContains []string
		holdPeer        bool
	}{
		{name: "one packet", behavior: "one", timeout: 2 * time.Second},
		{name: "no output", behavior: "none", timeout: 2 * time.Second, wantErr: true},
		{name: "two packets", behavior: "two", timeout: 2 * time.Second, wantErr: true},
		{name: "packet, empty packet, then extra packet", behavior: "packet-empty-packet", timeout: 2 * time.Second, wantErr: true, wantErrContains: []string{"sample stdout carried data after an empty packet"}},
		// A trailing empty packet followed by EOF carries no queued data
		// after the reap, so it is accepted like EOF (see packet-then-empty).
		{name: "packet then empty packet", behavior: "packet-then-empty", timeout: 2 * time.Second},
		{name: "packet then empty packet, peer descriptor held open after child exits", behavior: "packet-then-empty", timeout: 2 * time.Second, wantErr: true, wantErrContains: []string{"sample stdout still open after the child exited"}, holdPeer: true},
		{name: "packet, empty packet, then late extra packet from descendant", behavior: "packet-empty-late-extra", timeout: 2 * time.Second, wantErr: true, wantErrContains: []string{"sample stdout carried data after an empty packet"}},
		{name: "packet, empty packet, then descendant failed to start", behavior: "packet-empty-late-extra-start-failure", timeout: 2 * time.Second, wantErr: true, wantErrContains: []string{"sample child exited with code 97"}},
		{name: "repeated packets exceeding socket capacity", behavior: "flood", timeout: 2 * time.Second, wantErr: true},
		{name: "oversized packet", behavior: "oversized", timeout: 2 * time.Second, wantErr: true},
		{name: "nonzero process exit", behavior: "nonzero", timeout: 2 * time.Second, wantErr: true},
		{name: "no output before deadline", behavior: "hang", timeout: 300 * time.Millisecond, wantErr: true},
		{name: "packet then hang", behavior: "packet-then-hang", timeout: 300 * time.Millisecond, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			if test.holdPeer {
				// A dup in this process keeps the peer endpoint open
				// after the helper exits, deterministically hitting
				// the still-open check in collectChildPacket.
				dupFd, err := syscall.Dup(pair[1])
				if err != nil {
					t.Fatal(err)
				}
				defer syscall.Close(dupFd)
			}
			parentPacket := os.NewFile(uintptr(pair[0]), "sample-parent")
			childPacket := os.NewFile(uintptr(pair[1]), "sample-child")
			command := exec.Command(os.Args[0], "-test.run=^TestCollectorPacketHelperProcess$")
			command.Env = append(os.Environ(), "GTS_COLLECT_TEST_BEHAVIOR="+test.behavior)
			command.ExtraFiles = []*os.File{childPacket}
			type result struct {
				packet packetCollection
				err    error
			}
			done := make(chan result, 1)
			go func() {
				packet, err := collectChildPacket(command, parentPacket, childPacket, test.timeout)
				done <- result{packet: packet, err: err}
			}()
			var collected result
			select {
			case collected = <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("collector did not return within 10s for behavior %q", test.behavior)
			}
			// ProcessState is set only by Wait; killed children are signaled,
			// so Exited() alone would wrongly report them as still running.
			if command.ProcessState == nil {
				t.Fatalf("child for behavior %q was not reaped exactly once before return", test.behavior)
			}
			if test.wantErr {
				if collected.err == nil {
					t.Fatalf("behavior %q succeeded with frame %q, want protocol error", test.behavior, collected.packet.Frame)
				}
				if len(collected.packet.Frame) != 0 {
					t.Fatalf("behavior %q published frame %q on protocol error", test.behavior, collected.packet.Frame)
				}
				if len(test.wantErrContains) > 0 {
					matched := false
					for _, want := range test.wantErrContains {
						if strings.Contains(collected.err.Error(), want) {
							matched = true
							break
						}
					}
					if !matched {
						t.Fatalf("behavior %q error = %v, want containing one of %q", test.behavior, collected.err, test.wantErrContains)
					}
				}
				return
			}
			if collected.err != nil {
				t.Fatalf("behavior %q failed: %v", test.behavior, collected.err)
			}
			if string(collected.packet.Frame) != "sample-packet" {
				t.Fatalf("frame = %q, want sample-packet", collected.packet.Frame)
			}
			if collected.packet.ExitCode != 0 {
				t.Fatalf("exit code = %d, want 0", collected.packet.ExitCode)
			}
			if collected.packet.StartedMonotonicNS == 0 || collected.packet.FinishedMonotonicNS < collected.packet.StartedMonotonicNS {
				t.Fatalf("execution interval = %d/%d, want ordered nonzero start",
					collected.packet.StartedMonotonicNS, collected.packet.FinishedMonotonicNS)
			}
		})
	}
}

func TestValidateScheduledPositionInvocationIDWhitespace(t *testing.T) {
	tests := []struct {
		name         string
		invocationID string
		wantErr      bool
	}{
		{name: "leading non-breaking space", invocationID: "\u00a0inv-1", wantErr: true},
		{name: "trailing vertical tab", invocationID: "inv-1\v", wantErr: true},
		{name: "trailing next line", invocationID: "inv-1\u0085", wantErr: true},
		{name: "plain invocation", invocationID: "inv-1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			position := testScheduledPosition()
			position.InvocationID = test.invocationID
			err := validateScheduledPosition(position)
			if test.wantErr && err == nil {
				t.Fatalf("validateScheduledPosition accepted invocation ID %q", test.invocationID)
			}
			if !test.wantErr && err != nil {
				t.Fatalf("validateScheduledPosition rejected invocation ID %q: %v", test.invocationID, err)
			}
		})
	}
}
