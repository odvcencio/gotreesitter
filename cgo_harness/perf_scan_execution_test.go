//go:build cgo && treesitter_c_parity && treesitter_c_perfscan

package cgoharness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPerfScanRollbackRetainsBackupOnRestoreFailure covers A10-34: when JSON
// publication fails and Markdown restoration also fails, the previous
// Markdown must survive at the reported backup path.
func TestPerfScanRollbackRetainsBackupOnRestoreFailure(t *testing.T) {
	const revision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const newRevision = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	board := perfScanTestShard("go", "/corpus.lock", strings.Repeat("a", 64), 1, revision)
	newBoard := perfScanTestShard("go", "/corpus.lock", strings.Repeat("a", 64), 1, newRevision)

	findBackup := func(t *testing.T, dir string) string {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".scoreboard.md.backup-") {
				return filepath.Join(dir, entry.Name())
			}
		}
		return ""
	}

	dir := t.TempDir()
	if err := perfScanWriteScoreboard(dir, board); err != nil {
		t.Fatalf("write prior checkpoint: %v", err)
	}
	priorJSON, err := os.ReadFile(filepath.Join(dir, "scoreboard.json"))
	if err != nil {
		t.Fatal(err)
	}
	priorMarkdown, err := os.ReadFile(filepath.Join(dir, "scoreboard.md"))
	if err != nil {
		t.Fatal(err)
	}

	failJSONAndRestore := func(oldPath, newPath string) error {
		if filepath.Base(newPath) == "scoreboard.json" {
			return fmt.Errorf("injected JSON commit failure")
		}
		if strings.Contains(oldPath, ".scoreboard.md.backup-") && filepath.Base(newPath) == "scoreboard.md" {
			return fmt.Errorf("injected markdown restore failure")
		}
		return os.Rename(oldPath, newPath)
	}
	err = perfScanWriteScoreboardWithRename(dir, newBoard, failJSONAndRestore)
	if err == nil {
		t.Fatal("failed publication unexpectedly succeeded")
	}
	if !strings.Contains(err.Error(), "injected JSON") || !strings.Contains(err.Error(), "injected markdown restore") {
		t.Fatalf("error must name both failures: %v", err)
	}
	backupPath := findBackup(t, dir)
	if backupPath == "" {
		t.Fatalf("recoverable backup was deleted after failed rollback; error=%v", err)
	}
	if !strings.Contains(err.Error(), backupPath) {
		t.Fatalf("error %q does not report recoverable backup path %q", err, backupPath)
	}
	backupBytes, err := os.ReadFile(backupPath)
	if err != nil || string(backupBytes) != string(priorMarkdown) {
		t.Fatalf("backup does not hold prior Markdown: err=%v bytes=%q want=%q", err, backupBytes, priorMarkdown)
	}
	afterJSON, err := os.ReadFile(filepath.Join(dir, "scoreboard.json"))
	if err != nil || string(afterJSON) != string(priorJSON) {
		t.Fatalf("prior JSON bytes changed after failed rollback: err=%v", err)
	}

	// Control: JSON failure with successful restoration removes the backup
	// and restores the prior Markdown in place.
	rollbackDir := t.TempDir()
	if err := perfScanWriteScoreboard(rollbackDir, board); err != nil {
		t.Fatal(err)
	}
	failJSONOnly := func(oldPath, newPath string) error {
		if filepath.Base(newPath) == "scoreboard.json" {
			return fmt.Errorf("injected JSON commit failure")
		}
		return os.Rename(oldPath, newPath)
	}
	if err := perfScanWriteScoreboardWithRename(rollbackDir, newBoard, failJSONOnly); err == nil {
		t.Fatal("JSON commit failure unexpectedly succeeded")
	}
	if backup := findBackup(t, rollbackDir); backup != "" {
		t.Fatalf("successful rollback left backup behind: %s", backup)
	}
	restored, err := os.ReadFile(filepath.Join(rollbackDir, "scoreboard.md"))
	if err != nil || string(restored) != string(priorMarkdown) {
		t.Fatalf("successful rollback did not restore Markdown: err=%v", err)
	}

	// Control: ordinary publication succeeds and leaves no backup.
	okDir := t.TempDir()
	if err := perfScanWriteScoreboard(okDir, board); err != nil {
		t.Fatal(err)
	}
	if err := perfScanWriteScoreboard(okDir, newBoard); err != nil {
		t.Fatalf("ordinary publication: %v", err)
	}
	if backup := findBackup(t, okDir); backup != "" {
		t.Fatalf("ordinary publication left backup behind: %s", backup)
	}
}

// TestPerfScanHardGateRequiresIsolation covers A10-13: in-process execution
// is a diagnostic-only mode that can never receive hard-gate or authoritative
// reducer approval.
func TestPerfScanHardGateRequiresIsolation(t *testing.T) {
	t.Run("load_config_records_mode", func(t *testing.T) {
		t.Setenv(perfScanEnvInProcess, "1")
		if got := perfScanLoadConfig().ExecutionMode; got != perfScanExecutionInProcess {
			t.Fatalf("in-process env execution_mode=%q, want %q", got, perfScanExecutionInProcess)
		}
		t.Setenv(perfScanEnvInProcess, "0")
		if got := perfScanLoadConfig().ExecutionMode; got != perfScanExecutionSubprocess {
			t.Fatalf("default execution_mode=%q, want %q", got, perfScanExecutionSubprocess)
		}
	})
	t.Run("validate_execution_mode", func(t *testing.T) {
		cases := []struct {
			name    string
			cfg     perfScanConfig
			wantErr bool
		}{
			{"hard_gate_in_process", perfScanConfig{HardGate: true, ExecutionMode: perfScanExecutionInProcess}, true},
			{"hard_gate_missing_mode", perfScanConfig{HardGate: true}, true},
			{"hard_gate_unknown_mode", perfScanConfig{HardGate: true, ExecutionMode: "bogus"}, true},
			{"hard_gate_subprocess", perfScanConfig{HardGate: true, ExecutionMode: perfScanExecutionSubprocess}, false},
			{"diagnostic_in_process", perfScanConfig{HardGate: false, ExecutionMode: perfScanExecutionInProcess}, false},
		}
		for _, tc := range cases {
			err := perfScanValidateExecutionMode(tc.cfg)
			if tc.wantErr && err == nil {
				t.Fatalf("%s: hard gate accepted mode %q", tc.name, tc.cfg.ExecutionMode)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("%s: rejected mode %q: %v", tc.name, tc.cfg.ExecutionMode, err)
			}
		}
	})

	const (
		lockPath = "/corpus.lock"
		lockSHA  = "cf108b005fe41c4513bae14eafd4f4ec72e64454ca2eb6bbf4d18d25caab24f2"
		revision = "7b797554397b814f981e9a3fb462b84a3d0f1837"
	)
	t.Run("gate_rejects_non_subprocess", func(t *testing.T) {
		for _, mode := range []string{perfScanExecutionInProcess, "", "bogus"} {
			board := perfScanTestShard("go", lockPath, lockSHA, 1, revision)
			board.Config.ExecutionMode = mode
			report := perfScanEvaluateHardGate(board)
			found := false
			for _, finding := range report.Failures {
				if finding.Kind == "execution_mode" {
					found = true
				}
			}
			if report.Status != perfScanGateFail || !found {
				t.Fatalf("mode %q gate = %+v, want execution_mode failure", mode, report)
			}
		}
		board := perfScanTestShard("go", lockPath, lockSHA, 1, revision)
		if report := perfScanEvaluateHardGate(board); report.Status != perfScanGatePass {
			t.Fatalf("subprocess control gate = %+v, want pass", report)
		}
	})
	t.Run("reducer_rejects_non_subprocess_and_mixed", func(t *testing.T) {
		write := func(name string, shard *perfScanScoreboard) string {
			return perfScanWriteTestScoreboard(t, t.TempDir(), name, shard)
		}
		for _, tc := range []struct {
			name string
			mode string
		}{
			{"in_process", perfScanExecutionInProcess},
			{"missing", ""},
			{"unknown", "bogus"},
		} {
			shard := perfScanTestShard("go", lockPath, lockSHA, 1, revision)
			shard.Config.ExecutionMode = tc.mode
			path := write("go.json", shard)
			_, err := perfScanReduceScoreboards([]string{path}, lockPath, lockSHA, []string{"go"}, timeUnixForPerfScanTest())
			if err == nil || !strings.Contains(err.Error(), "execution_mode") {
				t.Fatalf("%s shard reducer err=%v, want execution_mode rejection", tc.name, err)
			}
		}
		goShard := perfScanTestShard("go", lockPath, lockSHA, 2, revision)
		pythonShard := perfScanTestShard("python", lockPath, lockSHA, 2, revision)
		pythonShard.Config.ExecutionMode = perfScanExecutionInProcess
		_, err := perfScanReduceScoreboards(
			[]string{write("go.json", goShard), write("python.json", pythonShard)},
			lockPath, lockSHA, []string{"go", "python"}, timeUnixForPerfScanTest())
		if err == nil {
			t.Fatal("reducer accepted mixed-mode shards")
		}
	})
}

func timeUnixForPerfScanTest() time.Time {
	return time.Unix(1_752_400_000, 0)
}
