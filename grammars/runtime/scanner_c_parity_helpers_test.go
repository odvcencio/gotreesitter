package grammarruntime

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

// These helpers drive an external scanner port through a real ExternalLexer
// without cgo, so the tests named *_c_parity_test.go can pin what the pinned C
// scanner does (the C file and line is named in each test comment).

func newPortParityLexer(source []byte, pos int, row, col uint32) *gotreesitter.ExternalLexer {
	return scanner.NewHostLexer[*gotreesitter.ExternalLexer](source, pos, row, col)
}

func portParityLexerToken(l *gotreesitter.ExternalLexer) (gotreesitter.Token, bool) {
	res, ok := scanner.ResultOf(l)
	if !ok {
		return gotreesitter.Token{}, false
	}
	return gotreesitter.Token{
		Symbol:     gotreesitter.Symbol(res.Symbol),
		Text:       string(res.Text),
		StartByte:  res.StartByte,
		EndByte:    res.EndByte,
		StartPoint: gotreesitter.Point{Row: res.StartPoint.Row, Column: res.StartPoint.Column},
		EndPoint:   gotreesitter.Point{Row: res.EndPoint.Row, Column: res.EndPoint.Column},
	}, true
}

// portScanResult is the outcome of one Scan call. Every observation is taken
// through internal/scanner.SnapshotOf without calling a method that records a
// read or a column use, so that taking it does not change what a later
// observation shows.
type portScanResult struct {
	ok        bool                // value returned by Scan
	hasTok    bool                // the lexer holds a result token
	sym       gotreesitter.Symbol // result symbol
	start     uint32              // token start byte
	end       uint32              // token end byte
	pos       int                 // byte cursor after the scan
	row       uint32              // row of the cursor
	col       uint32              // column of the cursor (bytes from the line start)
	frontier  uint32              // farthest byte the scan examined (read frontier)
	gotColumn bool                // the scan asked for the column

	// The scan's read observer (the lexer's readFrontier, installed by
	// portInstallObserver before the scan): the farthest byte examined by any read
	// during the scan, not only by the last one.
	readLookahead, readExamined uint32
	readNonlocal                bool

	// What Serialize returned after the scan and the buffer it was given (a
	// sentinel-filled buffer, so a write anywhere inside it shows).
	stateLen int
	state    string
}

// portInstallObserver is a no-op now that ExternalLexer tracks lookaheadEndByte
// directly without the legacy readFrontier observer.
func portInstallObserver(*gotreesitter.ExternalLexer) {}

// portObserve reads the lexer's state after a scan without side effects.
func portObserve(lexer *gotreesitter.ExternalLexer, ok bool) portScanResult {
	snap := scanner.SnapshotOf(lexer)
	r := portScanResult{
		ok:        ok,
		pos:       snap.Pos,
		row:       snap.Point.Row,
		col:       snap.Point.Column,
		gotColumn: snap.DidGetColumn,
		frontier:  snap.LookaheadEndByte,
	}
	if tok, has := scanner.ResultOf(lexer); has {
		r.hasTok, r.sym, r.start, r.end = true, gotreesitter.Symbol(tok.Symbol), tok.StartByte, tok.EndByte
	}
	return r
}

// portScanAt runs one Scan of scanner on src starting at byte offset pos (row and
// column are those of the offset in src).
func portScanAt(sc gotreesitter.ExternalScanner, payload any, src string, pos int, valid []bool) portScanResult {
	row, col := uint32(0), uint32(0)
	for i := 0; i < pos; i++ {
		if src[i] == '\n' {
			row, col = row+1, 0
		} else {
			col++
		}
	}
	lexer := newPortParityLexer([]byte(src), pos, row, col)
	ok := sc.Scan(payload, lexer, valid)
	return portObserve(lexer, ok)
}

// portScan runs one Scan of scanner on src from byte 0.
func portScan(sc gotreesitter.ExternalScanner, payload any, src string, valid []bool) portScanResult {
	return portScanAt(sc, payload, src, 0, valid)
}

// portWantScan fails the test unless got has the wanted return value and, when
// the scan succeeds, a token with the wanted symbol and end.
func portWantScan(t *testing.T, name string, got portScanResult, ok bool, sym gotreesitter.Symbol, end uint32) {
	t.Helper()
	if got.ok != ok {
		t.Errorf("%s: Scan returned %v, want %v", name, got.ok, ok)
		return
	}
	if !ok {
		return
	}
	if !got.hasTok || got.sym != sym || got.end != end {
		t.Errorf("%s: token = {has:%v sym:%d end:%d}, want {sym:%d end:%d}", name, got.hasTok, got.sym, got.end, sym, end)
	}
}
