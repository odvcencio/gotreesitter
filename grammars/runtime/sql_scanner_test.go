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
	scanner := sqlExternalScanner{}.ExternalScannerForLanguage(SqlLanguage()).(sqlExternalScanner)
	buf := make([]byte, 4096)

	for _, tag := range []string{"", "$$", "$named_42$", "$" + strings.Repeat("x", sqlMaxDollarTagBytes-2) + "$"} {
		t.Run(checkpointTagName(tag), func(t *testing.T) {
			original := &sqlScannerState{started: tag != "", tag: []byte(tag)}
			n := scanner.Serialize(original, buf)
			if n == 0 {
				t.Fatalf("reachable scanner state %q was not checkpointable", tag)
			}
			restored := &sqlScannerState{started: true, tag: []byte("$stale$")}
			scanner.Deserialize(restored, buf[:n])
			if string(restored.tag) != tag || restored.started != (tag != "") {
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
	if n := (sqlExternalScanner{}).Serialize(&sqlScannerState{started: true, tag: []byte(tooLongTag)}, buf); n != 0 {
		t.Fatalf("uncheckpointable scanner state serialized as %d bytes, want absent checkpoint", n)
	}
}

func TestSQLScannerFailedClosePreservesCheckpointState(t *testing.T) {
	scanner := sqlExternalScanner{}
	state := &sqlScannerState{started: true, tag: []byte("$wanted$")}
	valid := make([]bool, sqlTokDollarTagEnd+1)
	valid[sqlTokDollarTagEnd] = true
	if scanner.Scan(state, newSQLExternalLexer([]byte("$other$"), 0, 0, 0), valid) {
		t.Fatal("mismatched close tag scanned successfully")
	}
	if string(state.tag) != "$wanted$" || !state.started {
		t.Fatalf("failed scan mutated tag to %q", state.tag)
	}
}

// TestSQLScannerReportsTheSymbolsOfItsLanguage: a scanner that is bound to another SQL grammar
// than the built-in one reports the symbols of that grammar.
func TestSQLScannerReportsTheSymbolsOfItsLanguage(t *testing.T) {
	lang := &gotreesitter.Language{ExternalSymbols: []gotreesitter.Symbol{7, 8, 9}}
	bound := sqlExternalScanner{}.ExternalScannerForLanguage(lang)
	state := bound.Create()
	for token, source := range []string{
		sqlTokDollarTagStart: "$tag$",
		sqlTokContent:        "text$tag$",
		sqlTokDollarTagEnd:   "$tag$",
	} {
		valid := make([]bool, sqlTokDollarTagEnd+1)
		valid[token] = true
		if got := portScanAt(bound, state, source, 0, valid); !got.ok || got.sym != lang.ExternalSymbols[token] {
			t.Errorf("token %d in %q: found %v with symbol %d, want symbol %d", token, source, got.ok, got.sym, lang.ExternalSymbols[token])
		}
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
	wantBytes, err := hex.DecodeString("538645defd6b05cecc715f7677b22e391f6dd387d2bd35902523abfba186565d")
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
