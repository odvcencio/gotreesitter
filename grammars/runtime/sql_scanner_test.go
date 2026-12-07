//go:build !grammar_subset || grammar_subset_sql

package grammarruntime

import (
	"encoding/hex"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

func TestSQLScannerCheckpointRoundTrip(t *testing.T) {
	scanner := SqlExternalScanner{}.ExternalScannerForLanguage(SqlLanguage()).(SqlExternalScanner)
	buf := make([]byte, 4096)

	for _, tag := range []string{"", "$$", "$named_42$", "$" + strings.Repeat("x", sqlMaxDollarTagBytes-2) + "$"} {
		t.Run(checkpointTagName(tag), func(t *testing.T) {
			original := &sqlScannerState{started: tag != "", tag: tag}
			n := scanner.Serialize(original, buf)
			if n == 0 {
				t.Fatalf("reachable scanner state %q was not checkpointable", tag)
			}
			restored := &sqlScannerState{started: true, tag: "$stale$"}
			scanner.Deserialize(restored, buf[:n])
			if restored.tag != tag || restored.started != (tag != "") {
				t.Fatalf("checkpoint round trip tag = %q, want %q", restored.tag, tag)
			}
		})
	}
}

func TestSQLScannerAcceptsUncheckpointableDollarTagForFullParse(t *testing.T) {
	maxTag := "$" + strings.Repeat("x", sqlMaxDollarTagBytes-2) + "$"
	tooLongTag := "$" + strings.Repeat("x", sqlMaxDollarTagBytes-1) + "$"

	if tag, ok := scanSqlDollarTag(newSQLExternalLexer([]byte(maxTag), 0, 0, 0), false); !ok || tag != maxTag {
		t.Fatalf("maximum checkpointable tag was rejected: len=%d ok=%v", len(tag), ok)
	}
	if tag, ok := scanSqlDollarTag(newSQLExternalLexer([]byte(tooLongTag), 0, 0, 0), false); !ok || tag != tooLongTag {
		t.Fatalf("valid uncheckpointable tag was rejected: len=%d ok=%v", len(tag), ok)
	}
	buf := make([]byte, 4096)
	if n := (SqlExternalScanner{}).Serialize(&sqlScannerState{started: true, tag: tooLongTag}, buf); n != 0 {
		t.Fatalf("uncheckpointable scanner state serialized as %d bytes, want absent checkpoint", n)
	}
}

func TestSQLScannerFailedClosePreservesCheckpointState(t *testing.T) {
	scanner := SqlExternalScanner{}
	state := &sqlScannerState{started: true, tag: "$wanted$"}
	valid := make([]bool, sqlTokDollarTagEnd+1)
	valid[sqlTokDollarTagEnd] = true
	if scanner.Scan(state, newSQLExternalLexer([]byte("$other$"), 0, 0, 0), valid) {
		t.Fatal("mismatched close tag scanned successfully")
	}
	if state.tag != "$wanted$" || !state.started {
		t.Fatalf("failed scan mutated tag to %q", state.tag)
	}
}

func TestSQLScannerSpecAndNativeBlobIdentity(t *testing.T) {
	spec, ok := LookupExternalScannerSpec("sql")
	if !ok {
		t.Fatal("missing SQL external scanner spec")
	}
	if got, want := spec.UpstreamCommit, sqlExternalScannerUpstreamCommit; got != want {
		t.Fatalf("SQL scanner commit = %q, want %q", got, want)
	}
	if got, want := len(spec.SourceFiles), 2; got != want {
		t.Fatalf("SQL scanner source count = %d, want %d", got, want)
	}
	lang := SqlLanguage()
	grammarSum, ok := lang.GrammarBlobSHA256()
	if !ok {
		t.Fatal("native SQL language has no compressed blob identity")
	}
	wantBytes, err := hex.DecodeString("d4d01337d43682166bf207692bd7f8a36724422a127fa729baf4f1a50cce2d4a")
	if err != nil {
		t.Fatalf("decode SQL blob digest: %v", err)
	}
	if string(grammarSum[:]) != string(wantBytes) {
		t.Fatalf("native SQL grammar identity = %x, want %x", grammarSum, wantBytes)
	}
}

func checkpointTagName(tag string) string {
	if tag == "" {
		return "empty"
	}
	if len(tag) == sqlMaxDollarTagBytes {
		return "maximum"
	}
	return tag
}

func newSQLExternalLexer(source []byte, pos int, row, col uint32) *gotreesitter.ExternalLexer {
	return scanner.NewHostLexer[*gotreesitter.ExternalLexer](source, pos, row, col)
}
