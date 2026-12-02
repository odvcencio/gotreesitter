//go:build cgo && treesitter_c_parity

package cgoharness

// D18 #6 C-lex-log replay gate: extract the exact leaf token stream produced by
// pinned C for representative grammars (json, python, c, typescript), replay it
// through gotreesitter.Parser.ParseWithTokenSource as an ordinary caller
// TokenSource (not table-v1), and assert exact visible-tree and subtree-record
// equality with pinned C plus fail-closed detection when a token is corrupted.

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind/bindtest"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

type cReplayTokenSource struct {
	tokens []g.Token
	eof    g.Token
	idx    int
	nexts  int
	closes int
}

func (s *cReplayTokenSource) Next() g.Token {
	s.nexts++
	if s.idx < len(s.tokens) {
		tok := s.tokens[s.idx]
		s.idx++
		return tok
	}
	return s.eof
}

func (s *cReplayTokenSource) SkipToByte(offset uint32) g.Token {
	for s.idx < len(s.tokens) && s.tokens[s.idx].EndByte < offset {
		s.idx++
	}
	return s.Next()
}

func (s *cReplayTokenSource) Close() {
	s.closes++
}

type ccoreRecLen struct {
	bytes, row, col uint32
}

func parseRecLen(s string) (ccoreRecLen, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 3 {
		return ccoreRecLen{}, fmt.Errorf("bad length %q", s)
	}
	b, err := strconv.ParseUint(parts[0], 10, 32)
	if err != nil {
		return ccoreRecLen{}, err
	}
	r, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil {
		return ccoreRecLen{}, err
	}
	c, err := strconv.ParseUint(parts[2], 10, 32)
	if err != nil {
		return ccoreRecLen{}, err
	}
	return ccoreRecLen{bytes: uint32(b), row: uint32(r), col: uint32(c)}, nil
}

func addRecLen(a, b ccoreRecLen) ccoreRecLen {
	out := ccoreRecLen{bytes: a.bytes + b.bytes}
	if b.row == 0 {
		out.row = a.row
		out.col = a.col + b.col
	} else {
		out.row = a.row + b.row
		out.col = b.col
	}
	return out
}

// extractCLeafStream dumps pinned C's subtree records and reconstructs the
// exact sequence of leaf tokens (in pre-order, with exact byte/point spans,
// external-token bit, and missing bit) plus the EOF token at root end.
func extractCLeafStream(t testing.TB, cTree *sitter.Tree, src []byte) (tokens []g.Token, eof g.Token, cLines []string) {
	t.Helper()
	dumpPath := filepath.Join(t.TempDir(), "c_records.txt")
	_, lineCount, rc := corecords.Hash(cTree, dumpPath)
	if rc != 0 || lineCount == 0 {
		t.Fatalf("corecords.Hash failed: rc=%d lines=%d", rc, lineCount)
	}
	cLines = ccoreRecRead(dumpPath)
	if uint64(len(cLines)) != lineCount {
		t.Fatalf("read %d record lines, want %d", len(cLines), lineCount)
	}
	var pos ccoreRecLen
	for i, line := range cLines {
		f := ccoreRecFields(line)
		n, err := strconv.ParseUint(f["n"], 10, 32)
		if err != nil {
			t.Fatalf("line %d: bad child count %q: %v", i, f["n"], err)
		}
		if n != 0 {
			continue
		}
		sym, err := strconv.ParseUint(f["sym"], 10, 16)
		if err != nil {
			t.Fatalf("line %d: bad sym %q: %v", i, f["sym"], err)
		}
		pad, err := parseRecLen(f["pad"])
		if err != nil {
			t.Fatalf("line %d: bad pad: %v", i, err)
		}
		size, err := parseRecLen(f["size"])
		if err != nil {
			t.Fatalf("line %d: bad size: %v", i, err)
		}
		start := addRecLen(pos, pad)
		end := addRecLen(start, size)
		pos = end
		// Root-only empty tree (e.g. empty input with zero leaves) has sym == 0
		// or a visible root node with n=0; only emit genuine leaf tokens (sym != 0
		// or error/missing tokens, skipping synthetic root-level empty EOF nodes).
		if i == 0 && size.bytes == 0 && pad.bytes == 0 && f["vis"] == "1" && f["miss"] != "1" {
			continue
		}
		var text string
		if int(start.bytes) <= int(end.bytes) && int(end.bytes) <= len(src) {
			text = string(src[start.bytes:end.bytes])
		}
		tokens = append(tokens, g.Token{
			Symbol:               g.Symbol(sym),
			Text:                 text,
			StartByte:            start.bytes,
			EndByte:              end.bytes,
			StartPoint:           g.Point{Row: start.row, Column: start.col},
			EndPoint:             g.Point{Row: end.row, Column: end.col},
			Missing:              f["miss"] == "1",
			ExternalScannerToken: f["ext"] == "1",
		})
	}
	eofPos := pos
	if int(eofPos.bytes) < len(src) {
		// Trailing whitespace/EOF padding beyond the last non-EOF leaf.
		rootF := ccoreRecFields(cLines[0])
		rPad, err1 := parseRecLen(rootF["pad"])
		rSize, err2 := parseRecLen(rootF["size"])
		if err1 == nil && err2 == nil {
			rootEnd := addRecLen(rPad, rSize)
			if rootEnd.bytes > eofPos.bytes {
				eofPos = rootEnd
			}
		}
	}
	eof = g.Token{
		Symbol:     0,
		StartByte:  eofPos.bytes,
		EndByte:    eofPos.bytes,
		StartPoint: g.Point{Row: eofPos.row, Column: eofPos.col},
		EndPoint:   g.Point{Row: eofPos.row, Column: eofPos.col},
	}
	return tokens, eof, cLines
}

// structuralRecordKeys are every subtree-record field determined by the parser
// tables, grammar rules, and token spans (everything except lexer-private
// metadata la/kw/extchg/col and inline storage bit inl, which are not part of
// the exported gotreesitter.Token struct).
var structuralRecordKeys = []string{
	"d", "sym", "vis", "named", "extra", "chg", "miss", "fl", "fr", "ext",
	"st", "pad", "size", "cost", "n",
	"vc", "nc", "vd", "dp", "rd", "prod", "fls", "flst",
}

// compareStreamSubtreeRecords compares pinned C's subtree records with Go
// core's CompactRecords line-by-line on every structural/parser-state field.
//
// One exact C-cache nuance is tracked separately without weakening the check:
// when C shifts a zero-width leaf and the next state has the exact same LexMode
// and accepts the same zero-width symbol at the same byte offset, C's 1-token
// cache (C/parser.c:703 ts_parser__get_cached_token) reuses the first leaf with
// its earlier parseState instead of re-lexing. A TokenStream advances its
// stream cursor on every shift and reads the second token in the new parseState,
// stamping the new state (C/parser.c:663). We allow st to differ ONLY when all
// six conditions hold: both lines are zero-width leaves with zero padding,
// immediately following a zero-width leaf of the exact same symbol, every other
// structural field matches, and gl.LexModes[cSt] == gl.LexModes[gSt].
func compareStreamSubtreeRecords(gl *g.Language, cLines, gLines []string) (diffLines, zwCacheStDiffs int, firstDiff string) {
	if len(cLines) != len(gLines) {
		return 1, 0, fmt.Sprintf("line count c=%d go=%d", len(cLines), len(gLines))
	}
	prevLeafSym := ""
	prevLeafZeroWidth := false
	for i := range cLines {
		cf := ccoreRecFields(cLines[i])
		isLeaf := cf["n"] == "0"
		if cLines[i] == gLines[i] {
			if isLeaf {
				prevLeafSym = cf["sym"]
				prevLeafZeroWidth = cf["size"] == "0,0,0"
			}
			continue
		}
		gf := ccoreRecFields(gLines[i])
		var bad []string
		onlyZeroWidthCacheSt := false
		for _, k := range structuralRecordKeys {
			if cf[k] != gf[k] {
				bad = append(bad, fmt.Sprintf("%s:c=%s/go=%s", k, cf[k], gf[k]))
			}
		}
		if len(bad) == 1 && strings.HasPrefix(bad[0], "st:") &&
			isLeaf && gf["n"] == "0" &&
			cf["size"] == "0,0,0" && cf["pad"] == "0,0,0" &&
			prevLeafZeroWidth && cf["sym"] == prevLeafSym {
			cSt, err1 := strconv.ParseUint(cf["st"], 10, 16)
			gSt, err2 := strconv.ParseUint(gf["st"], 10, 16)
			if err1 == nil && err2 == nil &&
				int(cSt) < len(gl.LexModes) && int(gSt) < len(gl.LexModes) &&
				gl.LexModes[cSt] == gl.LexModes[gSt] {
				onlyZeroWidthCacheSt = true
				zwCacheStDiffs++
			}
		}
		if len(bad) > 0 && !onlyZeroWidthCacheSt {
			diffLines++
			if firstDiff == "" {
				firstDiff = fmt.Sprintf("line %d (%s)\n  C: %s\n  G: %s", i, strings.Join(bad, ","), cLines[i], gLines[i])
			}
		}
		if isLeaf {
			prevLeafSym = cf["sym"]
			prevLeafZeroWidth = cf["size"] == "0,0,0"
		}
	}
	return diffLines, zwCacheStDiffs, firstDiff
}

func runWithStreamReplayTimeout(t *testing.T, timeout time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatalf("stream replay timed out after %v", timeout)
	}
}

func TestCcoreStreamReplayMatchesPinnedC(t *testing.T) {
	langs := []string{"json", "python", "c", "typescript"}
	checkedTotal := 0
	for _, langName := range langs {
		t.Run(langName, func(t *testing.T) {
			defer bindtest.NormalizeNames(false)
			bindtest.NormalizeNames(langName != "json")

			gl, cl := ccoreLanguages(t, langName)
			cp := sitter.NewParser()
			defer cp.Close()
			if err := cp.SetLanguage(cl); err != nil {
				t.Fatal(err)
			}

			sample := ccoreManifestSample(t, langName)
			noNewline := bytes.TrimRight(sample, "\r\n")
			cases := []struct {
				name string
				src  []byte
			}{
				{"r4_sample", sample},
				{"no_final_newline", noNewline},
				{"empty", []byte{}},
			}

			checkedLang := 0
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					runWithStreamReplayTimeout(t, 15*time.Second, func() {
						cTree := cp.Parse(tc.src, nil)
						if cTree == nil {
							t.Fatalf("%s/%s: pinned C returned nil tree", langName, tc.name)
						}
						defer cTree.Close()

						tokens, eof, cLines := extractCLeafStream(t, cTree, tc.src)
						ts := &cReplayTokenSource{tokens: tokens, eof: eof}

						_, freshBefore, incrBefore := bind.RouteCounters()
						p := g.NewParser(gl)
						tree, err := p.ParseWithTokenSourceStrict(tc.src, ts)
						if err != nil || tree == nil {
							t.Fatalf("%s/%s: ParseWithTokenSourceStrict failed: tree=%v err=%v", langName, tc.name, tree, err)
						}
						defer tree.Release()
						declAfter, freshAfter, incrAfter := bind.RouteCounters()

						if freshAfter-freshBefore != 1 || incrAfter-incrBefore != 0 {
							t.Fatalf("%s/%s: core did not serve stream parse exclusively: freshDelta=%d incrDelta=%d declines=%v",
								langName, tc.name, freshAfter-freshBefore, incrAfter-incrBefore, declAfter)
						}
						if ts.nexts == 0 || ts.closes != 1 {
							t.Fatalf("%s/%s: stream calls nexts=%d closes=%d, want >0 and 1", langName, tc.name, ts.nexts, ts.closes)
						}

						var goBuf bytes.Buffer
						_, goRows := bind.CompactRecords(tree, &goBuf)
						if goRows == 0 {
							t.Fatalf("%s/%s: returned tree is not backed by internal/ccore (CompactRecords rows=0)", langName, tc.name)
						}
						gLines := strings.Split(strings.TrimSuffix(goBuf.String(), "\n"), "\n")

						cDigest := ccoreCDigest(cTree)
						gDigest := ccoreLegacyDigest(tree, gl)
						if gDigest != cDigest {
							t.Fatalf("%s/%s: visible-tree digest differs from pinned C: go=%s c=%s", langName, tc.name, gDigest, cDigest)
						}
						if len(tc.src) > 0 {
							fc := ccoreCompareFields(gl, tree.RootNode(), tree, cTree.RootNode())
							if fc.steps == 0 || fc.lookupDiffs != 0 || fc.stepDiffs != 0 {
								t.Fatalf("%s/%s: field parity differs from C: steps=%d lookupDiffs=%d stepDiffs=%d firstLookup=%q firstCursor=%q",
									langName, tc.name, fc.steps, fc.lookupDiffs, fc.stepDiffs, fc.firstLookup, fc.firstCursor)
							}
						}

						diffLines, zwCacheStDiffs, firstDiff := compareStreamSubtreeRecords(gl, cLines, gLines)
						if diffLines != 0 {
							t.Fatalf("%s/%s: subtree records differ from pinned C on %d lines (c=%d go=%d): %s",
								langName, tc.name, diffLines, len(cLines), len(gLines), firstDiff)
						}

						fmt.Printf("CCSTREAMREPLAY lang=%s case=%s bytes=%d tokens=%d nexts=%d records=%d zw_cache_st_diffs=%d digest_equal=true records_equal=true\n",
							langName, tc.name, len(tc.src), len(tokens), ts.nexts, len(gLines), zwCacheStDiffs)
					})
				})
				checkedLang++
				checkedTotal++
			}
			ccoreRequirePositive(t, langName, checkedLang)
			ccoreCount("TestCcoreStreamReplayMatchesPinnedC", langName, checkedLang)
		})
	}
	ccoreRequirePositive(t, "all", checkedTotal)
	ccoreCount("TestCcoreStreamReplayMatchesPinnedC", "all", checkedTotal)
}

func TestCcoreStreamReplayFailsClosedOnCorruptedToken(t *testing.T) {
	langs := []string{"json", "c"}
	checked := 0
	for _, langName := range langs {
		t.Run(langName, func(t *testing.T) {
			runWithStreamReplayTimeout(t, 15*time.Second, func() {
				defer bindtest.NormalizeNames(false)
				bindtest.NormalizeNames(langName != "json")

				gl, cl := ccoreLanguages(t, langName)
				cp := sitter.NewParser()
				defer cp.Close()
				if err := cp.SetLanguage(cl); err != nil {
					t.Fatal(err)
				}

				src := ccoreManifestSample(t, langName)
				cTree := cp.Parse(src, nil)
				if cTree == nil {
					t.Fatalf("%s: pinned C returned nil tree", langName)
				}
				defer cTree.Close()

				tokens, eof, cLines := extractCLeafStream(t, cTree, src)
				if len(tokens) < 3 {
					t.Fatalf("%s: need at least 3 tokens to corrupt, got %d", langName, len(tokens))
				}

				// Corrupt a mid-stream token to an incompatible valid terminal symbol.
				corruptIdx := len(tokens) / 2
				origSym := tokens[corruptIdx].Symbol
				var badSym g.Symbol
				for s := g.Symbol(1); uint32(s) < gl.TokenCount; s++ {
					if s != origSym && int(s) < len(gl.SymbolNames) && gl.SymbolNames[s] != "" {
						badSym = s
						break
					}
				}
				if badSym == 0 {
					t.Fatalf("%s: could not find alternate terminal symbol", langName)
				}
				corrupted := append([]g.Token(nil), tokens...)
				corrupted[corruptIdx].Symbol = badSym

				ts := &cReplayTokenSource{tokens: corrupted, eof: eof}
				_, freshBefore, incrBefore := bind.RouteCounters()
				tree, err := g.NewParser(gl).ParseWithTokenSource(src, ts)
				if err != nil || tree == nil {
					t.Fatalf("%s: corrupted stream parse failed: tree=%v err=%v", langName, tree, err)
				}
				defer tree.Release()
				_, freshAfter, incrAfter := bind.RouteCounters()

				if freshAfter-freshBefore != 1 || incrAfter-incrBefore != 0 {
					t.Fatalf("%s: core did not serve corrupted stream: freshDelta=%d incrDelta=%d",
						langName, freshAfter-freshBefore, incrAfter-incrBefore)
				}
				if ts.nexts == 0 || ts.closes != 1 {
					t.Fatalf("%s: corrupted stream calls nexts=%d closes=%d", langName, ts.nexts, ts.closes)
				}

				var goBuf bytes.Buffer
				_, goRows := bind.CompactRecords(tree, &goBuf)
				if goRows == 0 {
					t.Fatalf("%s: corrupted stream tree not backed by core", langName)
				}
				gLines := strings.Split(strings.TrimSuffix(goBuf.String(), "\n"), "\n")

				cDigest := ccoreCDigest(cTree)
				gDigest := ccoreLegacyDigest(tree, gl)
				if gDigest == cDigest {
					t.Fatalf("%s: corrupted token at index %d (%d -> %d) was NOT detected by visible-tree digest (core ignored caller stream?)",
						langName, corruptIdx, origSym, badSym)
				}
				diffLines, _, _ := compareStreamSubtreeRecords(gl, cLines, gLines)
				if diffLines == 0 {
					t.Fatalf("%s: corrupted token at index %d (%d -> %d) was NOT detected by subtree-record check",
						langName, corruptIdx, origSym, badSym)
				}
				fmt.Printf("CCSTREAMCORRUPT lang=%s idx=%d orig=%d bad=%d record_diffs=%d detected=true\n",
					langName, corruptIdx, origSym, badSym, diffLines)
			})
		})
		checked++
	}
	ccoreRequirePositive(t, "corrupted", checked)
	ccoreCount("TestCcoreStreamReplayFailsClosedOnCorruptedToken", "corrupted", checked)
}
