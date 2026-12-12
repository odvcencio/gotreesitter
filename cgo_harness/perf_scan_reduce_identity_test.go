//go:build cgo && treesitter_c_parity && treesitter_c_perfscan

package cgoharness

import (
	"strings"
	"testing"
)

// TestPerfScanReducerAuthenticatesSubprocessRowIdentity covers FINDING-001:
// a subprocess shard's language row must carry the child invocation identity
// and a config digest bound to that shard's own serialized config. A single
// shard whose repetitions were altered while keeping the original digest
// must not be certified merely because it agrees with itself.
func TestPerfScanReducerAuthenticatesSubprocessRowIdentity(t *testing.T) {
	const (
		lockPath = "/corpus.lock"
		lockSHA  = "cf108b005fe41c4513bae14eafd4f4ec72e64454ca2eb6bbf4d18d25caab24f2"
		revision = "7b797554397b814f981e9a3fb462b84a3d0f1837"
	)
	authenticate := func(shard *perfScanScoreboard) {
		row := shard.Languages[0]
		row.ChildRunID = "test-child-go"
		row.ConfigDigest = perfScanConfigDigest(shard.Config)
	}
	reduceOne := func(t *testing.T, shard *perfScanScoreboard) (*perfScanScoreboard, error) {
		t.Helper()
		path := perfScanWriteTestScoreboard(t, t.TempDir(), "go.json", shard)
		return perfScanReduceScoreboards([]string{path}, lockPath, lockSHA, []string{"go"}, timeUnixForPerfScanTest())
	}

	t.Run("valid_authenticated_subprocess_row", func(t *testing.T) {
		shard := perfScanTestShard("go", lockPath, lockSHA, 1, revision)
		authenticate(shard)
		board, err := reduceOne(t, shard)
		if err != nil {
			t.Fatalf("authenticated subprocess shard rejected: %v", err)
		}
		if len(board.Languages) != 1 || board.Languages[0].ChildRunID != "test-child-go" ||
			board.Languages[0].ConfigDigest != perfScanConfigDigest(shard.Config) {
			t.Fatalf("reduced row identity = %+v", board.Languages[0])
		}
	})
	t.Run("altered_repetitions_with_refreshed_digest", func(t *testing.T) {
		shard := perfScanTestShard("go", lockPath, lockSHA, 1, revision)
		shard.Config.Reps++
		authenticate(shard)
		if _, err := reduceOne(t, shard); err != nil {
			t.Fatalf("row authenticated against its own shard config rejected: %v", err)
		}
	})

	for _, tc := range []struct {
		name   string
		mutate func(shard *perfScanScoreboard)
		want   string
	}{
		{
			name:   "missing_child_run_id",
			mutate: func(shard *perfScanScoreboard) { shard.Languages[0].ChildRunID = "" },
			want:   "child_run_id",
		},
		{
			name:   "blank_child_run_id",
			mutate: func(shard *perfScanScoreboard) { shard.Languages[0].ChildRunID = "   " },
			want:   "child_run_id",
		},
		{
			name:   "missing_config_digest",
			mutate: func(shard *perfScanScoreboard) { shard.Languages[0].ConfigDigest = "" },
			want:   "config_digest",
		},
		{
			name:   "altered_repetitions_stale_digest",
			mutate: func(shard *perfScanScoreboard) { shard.Config.Reps++ },
			want:   "config_digest",
		},
		{
			name: "mismatched_config_digest",
			mutate: func(shard *perfScanScoreboard) {
				shard.Languages[0].ConfigDigest = strings.Repeat("0", 64)
			},
			want: "config_digest",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shard := perfScanTestShard("go", lockPath, lockSHA, 1, revision)
			authenticate(shard)
			tc.mutate(shard)
			if _, err := reduceOne(t, shard); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("unauthenticated subprocess shard err=%v, want substring %q", err, tc.want)
			}
		})
	}
}
