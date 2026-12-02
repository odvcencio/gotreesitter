package gotreesitter

import (
	"testing"
)

type recordingExternalScanner struct {
	seen [][]bool
}

func (s *recordingExternalScanner) Create() any { return nil }
func (s *recordingExternalScanner) Destroy(any) {}
func (s *recordingExternalScanner) Serialize(any, []byte) int {
	return 0
}
func (s *recordingExternalScanner) Deserialize(any, []byte) {}
func (s *recordingExternalScanner) Scan(_ any, lexer *ExternalLexer, valid []bool) bool {
	snapshot := append([]bool(nil), valid...)
	s.seen = append(s.seen, snapshot)
	for i, ok := range valid {
		if ok {
			switch i {
			case 0:
				lexer.SetResultSymbol(10)
			case 1:
				lexer.SetResultSymbol(20)
			}
			return true
		}
	}
	return false
}

type staleResultExternalScanner struct {
	result Symbol
}

func (s staleResultExternalScanner) Create() any { return nil }
func (s staleResultExternalScanner) Destroy(any) {}
func (s staleResultExternalScanner) Serialize(any, []byte) int {
	return 0
}
func (s staleResultExternalScanner) Deserialize(any, []byte) {}
func (s staleResultExternalScanner) Scan(_ any, lexer *ExternalLexer, valid []bool) bool {
	lexer.SetResultSymbol(s.result)
	return true
}

func TestExternalScannerOrderAdapterReusesAndClearsSourceValid(t *testing.T) {
	scanner := &recordingExternalScanner{}
	sourceLang := &Language{
		SymbolNames:     []string{"", "", "", "", "", "", "", "", "", "", "a", "", "", "", "", "", "", "", "", "", "b"},
		ExternalSymbols: []Symbol{10, 20},
		ExternalScanner: scanner,
	}
	targetNames := make([]string, 201)
	targetNames[100] = "a"
	targetNames[200] = "b"
	targetLang := &Language{
		SymbolNames:     targetNames,
		ExternalSymbols: []Symbol{100, 200},
	}
	adapted, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
	if !ok {
		t.Fatal("adapter not created")
	}
	payload := adapted.Create()
	defer adapted.Destroy(payload)

	lexer := &ExternalLexer{}
	if !adapted.Scan(payload, lexer, []bool{false, true}) {
		t.Fatal("first scan failed")
	}
	if lexer.resultSymbol != 200 {
		t.Fatalf("first result symbol = %d, want 200", lexer.resultSymbol)
	}
	lexer = &ExternalLexer{}
	if !adapted.Scan(payload, lexer, []bool{true, false}) {
		t.Fatal("second scan failed")
	}
	if lexer.resultSymbol != 100 {
		t.Fatalf("second result symbol = %d, want 100", lexer.resultSymbol)
	}
	if len(scanner.seen) != 2 {
		t.Fatalf("scanner saw %d calls, want 2", len(scanner.seen))
	}
	if got := scanner.seen[0]; len(got) != 2 || got[0] || !got[1] {
		t.Fatalf("first source valid = %v, want [false true]", got)
	}
	if got := scanner.seen[1]; len(got) != 2 || !got[0] || got[1] {
		t.Fatalf("second source valid = %v, want [true false]", got)
	}
}

func TestExternalScannerOrderAdapterRejectsInvalidSourceResult(t *testing.T) {
	sourceLang := &Language{
		SymbolNames:     []string{"", "", "", "", "", "", "", "", "", "", "", "a", "", "", "", "", "", "", "", "", "", "", "b"},
		ExternalSymbols: []Symbol{11, 22},
		ExternalScanner: staleResultExternalScanner{result: 11},
	}
	targetNames := make([]string, 201)
	targetNames[100] = "a"
	targetNames[200] = "b"
	targetLang := &Language{
		SymbolNames:     targetNames,
		ExternalSymbols: []Symbol{100, 200},
	}
	adapted, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
	if !ok {
		t.Fatal("adapter not created")
	}
	payload := adapted.Create()
	defer adapted.Destroy(payload)

	lexer := &ExternalLexer{}
	if adapted.Scan(payload, lexer, []bool{false, true}) {
		t.Fatal("scan succeeded with invalid source result, want false")
	}
	if lexer.hasResult {
		t.Fatalf("lexer result was preserved after invalid source result: %d", lexer.resultSymbol)
	}
}

func TestExternalScannerOrderAdapterLeavesNamedMismatchUnmapped(t *testing.T) {
	sourceLang := &Language{
		SymbolNames:     []string{"", "", "", "", "", "", "", "", "", "", "a", "source_only"},
		ExternalSymbols: []Symbol{10, 11},
		ExternalScanner: &recordingExternalScanner{},
	}
	targetNames := make([]string, 21)
	targetNames[20] = "target_only"
	targetNames[10] = "a"
	targetLang := &Language{
		SymbolNames:     targetNames,
		ExternalSymbols: []Symbol{20, 10},
	}
	adapted, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
	if !ok {
		t.Fatal("adapter not created")
	}
	orderAdapter, ok := adapted.(*externalScannerOrderAdapter)
	if !ok {
		t.Fatalf("adapter type = %T, want *externalScannerOrderAdapter", adapted)
	}
	if got, want := orderAdapter.targetToSource, []int{-1, 0}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("targetToSource = %v, want %v", got, want)
	}
}

func TestExternalScannerOrderAdapterUsesGeneratedOrderBeforeNameMatches(t *testing.T) {
	scanner := &recordingExternalScanner{}
	sourceNames := make([]string, 21)
	sourceNames[10] = "_source_external"
	sourceNames[20] = "shared_display_name"
	sourceLang := &Language{
		SymbolNames:     sourceNames,
		ExternalSymbols: []Symbol{10, 20},
		ExternalScanner: scanner,
	}
	targetNames := make([]string, 201)
	targetNames[100] = "shared_display_name"
	targetNames[200] = "target_alias"
	targetLang := &Language{
		GeneratedByGrammargen: true,
		SymbolNames:           targetNames,
		ExternalSymbols:       []Symbol{100, 200},
	}

	adapted, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
	if !ok {
		t.Fatal("adapter not created")
	}
	orderAdapter, ok := adapted.(*externalScannerOrderAdapter)
	if !ok {
		t.Fatalf("adapter type = %T, want *externalScannerOrderAdapter", adapted)
	}
	if got, want := orderAdapter.targetToSource, []int{0, 1}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("targetToSource = %v, want %v", got, want)
	}

	payload := adapted.Create()
	defer adapted.Destroy(payload)
	lexer := &ExternalLexer{}
	if !adapted.Scan(payload, lexer, []bool{false, true}) {
		t.Fatal("scan failed for alias-renamed external")
	}
	if got, want := lexer.resultSymbol, Symbol(200); got != want {
		t.Fatalf("result symbol = %d, want %d", got, want)
	}
	if len(scanner.seen) != 1 {
		t.Fatalf("scanner saw %d calls, want 1", len(scanner.seen))
	}
	if got := scanner.seen[0]; len(got) != 2 || got[0] || !got[1] {
		t.Fatalf("source valid = %v, want [false true]", got)
	}
}

func TestExternalScannerOrderAdapterMapsGeneratedExternalLexStatesByOrder(t *testing.T) {
	sourceLang := &Language{
		SymbolNames:     []string{"", "", "", "", "", "", "", "", "", "", "a", "", "", "", "", "", "", "", "", "", "b"},
		ExternalSymbols: []Symbol{10, 20},
		ExternalScanner: &recordingExternalScanner{},
		ExternalLexStates: [][]bool{
			{false, false},
			{true, false},
			{false, true},
			{true, true},
		},
	}
	targetNames := make([]string, 201)
	targetNames[100] = "b"
	targetNames[200] = "a"
	targetLang := &Language{
		GeneratedByGrammargen: true,
		SymbolNames:           targetNames,
		ExternalSymbols:       []Symbol{100, 200},
	}
	if _, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang); !ok {
		t.Fatal("adapter not created")
	}

	if got := len(targetLang.ExternalLexStates); got != len(sourceLang.ExternalLexStates) {
		t.Fatalf("ExternalLexStates rows = %d, want %d", got, len(sourceLang.ExternalLexStates))
	}
	want := [][]bool{
		{false, false},
		{true, false},
		{false, true},
		{true, true},
	}
	for i := range want {
		if len(targetLang.ExternalLexStates[i]) != len(want[i]) {
			t.Fatalf("row %d len = %d, want %d", i, len(targetLang.ExternalLexStates[i]), len(want[i]))
		}
		for j := range want[i] {
			if targetLang.ExternalLexStates[i][j] != want[i][j] {
				t.Fatalf("ExternalLexStates[%d][%d] = %v, want %v; rows=%v",
					i, j, targetLang.ExternalLexStates[i][j], want[i][j], targetLang.ExternalLexStates)
			}
		}
	}
}

func TestExternalScannerOrderAdapterPreservesGeneratedExternalLexStateRows(t *testing.T) {
	sourceLang := &Language{
		SymbolNames:     []string{"", "", "", "", "", "", "", "", "", "", "a", "", "", "", "", "", "", "", "", "", "b"},
		ExternalSymbols: []Symbol{10, 20},
		ExternalScanner: &recordingExternalScanner{},
		ExternalLexStates: [][]bool{
			{false, false},
			{true, false},
		},
	}
	targetNames := make([]string, 201)
	targetNames[100] = "b"
	targetNames[200] = "a"
	targetRows := [][]bool{
		{false, false},
		{true, true},
		{false, true},
	}
	targetLang := &Language{
		GeneratedByGrammargen:           true,
		SymbolNames:                     targetNames,
		ExternalSymbols:                 []Symbol{100, 200},
		ExternalLexStates:               targetRows,
	}
	_, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
	if !ok {
		t.Fatal("adapter not created")
	}
	if len(targetLang.ExternalLexStates) != len(targetRows) {
		t.Fatalf("ExternalLexStates rows = %d, want %d", len(targetLang.ExternalLexStates), len(targetRows))
	}
	for i := range targetRows {
		for j := range targetRows[i] {
			if targetLang.ExternalLexStates[i][j] != targetRows[i][j] {
				t.Fatalf("ExternalLexStates[%d][%d] = %v, want preserved %v; rows=%v",
					i, j, targetLang.ExternalLexStates[i][j], targetRows[i][j], targetLang.ExternalLexStates)
			}
		}
	}
}

