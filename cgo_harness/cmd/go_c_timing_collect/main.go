// Command go_c_timing_collect is the narrow, independently installed process
// launcher used by the locked timing board. It deliberately owns no schedule,
// retry, or estimator policy.
package main

/*
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <stdlib.h>
#include <unistd.h>

extern char **environ;

static int gts_fexecve(int executable_fd, int source_fd, int output_fd,
                       const char *logical_name, const char *lane,
                       const char *fixture) {
  const int inherited_source_fd = 6;
  if (dup2(source_fd, inherited_source_fd) < 0 ||
      fcntl(inherited_source_fd, F_SETFD, 0) < 0 ||
      dup2(output_fd, STDOUT_FILENO) < 0) {
    return errno;
  }
  char source_fd_text[] = "6";
  char *const argv[] = {(char *)logical_name, "--bench", "--lane",
                        (char *)lane, "--fixture", (char *)fixture,
                        "--source-fd", source_fd_text, NULL};
  fexecve(executable_fd, argv, environ);
  return errno;
}
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const openFlags = "O_RDONLY|O_CLOEXEC|O_NOFOLLOW"

const collectorReceiptSchema = "gts-collector-position/v4"

// scheduledPosition is the scheduler-issued identity of one position
// execution. The collector only carries it into its receipt; the sealed
// ledger is verified against it by go_c_timing_verify.
type scheduledPosition struct {
	BoardID        string
	Mode           string
	Window         int
	Cycle          int
	Attempt        int
	Position       int
	Label          string
	Implementation string
	InvocationID   string
}

type identity struct {
	CanonicalPath string `json:"canonical_path"`
	Device        uint64 `json:"device"`
	Inode         uint64 `json:"inode"`
	Size          uint64 `json:"size"`
	SHA256        string `json:"sha256"`
}

type descriptorReceipt struct {
	FD        int      `json:"fd"`
	OpenFlags string   `json:"open_flags"`
	Identity  identity `json:"identity"`
}

type executionReceipt struct {
	Schema                    string            `json:"schema"`
	BoardID                   string            `json:"board_id"`
	Mode                      string            `json:"mode"`
	Window                    int               `json:"window"`
	Cycle                     int               `json:"cycle"`
	Attempt                   int               `json:"attempt"`
	Position                  int               `json:"position"`
	Label                     string            `json:"label"`
	Implementation            string            `json:"implementation"`
	InvocationID              string            `json:"invocation_id"`
	ExecutionStartMonotonicNS uint64            `json:"execution_start_monotonic_ns"`
	ExecutionEndMonotonicNS   uint64            `json:"execution_end_monotonic_ns"`
	ExecutionMethod           string            `json:"execution_method"`
	SourceTransport           string            `json:"source_transport"`
	InheritedSourceFD         int               `json:"inherited_source_fd"`
	Argv                      []string          `json:"argv"`
	ArtifactOpened            descriptorReceipt `json:"artifact_opened"`
	ArtifactRetainedPost      descriptorReceipt `json:"artifact_retained_post"`
	ArtifactReopenedPost      descriptorReceipt `json:"artifact_reopened_post"`
	FixtureOpened             descriptorReceipt `json:"fixture_opened"`
	FixtureRetainedPost       descriptorReceipt `json:"fixture_retained_post"`
	FixtureReopenedPost       descriptorReceipt `json:"fixture_reopened_post"`
	StdoutCompleteEOF         bool              `json:"stdout_complete_eof"`
	StdoutAtomicPacket        bool              `json:"stdout_atomic_packet"`
	StdoutBytes               uint64            `json:"stdout_bytes"`
	StdoutSHA256              string            `json:"stdout_sha256"`
	ExitCode                  int               `json:"exit_code"`
	EnvironmentSHA256         string            `json:"environment_sha256"`
}

func validateScheduledPosition(position scheduledPosition) error {
	if strings.TrimSpace(position.BoardID) == "" || strings.TrimSpace(position.Mode) == "" ||
		strings.TrimSpace(position.Label) == "" || strings.TrimSpace(position.Implementation) == "" {
		return errors.New("scheduled position board/mode/label/implementation is empty")
	}
	if position.Window < 1 || position.Cycle < 1 || position.Attempt < 1 ||
		position.Position < 1 || position.Position > 4 {
		return errors.New("scheduled position window/cycle/attempt/position is out of range")
	}
	if strings.TrimSpace(position.InvocationID) != position.InvocationID || position.InvocationID == "" ||
		len(position.InvocationID) > 256 || strings.ContainsAny(position.InvocationID, " \t\r\n") {
		return errors.New("scheduler invocation id is empty or malformed")
	}
	return nil
}

type executionReceiptParams struct {
	Position             scheduledPosition
	Argv                 []string
	ArtifactOpened       descriptorReceipt
	ArtifactRetainedPost descriptorReceipt
	ArtifactReopenedPost descriptorReceipt
	FixtureOpened        descriptorReceipt
	FixtureRetainedPost  descriptorReceipt
	FixtureReopenedPost  descriptorReceipt
	StdoutCompleteEOF    bool
	StdoutAtomicPacket   bool
	Frame                []byte
	ExitCode             int
	EnvironmentSHA256    string
	ExecutionStartNS     uint64
	ExecutionFinishNS    uint64
}

func buildExecutionReceipt(params executionReceiptParams) (executionReceipt, error) {
	if err := validateScheduledPosition(params.Position); err != nil {
		return executionReceipt{}, err
	}
	if params.ExecutionStartNS == 0 || params.ExecutionFinishNS < params.ExecutionStartNS {
		return executionReceipt{}, errors.New("execution interval is empty or reversed")
	}
	position := params.Position
	return executionReceipt{
		Schema:  collectorReceiptSchema,
		BoardID: position.BoardID, Mode: position.Mode,
		Window: position.Window, Cycle: position.Cycle, Attempt: position.Attempt,
		Position: position.Position, Label: position.Label, Implementation: position.Implementation,
		InvocationID:              position.InvocationID,
		ExecutionStartMonotonicNS: params.ExecutionStartNS,
		ExecutionEndMonotonicNS:   params.ExecutionFinishNS,
		ExecutionMethod:           "fexecve",
		SourceTransport:           "inherited_verified_fd",
		InheritedSourceFD:         6,
		Argv:                      params.Argv,
		ArtifactOpened:            params.ArtifactOpened,
		ArtifactRetainedPost:      params.ArtifactRetainedPost,
		ArtifactReopenedPost:      params.ArtifactReopenedPost,
		FixtureOpened:             params.FixtureOpened,
		FixtureRetainedPost:       params.FixtureRetainedPost,
		FixtureReopenedPost:       params.FixtureReopenedPost,
		StdoutCompleteEOF:         params.StdoutCompleteEOF,
		StdoutAtomicPacket:        params.StdoutAtomicPacket,
		StdoutBytes:               uint64(len(params.Frame)),
		StdoutSHA256:              hash(params.Frame),
		ExitCode:                  params.ExitCode,
		EnvironmentSHA256:         params.EnvironmentSHA256,
	}, nil
}

func monotonicNowNS() (uint64, error) {
	const clockMonotonic = 1 // CLOCK_MONOTONIC on Linux; stdlib syscall has no ClockGettime.
	var ts syscall.Timespec
	ret, _, errno := syscall.Syscall(syscall.SYS_CLOCK_GETTIME, uintptr(clockMonotonic), uintptr(unsafe.Pointer(&ts)), 0)
	if ret != 0 {
		return 0, errno
	}
	if ts.Sec < 0 || ts.Nsec < 0 || ts.Nsec >= 1_000_000_000 {
		return 0, errors.New("invalid CLOCK_MONOTONIC reading")
	}
	return uint64(ts.Sec)*1_000_000_000 + uint64(ts.Nsec), nil
}

func main() {
	if len(os.Args) == 7 && os.Args[1] == "--fexecve-child" {
		childExec()
		return
	}
	var artifactPath, artifactHash, fixturePath, fixtureHash, logicalName, lane, fixtureName, receiptPath, samplePath, environmentSHA256 string
	var boardID, mode, expectedLabel, expectedImplementation, invocationID string
	var window, cycle, attempt, position int
	var executionTimeout time.Duration
	var artifactDevice, artifactInode, artifactSize, fixtureDevice, fixtureInode, fixtureSize uint64
	flag.StringVar(&artifactPath, "artifact", "", "sealed executable path")
	flag.StringVar(&artifactHash, "artifact-sha256", "", "sealed executable SHA-256")
	flag.Uint64Var(&artifactDevice, "artifact-device", 0, "sealed executable device")
	flag.Uint64Var(&artifactInode, "artifact-inode", 0, "sealed executable inode")
	flag.Uint64Var(&artifactSize, "artifact-size", 0, "sealed executable size")
	flag.StringVar(&fixturePath, "fixture", "", "sealed fixture path")
	flag.StringVar(&fixtureHash, "fixture-sha256", "", "sealed fixture SHA-256")
	flag.Uint64Var(&fixtureDevice, "fixture-device", 0, "sealed fixture device")
	flag.Uint64Var(&fixtureInode, "fixture-inode", 0, "sealed fixture inode")
	flag.Uint64Var(&fixtureSize, "fixture-size", 0, "sealed fixture size")
	flag.StringVar(&logicalName, "logical-name", "", "frozen argv[0]")
	flag.StringVar(&lane, "lane", "", "frozen lane")
	flag.StringVar(&fixtureName, "fixture-name", "", "frozen fixture name")
	flag.StringVar(&receiptPath, "receipt", "", "new execution receipt")
	flag.StringVar(&samplePath, "sample", "", "new raw sample frame")
	flag.StringVar(&environmentSHA256, "environment-sha256", "", "SHA-256 of sorted NUL-terminated environment records")
	flag.StringVar(&boardID, "board-id", "", "sealed board id")
	flag.StringVar(&mode, "mode", "", "campaign mode")
	flag.IntVar(&window, "window", 0, "scheduled window")
	flag.IntVar(&cycle, "cycle", 0, "scheduled cycle")
	flag.IntVar(&attempt, "attempt", 0, "scheduled attempt")
	flag.IntVar(&position, "position", 0, "scheduled position")
	flag.StringVar(&expectedLabel, "label", "", "expected position label")
	flag.StringVar(&expectedImplementation, "implementation", "", "expected position implementation")
	flag.StringVar(&invocationID, "invocation-id", "", "scheduler-issued unique invocation id")
	flag.DurationVar(&executionTimeout, "execution-timeout", 2*time.Minute, "bound on one child execution and packet collection, separate from the measured sample interval")
	flag.Parse()
	if flag.NArg() != 0 || artifactPath == "" || fixturePath == "" || logicalName == "" || lane == "" || fixtureName == "" || receiptPath == "" || samplePath == "" {
		fatal(errors.New("incomplete collector invocation"))
	}
	scheduled := scheduledPosition{
		BoardID: boardID, Mode: mode, Window: window, Cycle: cycle, Attempt: attempt,
		Position: position, Label: expectedLabel, Implementation: expectedImplementation,
		InvocationID: invocationID,
	}
	if err := validateScheduledPosition(scheduled); err != nil {
		fatal(err)
	}
	if executionTimeout <= 0 {
		fatal(errors.New("collector execution timeout must be positive"))
	}
	if environmentHash(os.Environ()) != environmentSHA256 {
		fatal(errors.New("collector environment hash mismatch"))
	}
	artifact, artifactOpened, err := openVerified(artifactPath, artifactHash, artifactDevice, artifactInode, artifactSize)
	if err != nil {
		fatal(fmt.Errorf("artifact: %w", err))
	}
	defer artifact.Close()
	fixture, fixtureOpened, err := openVerified(fixturePath, fixtureHash, fixtureDevice, fixtureInode, fixtureSize)
	if err != nil {
		fatal(fmt.Errorf("fixture: %w", err))
	}
	defer fixture.Close()
	packet, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		fatal(err)
	}
	parentPacket, childPacket := os.NewFile(uintptr(packet[0]), "sample-parent"), os.NewFile(uintptr(packet[1]), "sample-child")
	command := exec.Command("/proc/self/exe", "--fexecve-child", logicalName, lane, fixtureName, "3", "4")
	command.ExtraFiles = []*os.File{artifact, fixture, childPacket}
	command.Stdout = os.Stderr
	command.Stderr = os.Stderr
	// collectChildPacket takes ownership of both packet descriptors and
	// guarantees the child is reaped before it returns, so fatal below
	// cannot leave a running child behind.
	packetResult, err := collectChildPacket(command, parentPacket, childPacket, executionTimeout)
	if err != nil {
		fatal(err)
	}
	frame := packetResult.Frame
	exitCode := packetResult.ExitCode
	executionStartNS := packetResult.StartedMonotonicNS
	executionFinishNS := packetResult.FinishedMonotonicNS
	artifactRetained, err := hashOpenDescriptor(artifact, artifactOpened.CanonicalPath)
	if err != nil || artifactRetained != artifactOpened {
		fatal(errors.New("retained artifact descriptor changed"))
	}
	fixtureRetained, err := hashOpenDescriptor(fixture, fixtureOpened.CanonicalPath)
	if err != nil || fixtureRetained != fixtureOpened {
		fatal(errors.New("retained fixture descriptor changed"))
	}
	artifactReopenedFile, artifactReopened, err := openVerified(artifactPath, artifactHash, artifactDevice, artifactInode, artifactSize)
	if err != nil {
		fatal(fmt.Errorf("reopened artifact: %w", err))
	}
	artifactReopenedFD := int(artifactReopenedFile.Fd())
	_ = artifactReopenedFile.Close()
	fixtureReopenedFile, fixtureReopened, err := openVerified(fixturePath, fixtureHash, fixtureDevice, fixtureInode, fixtureSize)
	if err != nil {
		fatal(fmt.Errorf("reopened fixture: %w", err))
	}
	fixtureReopenedFD := int(fixtureReopenedFile.Fd())
	_ = fixtureReopenedFile.Close()
	if err := writeNew(samplePath, frame); err != nil {
		fatal(err)
	}
	receipt, err := buildExecutionReceipt(executionReceiptParams{
		Position:       scheduled,
		Argv:           []string{logicalName, "--bench", "--lane", lane, "--fixture", fixtureName, "--source-fd", "6"},
		ArtifactOpened: descriptor(artifact, artifactOpened), ArtifactRetainedPost: descriptor(artifact, artifactRetained), ArtifactReopenedPost: descriptorFD(artifactReopenedFD, artifactReopened),
		FixtureOpened: descriptor(fixture, fixtureOpened), FixtureRetainedPost: descriptor(fixture, fixtureRetained), FixtureReopenedPost: descriptorFD(fixtureReopenedFD, fixtureReopened),
		StdoutCompleteEOF: true, StdoutAtomicPacket: true, Frame: frame, ExitCode: exitCode,
		EnvironmentSHA256: environmentSHA256,
		ExecutionStartNS:  executionStartNS, ExecutionFinishNS: executionFinishNS,
	})
	if err != nil {
		fatal(err)
	}
	encoded, err := json.Marshal(receipt)
	if err != nil {
		fatal(err)
	}
	if err := writeNew(receiptPath, append(encoded, '\n')); err != nil {
		fatal(err)
	}
}

const maxSamplePacketBytes = 4096

type packetCollection struct {
	Frame               []byte
	ExitCode            int
	StartedMonotonicNS  uint64
	FinishedMonotonicNS uint64
}

const pollHUP = 0x10 // POLLHUP on Linux.

type pollFD struct {
	Fd      int32
	Events  int16
	Revents int16
}

// socketPeerClosed reports whether a zero-timeout ppoll on fd sees
// POLLHUP, i.e. every peer descriptor for the socket has been closed.
func socketPeerClosed(fd int) (bool, error) {
	fds := pollFD{Fd: int32(fd), Events: pollHUP}
	timeout := syscall.Timespec{}
	for {
		fds.Revents = 0
		_, _, errno := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&fds)), 1, uintptr(unsafe.Pointer(&timeout)), 0, 0, 0)
		if errno == syscall.EINTR {
			continue
		}
		if errno != 0 {
			return false, errno
		}
		return fds.Revents&pollHUP != 0, nil
	}
}

// collectChildPacket launches command, drains its packet socket
// concurrently with waiting for the child, and accepts exactly one
// nonempty packet smaller than maxSamplePacketBytes followed by EOF.
// The only caller of command.Wait is the goroutine started here, and
// every return after a successful Start has reaped the child exactly
// once. On timeout or protocol error the child is killed and reaped
// before the error is returned, so no frame is published for an
// invalid execution. It takes ownership of both packet descriptors.
func collectChildPacket(command *exec.Cmd, parentPacket, childPacket *os.File, timeout time.Duration) (packetCollection, error) {
	if timeout <= 0 {
		return packetCollection{}, errors.New("collector execution timeout must be positive")
	}
	if command == nil || parentPacket == nil || childPacket == nil {
		return packetCollection{}, errors.New("collector execution inputs are incomplete")
	}
	if command.Process != nil {
		return packetCollection{}, errors.New("collector command already started")
	}
	childClosed := false
	closeChild := func() {
		if !childClosed {
			_ = childPacket.Close()
			childClosed = true
		}
	}
	defer func() {
		_ = parentPacket.Close()
		closeChild()
	}()
	// Bound each receive so the deadline and child completion are noticed
	// while waiting; a count of zero ends the receive loop (EOF or an
	// empty packet, which SEQPACKET returns the same way).
	if err := syscall.SetsockoptTimeval(int(parentPacket.Fd()), syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Sec: 0, Usec: 50_000}); err != nil {
		return packetCollection{}, fmt.Errorf("set sample packet receive timeout: %w", err)
	}
	startedNS, err := monotonicNowNS()
	if err != nil {
		return packetCollection{}, fmt.Errorf("start monotonic clock: %w", err)
	}
	deadline := time.Now().Add(timeout)
	if err := command.Start(); err != nil {
		return packetCollection{}, fmt.Errorf("start sample child: %w", err)
	}
	closeChild()
	waitCh := make(chan error, 1)
	go func() { waitCh <- command.Wait() }()
	reaped := false
	var waitErr error
	reapKilled := func() {
		if reaped {
			return
		}
		_ = command.Process.Kill()
		waitErr = <-waitCh
		reaped = true
	}
	defer func() {
		if !reaped {
			reapKilled()
		}
	}()
	pollWait := func() {
		select {
		case waitErr = <-waitCh:
			reaped = true
		default:
		}
	}
	fail := func(err error) (packetCollection, error) {
		reapKilled()
		return packetCollection{}, err
	}

	var frame []byte
	packets := 0
	buffer := make([]byte, maxSamplePacketBytes)
	sawEOF := false
	for !sawEOF {
		if !time.Now().Before(deadline) {
			return fail(fmt.Errorf("collector execution timed out after %s", timeout))
		}
		count, _, recvErr := syscall.Recvfrom(int(parentPacket.Fd()), buffer, 0)
		if recvErr != nil {
			if errors.Is(recvErr, syscall.EINTR) {
				continue
			}
			if errors.Is(recvErr, syscall.EAGAIN) || errors.Is(recvErr, syscall.EWOULDBLOCK) {
				pollWait()
				continue
			}
			return fail(fmt.Errorf("receive sample packet: %w", recvErr))
		}
		if count == 0 {
			sawEOF = true
			break
		}
		packets++
		if packets > 1 {
			return fail(errors.New("sample stdout contained more than one packet"))
		}
		if count == len(buffer) {
			return fail(errors.New("sample packet is oversized"))
		}
		frame = append([]byte(nil), buffer[:count]...)
	}
	if packets == 0 {
		return fail(errors.New("sample packet missing"))
	}
	if !reaped {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fail(fmt.Errorf("collector execution timed out after %s", timeout))
		}
		timer := time.NewTimer(remaining)
		select {
		case waitErr = <-waitCh:
			reaped = true
			timer.Stop()
		case <-timer.C:
			return fail(fmt.Errorf("collector execution timed out after %s", timeout))
		}
	}
	// An empty packet returns zero above just like EOF, and a descendant
	// of the reaped child may still hold the packet socket open and send
	// another packet after this check. Require POLLHUP first so that no
	// peer descriptor remains, then reject queued bytes below.
	peerClosed, err := socketPeerClosed(int(parentPacket.Fd()))
	if err != nil {
		return fail(fmt.Errorf("poll sample stdout after child exited: %w", err))
	}
	if !peerClosed {
		return fail(errors.New("sample stdout still open after the child exited"))
	}
	// A zero-length packet and EOF both return zero above, so after the
	// reap reject any bytes still queued on the packet socket: they were
	// written after an empty packet and were never checked. TIOCINQ is
	// the request number Go defines for SIOCINQ/FIONREAD on Linux.
	var queued int32
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, parentPacket.Fd(), syscall.TIOCINQ, uintptr(unsafe.Pointer(&queued)))
	if errno != 0 {
		return fail(fmt.Errorf("query sample stdout queued bytes after empty packet: %w", errno))
	}
	if queued > 0 {
		return fail(errors.New("sample stdout carried data after an empty packet"))
	}
	finishedNS, err := monotonicNowNS()
	if err != nil {
		return fail(fmt.Errorf("finish monotonic clock: %w", err))
	}
	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) {
			return packetCollection{}, fmt.Errorf("wait for sample child: %w", waitErr)
		}
		exitCode = exitErr.ExitCode()
		if exitCode != 0 {
			return packetCollection{}, fmt.Errorf("sample child exited with code %d", exitCode)
		}
	}
	if finishedNS < startedNS {
		return packetCollection{}, errors.New("execution interval is reversed")
	}
	return packetCollection{
		Frame: frame, ExitCode: exitCode,
		StartedMonotonicNS: startedNS, FinishedMonotonicNS: finishedNS,
	}, nil
}

func childExec() {
	execFD, err := strconv.Atoi(os.Args[5])
	if err != nil {
		fatal(err)
	}
	sourceFD, err := strconv.Atoi(os.Args[6])
	if err != nil {
		fatal(err)
	}
	logical, lane, fixture := C.CString(os.Args[2]), C.CString(os.Args[3]), C.CString(os.Args[4])
	defer C.free(unsafe.Pointer(logical))
	defer C.free(unsafe.Pointer(lane))
	defer C.free(unsafe.Pointer(fixture))
	errno := C.gts_fexecve(C.int(execFD), C.int(sourceFD), C.int(5), logical, lane, fixture)
	fatal(fmt.Errorf("fexecve: errno %d", int(errno)))
}

func openVerified(path, wantHash string, device, inode, size uint64) (*os.File, identity, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, identity{}, err
	}
	file := os.NewFile(uintptr(fd), path)
	got, err := hashOpenDescriptor(file, canonical(path))
	if err != nil || got.SHA256 != wantHash || got.Device != device || got.Inode != inode || got.Size != size {
		_ = file.Close()
		return nil, identity{}, errors.New("opened descriptor identity mismatch")
	}
	return file, got, nil
}

func hashOpenDescriptor(file *os.File, path string) (identity, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return identity{}, err
	}
	digest := sha256.New()
	count, err := io.Copy(digest, file)
	if err != nil {
		return identity{}, err
	}
	var stat syscall.Stat_t
	if err := syscall.Fstat(int(file.Fd()), &stat); err != nil {
		return identity{}, err
	}
	if stat.Mode&syscall.S_IFMT != syscall.S_IFREG || count < 0 || uint64(count) != uint64(stat.Size) {
		return identity{}, errors.New("descriptor is not a stable regular file")
	}
	return identity{CanonicalPath: path, Device: uint64(stat.Dev), Inode: stat.Ino, Size: uint64(stat.Size), SHA256: hex.EncodeToString(digest.Sum(nil))}, nil
}

func descriptor(file *os.File, value identity) descriptorReceipt {
	return descriptorFD(int(file.Fd()), value)
}
func descriptorFD(fd int, value identity) descriptorReceipt {
	return descriptorReceipt{FD: fd, OpenFlags: openFlags, Identity: value}
}
func canonical(path string) string {
	absolute, _ := filepath.Abs(path)
	return filepath.Clean(absolute)
}
func hash(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func environmentHash(entries []string) string {
	copyOfEntries := append([]string(nil), entries...)
	sort.Strings(copyOfEntries)
	digest := sha256.New()
	for _, entry := range copyOfEntries {
		_, _ = digest.Write([]byte(entry))
		_, _ = digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))
}
func writeNew(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if count, err := file.Write(data); err != nil || count != len(data) {
		_ = file.Close()
		if err != nil {
			return err
		}
		return io.ErrShortWrite
	}
	return file.Close()
}
func fatal(err error) { fmt.Fprintln(os.Stderr, "go_c_timing_collect:", err); os.Exit(1) }
