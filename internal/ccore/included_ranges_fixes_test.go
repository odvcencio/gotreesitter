package ccore

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

func runTestWithTimeout(t *testing.T, limit time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		t.Fatalf("timed out after %v", limit)
	}
}

// zeroKeywordTables builds a minimal grammar with KeywordCapture=1 (identifier)
// and a keyword DFA matching either the single-state AcceptEOF (beancount/foam)
// or explicit AcceptEnd forms.
func zeroKeywordTables(kwStates []LexDFAState) *Tables {
	// Grammar:
	//   root -> ident
	// Symbols: 0=end, 1=ident, 2=root.
	actions := []ActionEntry{
		{}, // 0: empty
		{Actions: []Action{{Type: ActionShift, State: 2}}},                  // 1: shift ident -> 2
		{Actions: []Action{{Type: ActionReduce, Symbol: 2, ChildCount: 1}}}, // 2: reduce root
		{Actions: []Action{{Type: ActionAccept}}},                           // 3: accept
		{Actions: []Action{{Type: ActionRecover}}},                          // 4: recover
	}
	dense := [][]uint16{
		{4, 4, 0}, // state 0 (error)
		{0, 1, 3}, // state 1 (start): ident->shift 2, root->goto 3
		{2, 0, 0}, // state 2: end->reduce root
		{3, 0, 0}, // state 3: end->accept
	}
	lexStates := []LexDFAState{
		{
			Default: -1, EOF: -1, AcceptEOF: true,
			Trans: []LexTrans{
				{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
				{Lo: '\n', Hi: '\n', Next: 0, Skip: true},
				{Lo: 'a', Hi: 'z', Next: 1},
			},
		},
		{
			Default: -1, EOF: -1, AcceptToken: 1,
			Trans: []LexTrans{{Lo: 'a', Hi: 'z', Next: 1}},
		},
	}
	t := &Tables{
		TokenCount:       2,
		StateCount:       4,
		InitialState:     1,
		DenseLimit:       4,
		Dense:            dense,
		Actions:          actions,
		LexModes:         []LexMode{{Index: 0}, {Index: 0}, {Index: 0}, {Index: 0}},
		Meta:             []SymbolMeta{{}, {Visible: true, Named: true}, {Visible: true, Named: true}},
		Names:            []string{"end", "ident", "root"},
		KeywordCapture:   1,
		LexStates:        lexStates,
		KeywordLexStates: kwStates,
	}
	t.Prepare()
	return t
}

func TestParseWithIncludedScanEmptyRangesMatchWholeSource(t *testing.T) {
	tbl := zeroKeywordTables([]LexDFAState{{AcceptEOF: true, Default: -1, EOF: -1}})
	p, err := NewParser(Config{Tables: tbl})
	if err != nil {
		t.Fatalf("NewParser: %v", err)
	}
	src := []byte("doc")

	whole, stop := p.Parse(src)
	if whole == nil || stop != "" {
		t.Fatalf("Parse(whole source): tree=%v stop=%q", whole, stop)
	}
	var want bytes.Buffer
	_, rows := p.Records(whole, &want)
	whole.Release()
	if rows == 0 || want.Len() == 0 {
		t.Fatal("whole-source control produced no subtree records")
	}

	for _, tc := range []struct {
		name   string
		ranges []Range
	}{
		{name: "nil ranges", ranges: nil},
		{name: "non-nil empty ranges", ranges: []Range{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, stop := p.ParseWithIncludedScan(src, nil, tc.ranges, NewTableScan(tbl, src))
			if tree == nil || stop != "" {
				t.Fatalf("ParseWithIncludedScan: tree=%v stop=%q", tree, stop)
			}
			var got bytes.Buffer
			p.Records(tree, &got)
			tree.Release()
			if !bytes.Equal(got.Bytes(), want.Bytes()) {
				t.Fatalf("records differ from whole-source Parse:\n got:\n%s\nwant:\n%s", got.String(), want.String())
			}
		})
	}
}

func TestZeroKeywordCaptureAcceptEnd(t *testing.T) {
	// C/parser.c:653-670 sets is_keyword to the return value of ts_lex_keywords,
	// including when it executes ACCEPT_TOKEN(ts_builtin_sym_end) (symbol 0).
	variants := []struct {
		name     string
		kwStates []LexDFAState
	}{
		{
			name:     "sole_state_accept_eof_blob_form",
			kwStates: []LexDFAState{{AcceptEOF: true, Default: -1, EOF: -1}},
		},
		{
			name:     "sole_state_accept_end",
			kwStates: []LexDFAState{{AcceptEnd: true, Default: -1, EOF: -1}},
		},
		{
			name: "multi_state_accept_end_after_prefix",
			kwStates: []LexDFAState{
				{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'd', Hi: 'd', Next: 1}}},
				{AcceptEnd: true, Default: -1, EOF: -1},
			},
		},
	}

	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			runTestWithTimeout(t, 5*time.Second, func() {
				tbl := zeroKeywordTables(v.kwStates)
				p, err := NewParser(Config{Tables: tbl})
				if err != nil {
					t.Fatalf("NewParser: %v", err)
				}

				// 1. Included-range suffix without final newline.
				src := []byte("xx doc")
				ranges := []Range{{StartByte: 2, StartCol: 2, EndByte: 6, EndCol: 6}}
				tree, stop := p.ParseIncluded(src, ranges)
				if tree == nil || stop != "" {
					t.Fatalf("ParseIncluded(no-newline): tree=%v stop=%q", tree, stop)
				}
				var buf bytes.Buffer
				p.Records(tree, &buf)
				tree.Release()
				if !strings.Contains(buf.String(), "sym=1 vis=1 named=1 extra=0 chg=0 miss=0 kw=1") {
					t.Fatalf("included-range ident leaf missing kw=1:\n%s", buf.String())
				}

				// 2. Full parse without final newline.
				tree, stop = p.Parse([]byte("doc"))
				if tree == nil || stop != "" {
					t.Fatalf("Parse(no-newline): tree=%v stop=%q", tree, stop)
				}
				buf.Reset()
				p.Records(tree, &buf)
				tree.Release()
				if !strings.Contains(buf.String(), "sym=1 vis=1 named=1 extra=0 chg=0 miss=0 kw=1") {
					t.Fatalf("full-parse ident leaf missing kw=1:\n%s", buf.String())
				}

				// 3. Empty input (must terminate cleanly without hanging).
				tree, stop = p.ParseIncluded(nil, []Range{{StartByte: 0, EndByte: 0}})
				if tree == nil || stop != "" {
					t.Fatalf("ParseIncluded(empty): tree=%v stop=%q", tree, stop)
				}
				tree.Release()
			})
		})
	}
}

// utf8BoundaryEOFScanner simulates an external scanner that queries the column
// at included-range EOF (advancing a temporary cursor from line start across a
// split multi-byte UTF-8 rune) and emits a zero-width EOF marker token once.
type utf8BoundaryEOFScanner struct {
	eofSym      Symbol
	suppressEOF bool // variant: decline every scan, emitting no external EOF token
}

func (s *utf8BoundaryEOFScanner) Scan(src []byte, pos int, row, col uint32, prev []byte, valid []bool, buf []byte, out *ExtScan) bool {
	if s.suppressEOF {
		out.LookaheadEnd = uint32(pos) + 1
		return false
	}
	if len(valid) == 0 || !valid[0] || pos < len(src) {
		out.LookaheadEnd = uint32(pos) + 1
		return false
	}
	out.DidGetColumn = true
	out.LookaheadEnd = uint32(pos) + 1
	out.Token = Token{
		Symbol:       s.eofSym,
		StartByte:    uint32(pos),
		EndByte:      uint32(pos),
		StartRow:     row,
		StartCol:     col,
		EndRow:       row,
		EndCol:       col,
		LookaheadEnd: uint32(pos) + 1,
	}
	return true
}

func (s *utf8BoundaryEOFScanner) ScanIncluded(src []byte, cursor ScannerCursor, prev []byte, valid []bool, buf []byte, out *ExtScan) bool {
	// Mirror ExternalLexer.computeIncludedColumn: walk from line start up to
	// goal = cursor.Position().Bytes(), which crosses any split multi-byte rune
	// at the end of the final range and records the resulting cursor frontier.
	pos := cursor.Position()
	lineStart := uint32(0)
	if pos.Bytes() > pos.Col() {
		lineStart = pos.Bytes() - pos.Col()
	}
	walk := cursor.At(NewLength(lineStart, pos.Row(), 0))
	for !walk.EOF() && walk.Position().Bytes() < pos.Bytes() {
		walk.Advance()
	}
	afterCol := walk.Position()
	out.DidGetColumn = true
	out.LookaheadEnd = afterCol.Bytes() + 1
	if s.suppressEOF {
		return false
	}

	if len(valid) == 0 || !valid[0] || !cursor.EOF() {
		return false
	}
	// MarkEnd before returning zero-width token at the cursor's initial pos,
	// matching a scanner that called MarkEnd() before Column().
	end := cursor.MarkEnd()
	out.Token = Token{
		Symbol:       s.eofSym,
		StartByte:    pos.Bytes(),
		EndByte:      end.Bytes(),
		StartRow:     pos.Row(),
		StartCol:     pos.Col(),
		EndRow:       end.Row(),
		EndCol:       end.Col(),
		LookaheadEnd: out.LookaheadEnd,
	}
	return true
}

func (*utf8BoundaryEOFScanner) Close() {}

func utf8BoundaryTables() *Tables {
	// Grammar:
	//   root -> word ext_eof
	// Symbols: 0=end, 1=word, 2=ext_eof, 3=root.
	actions := []ActionEntry{
		{}, // 0
		{Actions: []Action{{Type: ActionShift, State: 2}}},                  // 1: shift word -> 2
		{Actions: []Action{{Type: ActionShift, State: 3}}},                  // 2: shift ext_eof -> 3
		{Actions: []Action{{Type: ActionReduce, Symbol: 3, ChildCount: 2}}}, // 3: reduce root
		{Actions: []Action{{Type: ActionAccept}}},                           // 4: accept
		{Actions: []Action{{Type: ActionRecover}}},                          // 5: recover
	}
	dense := [][]uint16{
		{5, 5, 5, 0}, // state 0 (error)
		{0, 1, 0, 4}, // state 1 (start): word->shift 2, root->goto 4
		{0, 0, 2, 0}, // state 2: ext_eof->shift 3
		{3, 0, 0, 0}, // state 3: end->reduce root
		{4, 0, 0, 0}, // state 4: end->accept
	}
	lexStates := []LexDFAState{
		{
			Default: -1, EOF: -1, AcceptEOF: true,
			Trans: []LexTrans{
				{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
				{Lo: 'a', Hi: 0x10FFFF, Next: 1},
			},
		},
		{
			Default: -1, EOF: -1, AcceptToken: 1,
			Trans: []LexTrans{{Lo: 'a', Hi: 0x10FFFF, Next: 1}},
		},
	}
	t := &Tables{
		TokenCount:   3,
		StateCount:   5,
		InitialState: 1,
		DenseLimit:   5,
		Dense:        dense,
		Actions:      actions,
		LexModes: []LexMode{
			{LexState: 0, ExternalLexState: 1, Index: 0},
			{LexState: 0, ExternalLexState: 0, Index: 0},
			{LexState: 0, ExternalLexState: 1, Index: 0},
			{LexState: 0, ExternalLexState: 2, Index: 0},
			{LexState: 0, ExternalLexState: 2, Index: 0},
		},
		Meta: []SymbolMeta{
			{},
			{Visible: true, Named: true},
			{Visible: false, Named: true},
			{Visible: true, Named: true},
		},
		Names:             []string{"end", "word", "ext_eof", "root"},
		LexStates:         lexStates,
		ExternalSymbols:   []Symbol{2},
		ExternalLexStates: [][]bool{{false}, {true}, {false}},
	}
	t.Prepare()
	return t
}

// utf8BoundaryRecord is one parsed subtree-record line (see records.go for
// the format): its fields are looked up by name, never by substring, so a
// field value cannot be confused with another field's.
type utf8BoundaryRecord struct {
	line   string
	fields map[string]string
}

func (r utf8BoundaryRecord) intField(key string) (int, error) {
	v, ok := r.fields[key]
	if !ok {
		return 0, fmt.Errorf("missing field %s", key)
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("field %s=%q: %w", key, v, err)
	}
	return n, nil
}

func (r utf8BoundaryRecord) tripleField(key string) ([3]int, error) {
	var out [3]int
	v, ok := r.fields[key]
	if !ok {
		return out, fmt.Errorf("missing field %s", key)
	}
	parts := strings.Split(v, ",")
	if len(parts) != 3 {
		return out, fmt.Errorf("field %s=%q, want three comma-separated integers", key, v)
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return out, fmt.Errorf("field %s=%q: %w", key, v, err)
		}
		out[i] = n
	}
	return out, nil
}

func parseUTF8BoundaryRecords(dump string) ([]utf8BoundaryRecord, error) {
	var out []utf8BoundaryRecord
	for _, line := range strings.Split(dump, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		rec := utf8BoundaryRecord{line: line, fields: map[string]string{}}
		for _, tok := range strings.Fields(line) {
			key, val, found := strings.Cut(tok, "=")
			if !found || key == "" {
				return nil, fmt.Errorf("malformed record field %q in %q", tok, line)
			}
			if _, dup := rec.fields[key]; dup {
				return nil, fmt.Errorf("duplicate field %s in %q", key, line)
			}
			rec.fields[key] = val
		}
		out = append(out, rec)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty record dump")
	}
	return out, nil
}

// checkUTF8BoundaryEOFRecords requires the post-split-UTF-8 EOF records to
// be actually present (C/lexer.c:424-428,459: the reset keeps the position
// past the split rune, so the EOF lookahead end is one past it, la=1). In
// recovery mode (clean=false, the original space fixture) it requires at
// least one matching record of each kind. In clean mode it additionally
// requires exactly one of each, a zero-error-cost root, and the post-rune
// extent at byte 5 reconstructed from the root and word record extents.
func checkUTF8BoundaryEOFRecords(dump string, clean bool) error {
	recs, err := parseUTF8BoundaryRecords(dump)
	if err != nil {
		return err
	}
	mode, eofByte := "recovery", 6 // "a " followed by the four-byte rune
	if clean {
		mode, eofByte = "clean", 5 // "a" followed by the same rune
	}
	leafEnd := 0
	var extTotal, extOK, builtinTotal, builtinOK int
	rootCount, rootCost, rootPadBytes, rootSizeBytes := 0, 0, 0, 0
	wordTotal, wordOK := 0, 0
	for _, rec := range recs {
		sym, err := rec.intField("sym")
		if err != nil {
			return fmt.Errorf("record %q: %w", rec.line, err)
		}
		size, err := rec.tripleField("size")
		if err != nil {
			return fmt.Errorf("record %q: %w", rec.line, err)
		}
		pad, err := rec.tripleField("pad")
		if err != nil {
			return fmt.Errorf("record %q: %w", rec.line, err)
		}
		la, err := rec.intField("la")
		if err != nil {
			return fmt.Errorf("record %q: %w", rec.line, err)
		}
		n, err := rec.intField("n")
		if err != nil {
			return fmt.Errorf("record %q: %w", rec.line, err)
		}
		if d, err := rec.intField("d"); err != nil {
			return fmt.Errorf("record %q: %w", rec.line, err)
		} else if d == 0 {
			rootCount++
			rootCost, err = rec.intField("cost")
			if err != nil {
				return fmt.Errorf("record %q: %w", rec.line, err)
			}
			rootPadBytes, rootSizeBytes = pad[0], size[0]
		}
		// Records are in tree order. Only leaves advance the input.
		if n == 0 {
			leafEnd += pad[0] + size[0]
			if (sym == 2 || sym == 0) && leafEnd != eofByte {
				return fmt.Errorf("%s EOF symbol %d at byte %d, want %d", mode, sym, leafEnd, eofByte)
			}
		}
		switch sym {
		case 2:
			extTotal++
			ext, err := rec.intField("ext")
			if err != nil {
				return fmt.Errorf("record %q: %w", rec.line, err)
			}
			miss, err := rec.intField("miss")
			if err != nil {
				return fmt.Errorf("record %q: %w", rec.line, err)
			}
			if ext == 1 && miss == 0 && size == [3]int{} && la == 1 && n == 0 {
				extOK++
			}
		case 0:
			builtinTotal++
			extra, err := rec.intField("extra")
			if err != nil {
				return fmt.Errorf("record %q: %w", rec.line, err)
			}
			if extra == 1 && size == [3]int{} && la == 1 && n == 0 {
				builtinOK++
			}
		case 1:
			wordTotal++
			if pad[0] == 0 && size[0] == 5 && n == 0 {
				wordOK++
			}
		}
	}
	if clean {
		if extTotal != 1 || extOK != 1 {
			return fmt.Errorf("%s dump: %d external EOF (sym=2) records, %d matching leaf sym=2 ext=1 miss=0 size=0 la=1, want exactly 1", mode, extTotal, extOK)
		}
		if builtinTotal != 1 || builtinOK != 1 {
			return fmt.Errorf("%s dump: %d built-in EOF (sym=0) records, %d matching leaf sym=0 extra=1 size=0 la=1, want exactly 1", mode, builtinTotal, builtinOK)
		}
		if rootCount != 1 {
			return fmt.Errorf("%s dump: %d root records, want 1", mode, rootCount)
		}
		if rootCost != 0 {
			return fmt.Errorf("%s dump: root error cost %d, want 0", mode, rootCost)
		}
		if rootPadBytes != 0 || rootSizeBytes != 5 {
			return fmt.Errorf("%s dump: root extent pad=%d size=%d bytes, want pad 0 size 5 (post-rune position at byte 5)", mode, rootPadBytes, rootSizeBytes)
		}
		if wordTotal != 1 || wordOK != 1 {
			return fmt.Errorf("%s dump: %d word (sym=1) records, %d a leaf at offset 0 with a 5-byte extent, want exactly 1", mode, wordTotal, wordOK)
		}
		return nil
	}
	if extOK < 1 {
		return fmt.Errorf("%s dump: no matching external EOF record (leaf sym=2 ext=1 miss=0 size=0 la=1) among %d sym=2 records", mode, extTotal)
	}
	if builtinOK < 1 {
		return fmt.Errorf("%s dump: no matching built-in EOF record (leaf sym=0 extra=1 size=0 la=1) among %d sym=0 records", mode, builtinTotal)
	}
	return nil
}

func TestIncludedRangeUTF8BoundaryLookaheadReset(t *testing.T) {
	// C/lexer.c:424-428 ts_lexer_reset keeps current_position when the parser is
	// already at position.bytes, including when a multi-byte UTF-8 rune crossed
	// the end of the last included range.
	runTestWithTimeout(t, 5*time.Second, func() {
		tbl := utf8BoundaryTables()
		p, err := NewParser(Config{Tables: tbl, Scanner: &utf8BoundaryEOFScanner{eofSym: 2}})
		if err != nil {
			t.Fatalf("NewParser: %v", err)
		}

		// Input without final newline: "a 🚀" where 🚀 is 4 bytes (2..6) and the
		// included range [0, 3) splits 🚀 after its lead byte 0xf0.
		src := []byte("a \xf0\x9f\x9a\x80")
		ranges := []Range{{StartByte: 0, StartRow: 0, StartCol: 0, EndByte: 3, EndRow: 0, EndCol: 3}}
		tree, stop := p.ParseIncluded(src, ranges)
		if tree == nil || stop != "" {
			t.Fatalf("ParseIncluded(split-utf8): tree=%v stop=%q", tree, stop)
		}
		var buf bytes.Buffer
		p.Records(tree, &buf)
		tree.Release()
		dump := buf.String()
		// The original fixture exercises recovery (the space lets the DFA
		// lex a second word), so require positive observation of the
		// post-split EOF records without assuming a clean tree.
		if err := checkUTF8BoundaryEOFRecords(dump, false); err != nil {
			t.Fatalf("split-utf8 recovery dump: %v\nfull dump:\n%s", err, dump)
		}

		// Clean companion: "a" + rocket (bytes 1..5), no space, with
		// [0, 2) splitting the rocket after its lead byte. The word DFA
		// stays in its accepting state across the rocket, so one word
		// consumes the whole rune and both EOF records must be present
		// with la=1 at byte 5.
		cleanSrc := []byte("a\xf0\x9f\x9a\x80")
		cleanRanges := []Range{{StartByte: 0, StartRow: 0, StartCol: 0, EndByte: 2, EndRow: 0, EndCol: 2}}
		tree, stop = p.ParseIncluded(cleanSrc, cleanRanges)
		if tree == nil || stop != "" {
			t.Fatalf("ParseIncluded(clean-split-utf8): tree=%v stop=%q", tree, stop)
		}
		buf.Reset()
		p.Records(tree, &buf)
		tree.Release()
		cleanDump := buf.String()
		if err := checkUTF8BoundaryEOFRecords(cleanDump, true); err != nil {
			t.Fatalf("clean split-utf8 dump: %v\nfull dump:\n%s", err, cleanDump)
		}

		// Negative controls: the coverage helper must reject dumps with a
		// required EOF record removed, an altered lookahead, or no records
		// at all. (The old conditional substring loop accepted all of these
		// whenever the matching line happened to be absent.)
		dropLine := func(dump, marker string) string {
			var kept []string
			for _, line := range strings.Split(strings.TrimSuffix(dump, "\n"), "\n") {
				if !strings.Contains(line, marker) {
					kept = append(kept, line)
				}
			}
			return strings.Join(kept, "\n") + "\n"
		}
		alterExternalEOF := func(dump, old, replacement string) string {
			lines := strings.Split(strings.TrimSuffix(dump, "\n"), "\n")
			for i, line := range lines {
				if strings.Contains(line, "sym=2 ") {
					lines[i] = strings.Replace(line, old, replacement, 1)
					break
				}
			}
			return strings.Join(lines, "\n") + "\n"
		}
		for _, tc := range []struct{ name, dump string }{
			{"missing_external_eof", dropLine(cleanDump, "sym=2 ")},
			{"missing_builtin_eof", dropLine(cleanDump, "sym=0 ")},
			{"empty", ""},
			{"altered_lookahead", alterExternalEOF(cleanDump, "la=1 ", "la=2 ")},
			{"wrong_eof_position", alterExternalEOF(cleanDump, "pad=0,0,0 ", "pad=1,0,1 ")},
		} {
			if err := checkUTF8BoundaryEOFRecords(tc.dump, true); err == nil {
				t.Fatalf("negative control %s accepted by the EOF coverage helper, want rejection\ndump:\n%s", tc.name, tc.dump)
			}
		}

		// A scanner variant that returns no external EOF token must also be
		// rejected, whatever recovery makes of the clean input.
		pNoEOF, err := NewParser(Config{Tables: tbl, Scanner: &utf8BoundaryEOFScanner{eofSym: 2, suppressEOF: true}})
		if err != nil {
			t.Fatalf("NewParser(no-eof-scanner): %v", err)
		}
		noEOFTree, _ := pNoEOF.ParseIncluded(cleanSrc, cleanRanges)
		noEOFDump := ""
		if noEOFTree != nil {
			var nb bytes.Buffer
			pNoEOF.Records(noEOFTree, &nb)
			noEOFDump = nb.String()
			noEOFTree.Release()
		}
		if err := checkUTF8BoundaryEOFRecords(noEOFDump, true); err == nil {
			t.Fatalf("no-external-EOF scanner dump accepted by the EOF coverage helper, want rejection\ndump:\n%s", noEOFDump)
		}

		// Empty input must terminate cleanly.
		tree, stop = p.ParseIncluded(nil, []Range{{StartByte: 0, EndByte: 0}})
		if tree == nil || stop != "" {
			t.Fatalf("ParseIncluded(empty): tree=%v stop=%q", tree, stop)
		}
		tree.Release()
	})
}

func TestResetIncludedCursorBehavior(t *testing.T) {
	// C/lexer.c:424-428: ts_lexer_reset is a no-op when position.bytes matches
	// current_position.bytes, and repositions via ts_lexer_goto otherwise.
	runTestWithTimeout(t, 5*time.Second, func() {
		src := []byte("a \xf0\x9f\x9a\x80")
		ranges := []Range{{StartByte: 0, StartRow: 0, StartCol: 0, EndByte: 3, EndRow: 0, EndCol: 3}}
		p := &Parser{
			src:            src,
			includedRanges: ranges,
		}
		// Consume through the split 4-byte rune so cursor lands at byte 6 > EndByte 3.
		c := p.resetIncludedCursor(Length{})
		for !c.eof() {
			c.advance(c.lookahead())
		}
		p.setIncludedCursor(c)
		if c.pos != (Length{bytes: 6, col: 6}) || c.index != 1 {
			t.Fatalf("after advancing split rune: pos=%+v idx=%d, want pos=6 idx=1", c.pos, c.index)
		}
		// Reset to same byte offset keeps pos=6 (no-op per C/lexer.c:425).
		same := p.resetIncludedCursor(Length{bytes: 6, row: 1, col: 0})
		if same.pos != c.pos || same.index != 1 || !same.eof() {
			t.Fatalf("same-byte reset moved cursor: pos=%+v idx=%d eof=%v", same.pos, same.index, same.eof())
		}
		// Reset to a different byte offset (e.g. jump to EndByte=3) calls goto and clamps at EOF.
		jumped := p.resetIncludedCursor(Length{bytes: 3, col: 3})
		if jumped.pos != (Length{bytes: 3, col: 3}) || jumped.index != 1 || !jumped.eof() {
			t.Fatalf("jump reset at EndByte: pos=%+v idx=%d eof=%v, want pos=3 idx=1 eof=true", jumped.pos, jumped.index, jumped.eof())
		}
		// Subsequent reset back to 6 jumps from 3 != 6 and clamps at last.EndByte=3.
		clamped := p.resetIncludedCursor(Length{bytes: 6, col: 6})
		if clamped.pos != (Length{bytes: 3, col: 3}) || clamped.index != 1 || !clamped.eof() {
			t.Fatalf("clamped jump reset: pos=%+v idx=%d eof=%v, want pos=3 idx=1 eof=true", clamped.pos, clamped.index, clamped.eof())
		}
	})
}

// buildNestedErrorRepeatTree builds a repeat spine whose ancestor compresses
// through a same-symbol repeatDepth==0 intermediate node (child 0 is non-repeat,
// child 1 is an unbalanced 9-leaf ERROR_REPEAT chain), matching apex three_ranges.
func buildNestedErrorRepeatTree(p *Parser) (root, inner Handle) {
	leaf := func(sz uint32) Handle {
		return p.newLeaf(1, Length{bytes: 1, col: 1}, Length{bytes: sz, col: sz}, 1, 0, false, false, false)
	}
	wrap := func(h Handle) Handle {
		return p.newNode(symErrorRepeat, []Handle{h}, 0)
	}
	// Build a left-leaning 9-token ERROR_REPEAT chain (rd=8).
	inner = wrap(leaf(2))
	for i := 1; i < 9; i++ {
		inner = p.newNode(symErrorRepeat, []Handle{inner, wrap(leaf(uint32(2 + i%3)))}, 0)
	}
	// Intermediate ERROR_REPEAT with child 0 != symErrorRepeat -> rd=0,
	// while child 1 == inner has rd=8.
	mid := p.newNode(symErrorRepeat, []Handle{leaf(3), inner}, 0)
	if p.rec(mid).repeatDepth != 0 {
		panic("expected intermediate ERROR_REPEAT to have repeatDepth==0")
	}
	// Outer ERROR_REPEAT spine: grand=[wrap, leaf] (rd=1), a2=[grand, mid, wrap]
	// (rd=2), a3=[a2, wrap] (rd=3, delta=2, i=1). Compressing (a3, a2, grand)
	// moves leaf into a2[0], dropping a2.repeatDepth to 0 while leaving mid
	// (sym=ERROR_REPEAT) as a2[1], so compress sets zeroHasSymChild=true.
	// The outer walk then descends a3 -> grand -> a2 -> mid -> inner (balancing
	// inner once to rd=4); without the visited guard, repeats balances inner a
	// second time (rd=4 -> rd=5).
	grand := p.newNode(symErrorRepeat, []Handle{wrap(leaf(2)), leaf(2)}, 0)
	a2 := p.newNode(symErrorRepeat, []Handle{grand, mid, wrap(leaf(2))}, 0)
	a3 := p.newNode(symErrorRepeat, []Handle{a2, wrap(leaf(2))}, 0)
	return p.newErrorNode([]Handle{a3}, true), inner
}

func TestBalanceDoesNotDoubleCompressNestedRepeatRoot(t *testing.T) {
	runTestWithTimeout(t, 5*time.Second, func() {
		for _, incremental := range []bool{false, true} {
			name := "fresh"
			if incremental {
				name = "incremental"
			}
			t.Run(name, func(t *testing.T) {
				makeParser := func() (*Parser, Handle) {
					p := &Parser{t: &Tables{
						TokenCount: 2,
						Meta:       []SymbolMeta{{}, {Visible: true, Named: true}},
						Names:      []string{"end", "tok"},
					}}
					p.Store = newStoreCore().view()
					p.beginParse(!incremental)
					root, inner := buildNestedErrorRepeatTree(p)
					p.finished = root
					return p, inner
				}

				// Fast path (p.progress == nil): collects repeats in findMulti.
				fast, fastInner := makeParser()
				if !fast.balance() {
					t.Fatal("fast balance returned false")
				}
				// Reference full-tree DFS path (C/parser.c:1919-1974): forces the
				// full stack walk by attaching a no-op progress callback.
				ref, refInner := makeParser()
				ref.progress = func(uint32, bool) bool { return true }
				if !ref.balance() {
					t.Fatal("reference balance returned false")
				}

				if got, want := fast.repeatDepth(fastInner), ref.repeatDepth(refInner); got != want || want != 4 {
					t.Fatalf("inner ERROR_REPEAT repeatDepth = %d, want %d (ref=%d)", got, 4, want)
				}
				var fastBuf, refBuf bytes.Buffer
				fh, fn := fast.records(fast.finished, &fastBuf)
				rh, rn := ref.records(ref.finished, &refBuf)
				if fh != rh || fn != rn {
					t.Fatalf("fast balance records (%x/%d) != reference (%x/%d)\nFAST:\n%s\nREF:\n%s",
						fh, fn, rh, rn, fastBuf.String(), refBuf.String())
				}
				// Verify no stale heapMark flags remain on new records.
				if incremental {
					var check func(Handle)
					check = func(h Handle) {
						if h == 0 || h&1 != 0 {
							return
						}
						r := fast.rec(h)
						if r.flags&heapMark != 0 {
							t.Fatalf("stale heapMark left on handle %d", h)
						}
						for _, k := range fast.children(h) {
							check(k)
						}
					}
					check(fast.finished)
				}
			})
		}
	})
}
