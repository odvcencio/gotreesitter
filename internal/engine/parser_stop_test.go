package engine

import (
	"sync/atomic"
	"testing"
	"time"
)

type goDotTokenSource struct {
	cancelOnEOF *uint32
	eofDelay    time.Duration
	idx         int
}

func (s *goDotTokenSource) Next() Token {
	switch s.idx {
	case 0:
		s.idx++
		return Token{Symbol: 1, StartByte: 0, EndByte: 1}
	default:
		if s.eofDelay > 0 {
			time.Sleep(s.eofDelay)
		}
		if s.cancelOnEOF != nil {
			atomic.StoreUint32(s.cancelOnEOF, 1)
		}
		s.idx++
		return Token{Symbol: 0, StartByte: 1, EndByte: 1}
	}
}

func buildGoDotLeafLanguage() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:               "go",
		SymbolCount:        3,
		TokenCount:         2,
		ExternalTokenCount: 0,
		StateCount:         3,
		LargeStateCount:    3,
		InitialState:       1,
		FieldCount:         0,
		ProductionIDCount:  1,
		SymbolNames:        []string{"EOF", "dot", "."},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "dot", Visible: true, Named: true},
			{SymbolName: ".", Visible: true, Named: false},
		},
		FieldNames: []string{""},
		ParseActions: []ParseActionEntry{
			{Actions: nil},
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},
			{Actions: []ParseAction{{Type: ParseActionAccept}}},
		},
		ParseTable: [][]uint16{
			{0, 0, 0},
			{0, 1, 0},
			{2, 0, 0},
		},
		LexModes: []LexMode{
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
		},
	})
}

func TestParserCancellationDuringFinalizationSkipsGoCompatibility(t *testing.T) {
	lang := buildGoDotLeafLanguage()
	parser := NewParser(lang)
	var cancelled uint32
	parser.SetCancellationFlag(&cancelled)

	tree, err := parser.ParseWithTokenSource([]byte("."), &goDotTokenSource{cancelOnEOF: &cancelled})
	if err != nil {
		t.Fatalf("ParseWithTokenSource() error = %v", err)
	}
	defer tree.Release()
	if got, want := tree.ParseStopReason(), ParseStopCancelled; got != want {
		t.Fatalf("ParseStopReason() = %q, want %q", got, want)
	}
	if !tree.ParseStoppedEarly() {
		t.Fatal("ParseStoppedEarly() = false, want true")
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("RootNode() = nil")
	}
	if got := root.ChildCount(); got != 0 {
		t.Fatalf("root.ChildCount() = %d, want 0; Go compatibility dot normalization should not run after cancellation", got)
	}
}

func TestParserTimeoutDuringFinalizationSkipsGoCompatibility(t *testing.T) {
	lang := buildGoDotLeafLanguage()
	parser := NewParser(lang)
	parser.SetTimeoutMicros(100)

	tree, err := parser.ParseWithTokenSource([]byte("."), &goDotTokenSource{eofDelay: 2 * time.Millisecond})
	if err != nil {
		t.Fatalf("ParseWithTokenSource() error = %v", err)
	}
	defer tree.Release()
	if got, want := tree.ParseStopReason(), ParseStopTimeout; got != want {
		t.Fatalf("ParseStopReason() = %q, want %q", got, want)
	}
	if !tree.ParseStoppedEarly() {
		t.Fatal("ParseStoppedEarly() = false, want true")
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("RootNode() = nil")
	}
	if got := root.ChildCount(); got != 0 {
		t.Fatalf("root.ChildCount() = %d, want 0; Go compatibility dot normalization should not run after timeout", got)
	}
}

func TestParseWithTokenSourceFactoryTimeoutIncludesFactoryWork(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	parser.SetTimeoutMicros(100)

	tree, err := parser.ParseWithTokenSourceFactory([]byte("1"), func([]byte) (TokenSource, error) {
		time.Sleep(2 * time.Millisecond)
		return &slowArithmeticTokenSource{
			tokens: []Token{
				{Symbol: 1, StartByte: 0, EndByte: 1},
				{Symbol: 0, StartByte: 1, EndByte: 1},
			},
		}, nil
	})
	if err != nil {
		t.Fatalf("ParseWithTokenSourceFactory() error = %v", err)
	}
	defer tree.Release()
	if got, want := tree.ParseStopReason(), ParseStopTimeout; got != want {
		t.Fatalf("ParseStopReason() = %q, want %q", got, want)
	}
	if !tree.ParseStoppedEarly() {
		t.Fatal("ParseStoppedEarly() = false, want true")
	}
}

func TestParseIncrementalWithTokenSourceFactoryTimeoutIncludesFactoryWork(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	oldTree := mustParse(t, parser, []byte("1"))
	defer oldTree.Release()

	parser.SetTimeoutMicros(100)
	tree, err := parser.parseIncrementalWithTokenSourceFactoryAllowUnchanged([]byte("2"), oldTree, func([]byte) (TokenSource, error) {
		time.Sleep(2 * time.Millisecond)
		return &slowArithmeticTokenSource{
			tokens: []Token{
				{Symbol: 1, StartByte: 0, EndByte: 1},
				{Symbol: 0, StartByte: 1, EndByte: 1},
			},
		}, nil
	}, false)
	if err != nil {
		t.Fatalf("incremental parse with a factory: error = %v", err)
	}
	defer tree.Release()
	if got, want := tree.ParseStopReason(), ParseStopTimeout; got != want {
		t.Fatalf("ParseStopReason() = %q, want %q", got, want)
	}
	if !tree.ParseStoppedEarly() {
		t.Fatal("ParseStoppedEarly() = false, want true")
	}
}
