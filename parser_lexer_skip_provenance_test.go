package gotreesitter

import "testing"

func TestLexerEOFSkipProvenance(t *testing.T) {
	for _, included := range []bool{false, true} {
		for _, test := range []struct {
			source   string
			wantSkip bool
		}{
			{"~", true},
			{"~~", true},
			{"", false},
			{"!", false},
			{"!~", false},
			{"~!", false},
			{"~!~", false},
		} {
			t.Run(test.source+map[bool]string{false: "/contiguous", true: "/included"}[included], func(t *testing.T) {
				// '~' is grammar-owned padding, though it is not whitespace.
				states := []LexState{
					{Default: -1, EOF: -1, Transitions: []LexTransition{{Lo: '~', Hi: '~', NextState: 1}}},
					{Skip: true, Default: -1, EOF: -1},
				}
				lex := NewLexer(states, []byte(test.source))
				if included && len(test.source) > 0 {
					lex.setIncludedRanges([]Range{{EndByte: uint32(len(test.source)), EndPoint: Point{Column: uint32(len(test.source))}}})
				}
				tok := lex.Next(0)
				if tok.Symbol != 0 || tok.StartByte != uint32(len(test.source)) || tok.EndByte != tok.StartByte || tok.lexerSkippedPrefix() != test.wantSkip {
					t.Fatalf("EOF token=%+v, want skip=%t at %d", tok, test.wantSkip, len(test.source))
				}
				stack := newGLRStack(1)
				if got := realTokenAttachmentGapIsParserPadding([]byte(test.source), &stack, tok, nil, 0); got != (test.wantSkip || test.source == "") {
					t.Fatalf("EOF gap padding=%t, want %t", got, test.wantSkip || test.source == "")
				}
			})
		}
	}
}

func TestRealTokenAttachmentGapHonorsLexerSkipProvenanceWithIncludedRange(t *testing.T) {
	source := []byte("a\n * b")
	stack := newGLRStack(1)
	stack.byteOffset = 1
	tok := Token{
		Symbol:                  1,
		StartByte:               5,
		EndByte:                 6,
		StartPoint:              Point{Row: 1, Column: 3},
		EndPoint:                Point{Row: 1, Column: 4},
		lexFlags:                tokenFlagSkippedPrefix,
		lexerSkippedPrefixStart: 1,
	}
	parser := &Parser{included: []Range{{StartByte: 1, EndByte: uint32(len(source))}}}
	if !parser.guardRealTokenAttachmentGap(source, &stack, tok, "included-range") {
		t.Fatal("guardRealTokenAttachmentGap = false, want true for lexer skip provenance")
	}
	if stack.dead {
		t.Fatal("stack.dead = true, want false for lexer skip provenance")
	}

	badStack := newGLRStack(1)
	badStack.byteOffset = 1
	tok.lexerSkippedPrefixStart = 0
	if (&Parser{}).guardRealTokenAttachmentGap(source, &badStack, tok, "included-range") {
		t.Fatal("guardRealTokenAttachmentGap = true, want false for mismatched skip provenance")
	}
	if !badStack.dead {
		t.Fatal("badStack.dead = false, want true for mismatched skip provenance")
	}
}

func TestNormalizeRootSourceStartRequiresAcceptedSkipProvenance(t *testing.T) {
	source := []byte{1, '0'}
	newTree := func(provenance bool) *Node {
		arena := newNodeArena(arenaClassFull)
		child := newLeafNodeInArena(arena, 1, true, 1, 2, Point{Column: 1}, Point{Column: 2})
		child.setLexerSkippedPrefixAtSourceStart(provenance)
		root := newParentNodeInArena(arena, 2, true, []*Node{child}, nil, 0)
		root.startByte = 1
		root.startPoint = Point{Column: 1}
		return root
	}

	accepted := newTree(true)
	(&Parser{}).normalizeRootSourceStart(accepted, source)
	if accepted.startByte != 1 || accepted.startPoint != (Point{Column: 1}) {
		t.Fatalf("accepted root span moved across leading skipped byte: %d at %#v", accepted.startByte, accepted.startPoint)
	}

	unproven := newTree(false)
	(&Parser{}).normalizeRootSourceStart(unproven, source)
	if unproven.startByte != 0 || unproven.startPoint != (Point{}) {
		t.Fatalf("unproven root span = %d at %#v, want pullback to 0", unproven.startByte, unproven.startPoint)
	}
}

func TestLeadingSkipProvenanceSurvivesCompactAndPendingPayloads(t *testing.T) {
	arena := newNodeArena(arenaClassFull)
	noTreeLeaf := newNoTreeLeafNodeInArena(arena, 1, true, 1, 2, Point{Column: 1}, Point{Column: 2})
	noTreeLeaf.setLexerSkippedPrefixAtSourceStart(true)
	if !stackEntryHasLeadingLexerSkippedPrefixAtSourceStart(newStackEntryNoTreeNode(1, noTreeLeaf), arena) {
		t.Fatal("no-tree leaf lost leading skip provenance")
	}

	compactLeaf := newCompactFullLeafInArena(arena, 1, true, 1, 2, Point{Column: 1}, Point{Column: 2})
	compactLeaf.setLexerSkippedPrefixAtSourceStart(true)
	inner := newPendingParentInArena(arena, 2, true, 0,
		[]stackEntry{newStackEntryCompactFullLeaf(1, compactLeaf)},
		1, 2, Point{Column: 1}, Point{Column: 2}, false)
	outer := newPendingParentInArena(arena, 3, true, 0,
		[]stackEntry{newStackEntryPendingParent(1, inner)},
		1, 2, Point{Column: 1}, Point{Column: 2}, false)
	root := newParentNodeInArenaWithFinalChildRefs(arena, 4, true, outer.childRange, 0, false)
	if !root.hasLeadingLexerSkippedPrefixAtSourceStart() {
		t.Fatal("compact leaf provenance did not survive pending and final-child payloads")
	}

	compactLeaf.setLexerSkippedPrefixAtSourceStart(false)
	if root.hasLeadingLexerSkippedPrefixAtSourceStart() {
		t.Fatal("unproven compact leaf retained leading skip provenance")
	}
}

func TestIssue1866SkipTransitionEOFProvenance(t *testing.T) {
	// Grammars commonly emit SKIP(state) transitions (LexTransition.Skip=true)
	// rather than dedicated skip-accepting states. When those transitions
	// consume trailing extras all the way to EOF, the lexer must report
	// tokenFlagSkippedPrefix and must not mark the input as dropped.
	states := []LexState{
		{
			Default: -1,
			EOF:     -1,
			Transitions: []LexTransition{
				{Lo: '~', Hi: '~', NextState: 0, Skip: true},
				{Lo: '\u00a0', Hi: '\u00a0', NextState: 0, Skip: true},
				{Lo: 'a', Hi: 'a', NextState: 1},
			},
		},
		{
			Default: -1,
			EOF:     -1,
			Transitions: []LexTransition{
				{Lo: 'b', Hi: 'b', NextState: 2},
			},
		},
		{AcceptToken: 1, Default: -1, EOF: -1},
	}

	for _, included := range []bool{false, true} {
		for _, tc := range []struct {
			name        string
			source      string
			wantSkip    bool
			wantDropped bool
		}{
			{"single_tilde", "~", true, false},
			{"double_tilde", "~~", true, false},
			{"trailing_nbsp", "\u00a0", true, false},
			{"mixed_skip", "~\u00a0~", true, false},
			{"empty", "", false, false},
			{"invalid_bang", "!", false, true},
			{"skip_then_invalid", "~!", false, true},
			{"skip_then_partial_token", "~a", false, true},
		} {
			mode := "contiguous"
			if included {
				mode = "included"
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				lex := NewLexer(states, []byte(tc.source))
				if included && len(tc.source) > 0 {
					lex.setIncludedRanges([]Range{{
						EndByte:  uint32(len(tc.source)),
						EndPoint: advancePointByBytes(Point{}, []byte(tc.source)),
					}})
				}
				tok := lex.Next(0)
				if tok.Symbol != 0 || tok.StartByte != uint32(len(tc.source)) || tok.EndByte != tok.StartByte {
					t.Fatalf("EOF token=%+v, want symbol 0 at %d", tok, len(tc.source))
				}
				if tok.lexerSkippedPrefix() != tc.wantSkip {
					t.Fatalf("lexerSkippedPrefix()=%v, want %v (tok=%+v)", tok.lexerSkippedPrefix(), tc.wantSkip, tok)
				}
				if tok.lexerDroppedInput() != tc.wantDropped {
					t.Fatalf("lexerDroppedInput()=%v, want %v (tok=%+v)", tok.lexerDroppedInput(), tc.wantDropped, tok)
				}
			})
		}
	}
}
