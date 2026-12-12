package realcorpus

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An oversized committed blob must fail promptly instead of leaving Git
// blocked on a full pipe while the caller waits for it to exit.
func TestReadCommittedFileOversizedDoesNotHang(t *testing.T) {
	root, _, _ := makeSourceRepo(t)
	sourceWrite(t, filepath.Join(root, "big.txt"), strings.Repeat("x", 4<<20)+"\n")
	commit := sourceCommitAll(t, root, "big")

	done := make(chan error, 1)
	go func() {
		_, err := ReadCommittedFile(root, commit, "big.txt", 1024)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("oversized committed read error = %v, want exceeds-limit error", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("ReadCommittedFile hung on oversized blob")
	}
}
