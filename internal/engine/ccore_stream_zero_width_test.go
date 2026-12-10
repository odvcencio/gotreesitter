package engine

import (
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// zeroWidthSeekSource returns the same zero-width token forever from both Next
// and SkipToByte, so the adapter can only end the stream through its
// consecutive-zero-width bailout.
type zeroWidthSeekSource struct {
	noLookahead bool
	at          uint32
}

func (s *zeroWidthSeekSource) tok() Token {
	// Symbol 1 is a non-EOF symbol; the token never advances.
	return Token{Symbol: 1, StartByte: s.at, EndByte: s.at, NoLookahead: s.noLookahead}
}
func (s *zeroWidthSeekSource) Next() Token                    { return s.tok() }
func (s *zeroWidthSeekSource) SkipToByte(uint32) Token        { return s.tok() }
func (s *zeroWidthSeekSource) SetParserState(StateID)         {}
func (s *zeroWidthSeekSource) SetGLRStates([]StateID)         {}
func (s *zeroWidthSeekSource) SupportsIncrementalReuse() bool { return false }

func TestCcoreStreamZeroWidthBailoutMarksEOFEarly(t *testing.T) {
	for _, tc := range []struct {
		name        string
		noLookahead bool
	}{
		{"NoLookahead tokens", true},
		{"zero-width tokens", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte("package main\n")
			ts := &zeroWidthSeekSource{noLookahead: tc.noLookahead, at: 3}
			s := newCcoreStreamAdapter(ts, src, nil)
			if s.seekable == nil || s.stateful == nil {
				t.Fatal("test token source must be seekable and stateful")
			}
			const startAt = 3
			var out ccore.StreamToken
			// Zero-width tokens are returned one per call until the
			// consecutive-token limit trips; NoLookahead tokens trip it
			// inside the first call.
			for i := 0; ; i++ {
				if i > 2*ccoreMaxConsecutiveZeroWidthStreamTokens {
					t.Fatal("stream never ended with EOF")
				}
				if !s.nextStatefulSeekable(0, nil, ccore.NewLength(startAt, 0, startAt), &out) {
					t.Fatal("nextStatefulSeekable returned false")
				}
				if out.Symbol == 0 {
					break
				}
			}
			if out.StartByte != startAt {
				t.Fatalf("bailout token = symbol %d at byte %d, want EOF at %d", out.Symbol, out.StartByte, startAt)
			}
			if !s.eofEarly {
				t.Error("eofEarly = false: an early bailout would be reported as an accepted parse")
			}
			if !s.lastWasEOF || s.lastSymbol != 0 || s.lastEndByte != startAt {
				t.Errorf("last token state = (eof %v, symbol %d, end %d), want (true, 0, %d)", s.lastWasEOF, s.lastSymbol, s.lastEndByte, startAt)
			}
			if !s.seekDone || s.seekPos != startAt {
				t.Errorf("seek state = (done %v, pos %d), want (true, %d)", s.seekDone, s.seekPos, startAt)
			}
		})
	}
}
