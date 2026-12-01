package ccore_test

import (
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

type sliceStream struct {
	tokens    []ccore.StreamToken
	eof       ccore.StreamToken
	calls     int
	states    []uint16
	stopAfter int // if > 0, return false after this many calls
}

func (s *sliceStream) NextToken(parseState uint16, _ []uint16, start ccore.Length, cursor uint32, out *ccore.StreamToken) bool {
	s.calls++
	s.states = append(s.states, parseState)
	if s.stopAfter > 0 && s.calls >= s.stopAfter {
		return false
	}
	if int(cursor) < len(s.tokens) {
		*out = s.tokens[cursor]
		return true
	}
	eof := s.eof
	if eof.StartByte < start.Bytes() {
		eof.StartByte, eof.EndByte = start.Bytes(), start.Bytes()
		eof.StartRow, eof.StartCol = start.Row(), start.Col()
		eof.EndRow, eof.EndCol = start.Row(), start.Col()
	}
	if eof.LookaheadEnd <= eof.EndByte {
		eof.LookaheadEnd = eof.EndByte + 1
	}
	*out = eof
	return true
}

func runWithTimeout(t *testing.T, timeout time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatalf("stream parse timed out after %v", timeout)
	}
}

func jsonSym(t *testing.T, tables *ccore.Tables, name string) ccore.Symbol {
	t.Helper()
	for i, n := range tables.Names {
		if n == name && uint32(i) < tables.TokenCount {
			return ccore.Symbol(i)
		}
	}
	t.Fatalf("symbol %q not found in tables", name)
	return 0
}

func lexAllJSONTokens(t *testing.T, tables *ccore.Tables, src []byte) ([]ccore.StreamToken, ccore.StreamToken) {
	t.Helper()
	p, err := ccore.NewParser(ccore.Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	rec := &recordingScan{inner: ccore.NewTableScan(tables, src)}
	tr, stop := p.ParseWithScan(src, nil, rec)
	if stop != "" || tr == nil {
		t.Fatalf("ParseWithScan failed: stop=%q", stop)
	}
	tr.Release()
	var out []ccore.StreamToken
	var eof ccore.StreamToken
	hasEOF := false
	for _, r := range rec.log {
		if !r.ok {
			continue
		}
		if r.tok.Symbol == 0 && !r.tok.BuiltinEnd {
			if r.pos >= len(src) {
				eof = ccore.StreamToken{Token: r.tok}
				eof.StartByte, eof.EndByte = uint32(len(src)), uint32(len(src))
				eof.StartRow, eof.StartCol = r.row, r.col
				eof.EndRow, eof.EndCol = r.row, r.col
				eof.LookaheadEnd = uint32(len(src)) + 1
				hasEOF = true
			}
			continue
		}
		out = append(out, ccore.StreamToken{Token: r.tok})
	}
	if !hasEOF {
		var row, col uint32
		for _, b := range src {
			if b == '\n' {
				row++
				col = 0
			} else {
				col++
			}
		}
		eof = ccore.StreamToken{
			Token: ccore.Token{
				Symbol:       0,
				StartByte:    uint32(len(src)),
				EndByte:      uint32(len(src)),
				StartRow:     row,
				StartCol:     col,
				EndRow:       row,
				EndCol:       col,
				LookaheadEnd: uint32(len(src)) + 1,
			},
		}
	}
	return out, eof
}

func TestTokenStreamEmptyAndNoFinalNewline(t *testing.T) {
	goldens := loadGoldens(t)
	tables := goldens[0].Tables

	for _, tc := range []struct {
		name string
		src  []byte
	}{
		{"empty_input", []byte("")},
		{"no_final_newline", []byte(`{"a":1,"b":[true,false,null]}`)},
		{"multiline_no_final_newline", []byte("{\n  \"k\": 42\n}")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runWithTimeout(t, 2*time.Second, func() {
				p, err := ccore.NewParser(ccore.Config{Tables: tables})
				if err != nil {
					t.Fatal(err)
				}
				wantTree, wantStop := p.Parse(tc.src)
				if wantStop != "" || wantTree == nil {
					t.Fatalf("Parse failed: stop=%q", wantStop)
				}
				defer wantTree.Release()
				wantDigest := p.Digest(wantTree)
				wantHash, wantLines := p.Records(wantTree, nil)

				tokens, eof := lexAllJSONTokens(t, tables, tc.src)
				stream := &sliceStream{tokens: tokens, eof: eof}
				gotTree, gotStop := p.ParseWithStream(tc.src, stream)
				if gotStop != "" || gotTree == nil {
					t.Fatalf("ParseWithStream failed: stop=%q", gotStop)
				}
				defer gotTree.Release()
				if stream.calls == 0 {
					t.Fatal("stream NextToken was never called")
				}
				if got := p.Digest(gotTree); got != wantDigest {
					t.Fatalf("digest mismatch: got %s, want %s", got, wantDigest)
				}
				gotHash, gotLines := p.Records(gotTree, nil)
				if gotHash != wantHash || gotLines != wantLines {
					t.Fatalf("records mismatch: got (%016x, %d), want (%016x, %d)", gotHash, gotLines, wantHash, wantLines)
				}
			})
		})
	}
}

func TestTokenStreamInvalidLookaheadAndRecovery(t *testing.T) {
	tables := loadGoldens(t)[0].Tables
	lbrace := jsonSym(t, tables, "{")
	comma := jsonSym(t, tables, ",")
	rbrace := jsonSym(t, tables, "}")
	number := jsonSym(t, tables, "number")

	t.Run("invalid_lookahead_recovers_with_error", func(t *testing.T) {
		runWithTimeout(t, 2*time.Second, func() {
			// Source text is valid JSON `[1]`, but the caller stream supplies
			// `{ , }` so we prove the core consumes the stream instead of the DFA.
			src := []byte("[1]")
			stream := &sliceStream{
				tokens: []ccore.StreamToken{
					{Token: ccore.Token{Symbol: lbrace, StartByte: 0, EndByte: 1, StartCol: 0, EndCol: 1}},
					{Token: ccore.Token{Symbol: comma, StartByte: 1, EndByte: 2, StartCol: 1, EndCol: 2}},
					{Token: ccore.Token{Symbol: rbrace, StartByte: 2, EndByte: 3, StartCol: 2, EndCol: 3}},
				},
				eof: ccore.StreamToken{Token: ccore.Token{Symbol: 0, StartByte: 3, EndByte: 3, StartCol: 3, EndCol: 3}},
			}
			p, err := ccore.NewParser(ccore.Config{Tables: tables})
			if err != nil {
				t.Fatal(err)
			}
			tr, stop := p.ParseWithStream(src, stream)
			if stop != "" || tr == nil {
				t.Fatalf("ParseWithStream failed: stop=%q", stop)
			}
			defer tr.Release()
			if stream.calls == 0 {
				t.Fatal("stream was never called")
			}
			if tr.Reader().ErrorCost(tr.Root()) == 0 {
				t.Fatal("expected error cost > 0 for invalid stream tokens")
			}
			if got := p.RootEnd(tr); got != 3 {
				t.Fatalf("RootEnd = %d, want 3", got)
			}
		})
	})

	t.Run("special_tokens_missing_error_outofrange_nolookahead", func(t *testing.T) {
		runWithTimeout(t, 2*time.Second, func() {
			src := []byte("1234")
			stream := &sliceStream{
				tokens: []ccore.StreamToken{
					{Token: ccore.Token{Symbol: number, StartByte: 0, EndByte: 1, StartCol: 0, EndCol: 1}},
					{Token: ccore.Token{Symbol: ccore.Symbol(9999), StartByte: 1, EndByte: 2, StartCol: 1, EndCol: 2}}, // out-of-range -> error leaf
					{Token: ccore.Token{Symbol: comma, StartByte: 2, EndByte: 2, StartCol: 2, EndCol: 2}, Missing: true},
					{Token: ccore.Token{Symbol: 0, StartByte: 2, EndByte: 2, StartCol: 2, EndCol: 2}, NoLookahead: true},
					{Token: ccore.Token{Symbol: 65535, StartByte: 2, EndByte: 4, StartCol: 2, EndCol: 4}, Error: true},
				},
				eof: ccore.StreamToken{Token: ccore.Token{Symbol: 0, StartByte: 4, EndByte: 4, StartCol: 4, EndCol: 4}},
			}
			p, err := ccore.NewParser(ccore.Config{Tables: tables})
			if err != nil {
				t.Fatal(err)
			}
			tr, stop := p.ParseWithStream(src, stream)
			if stop != "" || tr == nil {
				t.Fatalf("ParseWithStream failed: stop=%q", stop)
			}
			defer tr.Release()
			if tr.Reader().ErrorCost(tr.Root()) == 0 {
				t.Fatal("expected error tree for error/out-of-range stream tokens")
			}
			if got := p.RootEnd(tr); got != 4 {
				t.Fatalf("RootEnd = %d, want 4", got)
			}
		})
	})

	t.Run("nolookahead_in_eof_reducible_state_does_not_reduce_early", func(t *testing.T) {
		runWithTimeout(t, 2*time.Second, func() {
			// JSON start state 1 has an EOF-reduce action (empty document). A
			// synthetic NoLookahead marker delivered in an ordinary lex state
			// (mode.LexState != 0xFFFF) must be skipped rather than triggering
			// an early empty-document reduction (mirrors Lua leading comment).
			src := []byte("42")
			stream := &sliceStream{
				tokens: []ccore.StreamToken{
					{Token: ccore.Token{Symbol: 0, StartByte: 0, EndByte: 0}, NoLookahead: true},
					{Token: ccore.Token{Symbol: number, StartByte: 0, EndByte: 2, EndCol: 2}},
				},
				eof: ccore.StreamToken{Token: ccore.Token{Symbol: 0, StartByte: 2, EndByte: 2, StartCol: 2, EndCol: 2}},
			}
			p, err := ccore.NewParser(ccore.Config{Tables: tables})
			if err != nil {
				t.Fatal(err)
			}
			tr, stop := p.ParseWithStream(src, stream)
			if stop != "" || tr == nil {
				t.Fatalf("ParseWithStream failed: stop=%q", stop)
			}
			defer tr.Release()
			if tr.Reader().ErrorCost(tr.Root()) != 0 {
				t.Fatalf("expected clean parse after skipped NoLookahead, got errorCost=%d", tr.Reader().ErrorCost(tr.Root()))
			}
			if got := p.RootEnd(tr); got != 2 {
				t.Fatalf("RootEnd = %d, want 2", got)
			}
		})
	})

	t.Run("consecutive_zero_width_tokens_advance_cursor_without_looping", func(t *testing.T) {
		runWithTimeout(t, 2*time.Second, func() {
			// Emit multiple zero-width tokens at byte 0 followed by a valid number.
			src := []byte("1")
			stream := &sliceStream{
				tokens: []ccore.StreamToken{
					{Token: ccore.Token{Symbol: comma, StartByte: 0, EndByte: 0}},
					{Token: ccore.Token{Symbol: comma, StartByte: 0, EndByte: 0}},
					{Token: ccore.Token{Symbol: number, StartByte: 0, EndByte: 1, EndCol: 1}},
				},
				eof: ccore.StreamToken{Token: ccore.Token{Symbol: 0, StartByte: 1, EndByte: 1, StartCol: 1, EndCol: 1}},
			}
			p, err := ccore.NewParser(ccore.Config{Tables: tables})
			if err != nil {
				t.Fatal(err)
			}
			tr, stop := p.ParseWithStream(src, stream)
			if stop != "" || tr == nil {
				t.Fatalf("ParseWithStream failed: stop=%q", stop)
			}
			defer tr.Release()
			if got := p.RootEnd(tr); got != 1 {
				t.Fatalf("RootEnd = %d, want 1", got)
			}
		})
	})

	t.Run("stop_on_false_and_included_ranges", func(t *testing.T) {
		runWithTimeout(t, 2*time.Second, func() {
			src := []byte("xx[1]yy")
			p, err := ccore.NewParser(ccore.Config{Tables: tables})
			if err != nil {
				t.Fatal(err)
			}
			// Returning false from NextToken stops cleanly.
			stopStream := &sliceStream{stopAfter: 1}
			tr, stop := p.ParseWithStream(src, stopStream)
			if tr != nil || stop == "" {
				if tr != nil {
					tr.Release()
				}
				t.Fatalf("expected stopped parse, got tree=%v stop=%q", tr, stop)
			}
			// Invalid ranges fail closed.
			badRanges := []ccore.Range{{StartByte: 5, EndByte: 2}}
			tr, stop = p.ParseWithIncludedStream(src, badRanges, &sliceStream{})
			if tr != nil || stop != "invalid included ranges" {
				if tr != nil {
					tr.Release()
				}
				t.Fatalf("expected invalid included ranges stop, got tree=%v stop=%q", tr, stop)
			}
			// Valid included ranges store ranges on the resulting tree.
			lbrack := jsonSym(t, tables, "[")
			rbrack := jsonSym(t, tables, "]")
			ranges := []ccore.Range{{StartByte: 2, EndByte: 5, StartCol: 2, EndCol: 5}}
			stream := &sliceStream{
				tokens: []ccore.StreamToken{
					{Token: ccore.Token{Symbol: lbrack, StartByte: 2, EndByte: 3, StartCol: 2, EndCol: 3}},
					{Token: ccore.Token{Symbol: number, StartByte: 3, EndByte: 4, StartCol: 3, EndCol: 4}},
					{Token: ccore.Token{Symbol: rbrack, StartByte: 4, EndByte: 5, StartCol: 4, EndCol: 5}},
				},
				eof: ccore.StreamToken{Token: ccore.Token{Symbol: 0, StartByte: 5, EndByte: 5, StartCol: 5, EndCol: 5}},
			}
			tr, stop = p.ParseWithIncludedStream(src, ranges, stream)
			if stop != "" || tr == nil {
				t.Fatalf("ParseWithIncludedStream failed: stop=%q", stop)
			}
			defer tr.Release()
			if got := tr.IncludedRanges(); len(got) != 1 || got[0].StartByte != 2 || got[0].EndByte != 5 {
				t.Fatalf("IncludedRanges = %+v, want [2..5]", got)
			}
		})
	})
}
