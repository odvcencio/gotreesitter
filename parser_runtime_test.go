package gotreesitter

import (
	"errors"
	"testing"
	"time"
)

func TestParseWorkLimitsStopDeterministically(t *testing.T) {
	parser := NewParser(buildArithmeticLanguage())
	limits := ParseWorkLimits{
		IterationLimit: 1,
		NodeLimit:      1_000,
	}
	parser.SetParseWorkLimits(limits)
	if got := parser.ParseWorkLimits(); got != limits {
		t.Fatalf("ParseWorkLimits = %+v, want %+v", got, limits)
	}

	var firstIterations int
	for run := 0; run < 2; run++ {
		tree, err := parser.Parse([]byte("1+2+3+4"))
		if err != nil {
			t.Fatalf("run %d: Parse error: %v", run, err)
		}
		if tree == nil {
			t.Fatalf("run %d: Parse returned nil tree", run)
		}
		runtime := tree.ParseRuntime()
		tree.Release()
		if runtime.StopReason != ParseStopIterationLimit {
			t.Fatalf("run %d: StopReason = %q, want %q (%s)", run, runtime.StopReason, ParseStopIterationLimit, runtime.Summary())
		}
		if runtime.IterationLimit != limits.IterationLimit || runtime.NodeLimit != limits.NodeLimit {
			t.Fatalf("run %d: resolved limits = iterations:%d nodes:%d, want %+v", run, runtime.IterationLimit, runtime.NodeLimit, limits)
		}
		if run == 0 {
			firstIterations = runtime.Iterations
		} else if runtime.Iterations != firstIterations {
			t.Fatalf("run %d: Iterations = %d, want stable %d", run, runtime.Iterations, firstIterations)
		}
	}

	parser.SetParseWorkLimits(ParseWorkLimits{IterationLimit: -1, NodeLimit: -3})
	if got := parser.ParseWorkLimits(); got != (ParseWorkLimits{}) {
		t.Fatalf("negative limits normalize to %+v, want zero value", got)
	}
}


func TestParseWorkLimitsReportEachConfiguredStop(t *testing.T) {
	tests := []struct {
		name   string
		limits ParseWorkLimits
		want   ParseStopReason
	}{
		{name: "iterations", limits: ParseWorkLimits{IterationLimit: 1}, want: ParseStopIterationLimit},
		{name: "nodes", limits: ParseWorkLimits{NodeLimit: 1}, want: ParseStopNodeLimit},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parser := NewParser(buildArithmeticLanguage())
			parser.SetParseWorkLimits(test.limits)
			tree, err := parser.Parse([]byte("1+2+3+4"))
			if err != nil {
				t.Fatal(err)
			}
			if tree == nil {
				t.Fatal("Parse returned nil tree")
			}
			defer tree.Release()
			if got := tree.ParseStopReason(); got != test.want {
				t.Fatalf("ParseStopReason = %q, want %q (%s)", got, test.want, tree.ParseRuntime().Summary())
			}
		})
	}
}


func TestAcceptedPrefixWithRealTailDoesNotReturnCleanParse(t *testing.T) {
	lang := buildPrefixAcceptLanguage()
	parser := NewParser(lang)

	tree := mustParse(t, parser, []byte("ab"))
	defer tree.Release()
	root := tree.RootNode()
	if root == nil {
		t.Fatal("parse returned nil root")
	}
	rt := tree.ParseRuntime()

	if got, want := rt.StopReason, ParseStopAccepted; got != want {
		t.Fatalf("StopReason = %q, want %q; runtime=%s root=%s", got, want, rt.Summary(), root.SExpr(lang))
	}
	if rt.Truncated {
		t.Fatalf("Truncated = true, want false; runtime=%s root=%s", rt.Summary(), root.SExpr(lang))
	}
	if root.HasError() {
		t.Fatalf("root has error, want clean full parse; runtime=%s root=%s", rt.Summary(), root.SExpr(lang))
	}
	if got, want := root.EndByte(), uint32(2); got != want {
		t.Fatalf("root end = %d, want %d; runtime=%s root=%s", got, want, rt.Summary(), root.SExpr(lang))
	}
	if got, want := root.Text(tree.Source()), "ab"; got != want {
		t.Fatalf("root text = %q, want %q; root=%s", got, want, root.SExpr(lang))
	}
}

func TestAcceptedPrefixOnlyBeforeRealTailDemotesToError(t *testing.T) {
	lang := buildPrefixAcceptLanguage()
	parser := NewParser(lang)

	tree := mustParse(t, parser, []byte("abb"))
	defer tree.Release()
	root := tree.RootNode()
	if root == nil {
		t.Fatal("parse returned nil root")
	}
	rt := tree.ParseRuntime()

	if rt.StopReason == ParseStopAccepted && !rt.Truncated && !root.HasError() {
		t.Fatalf("clean accepted prefix returned before real tail; runtime=%s root=%s", rt.Summary(), root.SExpr(lang))
	}
	if rt.Truncated && rt.StopReason == ParseStopAccepted {
		t.Fatalf("truncated prefix still reports accepted: %s", rt.Summary())
	}
	if rt.Truncated && !tree.ParseStoppedEarly() {
		t.Fatalf("truncated prefix does not report an early stop: %s", rt.Summary())
	}
	if root.EndByte() >= uint32(len(tree.Source())) && !root.HasError() {
		t.Fatalf("real tail was reported as cleanly consumed; runtime=%s root=%s", rt.Summary(), root.SExpr(lang))
	}
}

func TestAcceptedPrefixWithPaddingTailRemainsClean(t *testing.T) {
	lang := buildPrefixAcceptLanguage()
	parser := NewParser(lang)

	tree := mustParse(t, parser, []byte("a \n\t"))
	defer tree.Release()
	root := tree.RootNode()
	if root == nil {
		t.Fatal("parse returned nil root")
	}
	rt := tree.ParseRuntime()

	if got, want := rt.StopReason, ParseStopAccepted; got != want {
		t.Fatalf("StopReason = %q, want %q; runtime=%s root=%s", got, want, rt.Summary(), root.SExpr(lang))
	}
	if rt.Truncated {
		t.Fatalf("Truncated = true, want false for parser-padding tail; runtime=%s root=%s", rt.Summary(), root.SExpr(lang))
	}
	if root.HasError() {
		t.Fatalf("root has error, want clean padding-tail parse; runtime=%s root=%s", rt.Summary(), root.SExpr(lang))
	}
	if got, want := root.EndByte(), uint32(len(tree.Source())); got != want {
		t.Fatalf("root end = %d, want %d for padding-tail parse; runtime=%s root=%s", got, want, rt.Summary(), root.SExpr(lang))
	}
}

func TestAcceptedPrefixWithIncludedRangePaddingTailRemainsClean(t *testing.T) {
	lang := buildPrefixAcceptLanguage()
	parser := NewParser(lang)
	source := []byte("aXXX \t")
	parser.SetIncludedRanges([]Range{
		{StartByte: 0, EndByte: 1},
		{StartByte: 4, EndByte: uint32(len(source))},
	})

	tree := mustParse(t, parser, source)
	defer tree.Release()
	root := tree.RootNode()
	if root == nil {
		t.Fatal("parse returned nil root")
	}
	rt := tree.ParseRuntime()

	if got, want := rt.StopReason, ParseStopAccepted; got != want {
		t.Fatalf("StopReason = %q, want %q; runtime=%s root=%s", got, want, rt.Summary(), root.SExpr(lang))
	}
	if rt.Truncated {
		t.Fatalf("Truncated = true, want false for included padding tail; runtime=%s root=%s", rt.Summary(), root.SExpr(lang))
	}
	if root.HasError() {
		t.Fatalf("root has error, want clean included padding-tail parse; runtime=%s root=%s", rt.Summary(), root.SExpr(lang))
	}
}

type eofAtZeroTokenSource struct{}

func (eofAtZeroTokenSource) Next() Token {
	return Token{
		Symbol:    0,
		StartByte: 0,
		EndByte:   0,
	}
}

type slowArithmeticTokenSource struct {
	delay  time.Duration
	tokens []Token
	idx    int
}

func (s *slowArithmeticTokenSource) Next() Token {
	time.Sleep(s.delay)
	if s.idx >= len(s.tokens) {
		return Token{Symbol: 0}
	}
	tok := s.tokens[s.idx]
	s.idx++
	return tok
}


func TestParseRuntimeReportsTokenSourceEOFEarly(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	src := []byte("1+2")

	tree, err := parser.ParseWithTokenSource(src, eofAtZeroTokenSource{})
	if err != nil {
		t.Fatalf("ParseWithTokenSource() error = %v", err)
	}
	rt := tree.ParseRuntime()

	if rt.StopReason != ParseStopTokenSourceEOF {
		t.Fatalf("StopReason = %q, want %q", rt.StopReason, ParseStopTokenSourceEOF)
	}
	if !rt.TokenSourceEOFEarly {
		t.Fatal("TokenSourceEOFEarly = false, want true")
	}
	if rt.LastTokenEndByte != 0 {
		t.Fatalf("LastTokenEndByte = %d, want 0", rt.LastTokenEndByte)
	}
	if !tree.ParseStoppedEarly() {
		t.Fatal("ParseStoppedEarly() = false, want true")
	}
}

func TestParserCancellationFlagStopsParse(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	var cancelled uint32 = 1
	parser.SetCancellationFlag(&cancelled)
	if got := parser.CancellationFlag(); got != &cancelled {
		t.Fatalf("CancellationFlag() = %p, want %p", got, &cancelled)
	}

	tree := mustParse(t, parser, []byte("1+2"))
	if got, want := tree.ParseStopReason(), ParseStopCancelled; got != want {
		t.Fatalf("ParseStopReason() = %q, want %q", got, want)
	}
	if !tree.ParseStoppedEarly() {
		t.Fatal("ParseStoppedEarly() = false, want true")
	}
}

func TestParseStrictReturnsStoppedEarlyError(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	var cancelled uint32 = 1
	parser.SetCancellationFlag(&cancelled)

	tree, err := parser.ParseStrict([]byte("1+2"))
	if tree == nil {
		t.Fatal("ParseStrict returned nil tree, want partial tree")
	}
	if !errors.Is(err, ErrParseStoppedEarly) {
		t.Fatalf("ParseStrict error = %v, want ErrParseStoppedEarly", err)
	}
	var stopped *ParseStoppedEarlyError
	if !errors.As(err, &stopped) {
		t.Fatalf("ParseStrict error type = %T, want *ParseStoppedEarlyError", err)
	}
	if stopped.Reason != ParseStopCancelled {
		t.Fatalf("stopped reason = %q, want %q", stopped.Reason, ParseStopCancelled)
	}
	if stopped.Runtime.StopReason != ParseStopCancelled {
		t.Fatalf("runtime stop reason = %q, want %q", stopped.Runtime.StopReason, ParseStopCancelled)
	}
}

func TestParserTimeoutMicrosStopsParse(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	parser.SetTimeoutMicros(200)
	if got := parser.TimeoutMicros(); got != 200 {
		t.Fatalf("TimeoutMicros() = %d, want 200", got)
	}

	ts := &slowArithmeticTokenSource{
		delay: 2 * time.Millisecond,
		tokens: []Token{
			{Symbol: 1, StartByte: 0, EndByte: 1},
			{Symbol: 0, StartByte: 1, EndByte: 1},
		},
	}
	tree, err := parser.ParseWithTokenSource([]byte("1"), ts)
	if err != nil {
		t.Fatalf("ParseWithTokenSource() error = %v", err)
	}
	if got, want := tree.ParseStopReason(), ParseStopTimeout; got != want {
		t.Fatalf("ParseStopReason() = %q, want %q", got, want)
	}
	if !tree.ParseStoppedEarly() {
		t.Fatal("ParseStoppedEarly() = false, want true")
	}
}

func TestParseWithTokenSourceStrictReturnsTimeoutError(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	parser.SetTimeoutMicros(200)

	ts := &slowArithmeticTokenSource{
		delay: 2 * time.Millisecond,
		tokens: []Token{
			{Symbol: 1, StartByte: 0, EndByte: 1},
			{Symbol: 0, StartByte: 1, EndByte: 1},
		},
	}
	tree, err := parser.ParseWithTokenSourceStrict([]byte("1"), ts)
	if tree == nil {
		t.Fatal("ParseWithTokenSourceStrict returned nil tree, want partial tree")
	}
	if !errors.Is(err, ErrParseStoppedEarly) {
		t.Fatalf("ParseWithTokenSourceStrict error = %v, want ErrParseStoppedEarly", err)
	}
	var stopped *ParseStoppedEarlyError
	if !errors.As(err, &stopped) {
		t.Fatalf("ParseWithTokenSourceStrict error type = %T, want *ParseStoppedEarlyError", err)
	}
	if stopped.Reason != ParseStopTimeout {
		t.Fatalf("stopped reason = %q, want %q", stopped.Reason, ParseStopTimeout)
	}
}

func TestParserLoggerReceivesEvents(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	var parseEvents int
	var lexEvents int
	parser.SetLogger(func(kind ParserLogType, msg string) {
		if msg == "" {
			t.Fatal("logger message should not be empty")
		}
		switch kind {
		case ParserLogParse:
			parseEvents++
		case ParserLogLex:
			lexEvents++
		}
	})

	if _, err := parser.Parse([]byte("1+2")); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if parseEvents == 0 {
		t.Fatal("expected at least one parse log event")
	}
	if lexEvents == 0 {
		t.Fatal("expected at least one lex log event")
	}

	// Nil logger disables logging.
	parser.SetLogger(nil)
	parseEvents = 0
	lexEvents = 0
	if _, err := parser.Parse([]byte("1+2")); err != nil {
		t.Fatalf("Parse() with nil logger error = %v", err)
	}
	if parseEvents != 0 || lexEvents != 0 {
		t.Fatalf("expected no events with nil logger, got parse=%d lex=%d", parseEvents, lexEvents)
	}
}

