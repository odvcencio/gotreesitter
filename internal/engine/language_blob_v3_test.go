package engine

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

func buildRichTestLanguageFields() *LanguageFields {
	return &LanguageFields{
		LanguageName:          "v3_rich_test",
		GeneratedByGrammargen: true,
		LanguageVersion:       15,
		SymbolCount:           6,
		TokenCount:            3,
		ExternalTokenCount:    1,
		StateCount:            5,
		LargeStateCount:       3,
		FieldCount:            2,
		ProductionIDCount:     3,
		SymbolNames: []string{
			"end",
			"ident",
			"num",
			"expr",
			"stmt",
			"nul\x00sym",
		},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "end", Visible: false, Named: false},
			{SymbolName: "ident", Visible: true, Named: true},
			{SymbolName: "num", Visible: true, Named: true},
			{SymbolName: "expr", Visible: true, Named: true, Supertype: true},
			{SymbolName: "stmt", Visible: true, Named: true},
			{SymbolName: "custom_meta_name", Visible: false, Named: false},
		},
		FieldNames: []string{"", "left", "right"},
		ParseTable: [][]uint16{
			{0, 1, 2},
			nil,
			{0, 1, 2},
		},
		// Structured small parse table covering 2 non-LargeStateCount states (states 3 and 4).
		SmallParseTable: []uint16{
			// section 0: 1 group, val=2, syms=[1, 2]
			1, 2, 2, 1, 2,
			// section 1: 1 group, val=3, syms=[0]
			1, 3, 1, 0,
		},
		SmallParseTableMap: []uint32{0, 5},
		ParseActions: []ParseActionEntry{
			{Reusable: false, Actions: nil},
			{
				Reusable: true,
				Actions: []ParseAction{
					{Type: ParseActionShift, State: 2, Extra: true, Repetition: false},
					{Type: ParseActionShift, State: 3, ExtraChain: true, Repetition: true},
				},
			},
			{
				Reusable: true,
				Actions: []ParseAction{
					{Type: ParseActionReduce, Symbol: 3, ChildCount: 2, DynamicPrecedence: -3, ProductionID: 1},
				},
			},
			{
				Reusable: false,
				Actions: []ParseAction{
					{Type: ParseActionAccept},
					{Type: ParseActionRecover, State: 1},
				},
			},
			{
				// Unusual fields exercise extra fallback stream cleanly.
				Reusable: false,
				Actions: []ParseAction{
					{Type: ParseActionShift, State: 4, Symbol: 1, ChildCount: 2, DynamicPrecedence: 5, ProductionID: 2},
				},
			},
		},
		LargeStateGotos: map[uint64]StateID{
			uint64(3)<<32 | 3: 4,
			uint64(4)<<32 | 4: 2,
		},
		LexModes: []LexMode{
			{LexState: 0, ExternalLexState: 0, ReservedWordSetID: 0},
			{LexState: 1, ExternalLexState: 1, ReservedWordSetID: 1, AfterWhitespaceLexState: 1},
			{LexState: ^uint16(0), LexStateID: 2, AfterWhitespaceLexStateID: 2},
			{LexState: 0},
			{LexState: ^uint16(0)},
		},
		LexStates: []LexState{
			{
				AcceptToken:    0,
				AcceptPriority: -1,
				Skip:           false,
				AcceptEOF:      true,
				Default:        -1,
				EOF:            1,
				Transitions: []LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 0, Skip: true},
					{Lo: 'a', Hi: 'z', NextState: 1},
				},
			},
			{
				AcceptToken:    1,
				AcceptPriority: 0,
				Default:        -1,
				EOF:            -1,
				Transitions: []LexTransition{
					// Deliberately identical range transitions to verify deduplication,
					// and unsorted order below in state 2.
					{Lo: ' ', Hi: ' ', NextState: 0, Skip: true},
					{Lo: 'a', Hi: 'z', NextState: 1},
				},
			},
			{
				AcceptToken: 2,
				Default:     -1,
				EOF:         -1,
				// Unsorted transitions exercise fallback stream safely.
				Transitions: []LexTransition{
					{Lo: '9', Hi: '9', NextState: 2},
					{Lo: '0', Hi: '8', NextState: 2},
				},
			},
			{
				Default:     -1,
				EOF:         -1,
				Transitions: nil,
			},
		},
		LexerEndStates: []bool{false, false, false, true},
		KeywordLexStates: []LexState{
			{
				AcceptToken: 1,
				Default:     -1,
				EOF:         -1,
				Transitions: []LexTransition{{Lo: 'i', Hi: 'f', NextState: 0}},
			},
		},
		KeywordCaptureToken:       1,
		LayoutFallbackLexState:    2,
		HasLayoutFallbackLexState: true,
		FieldMapSlices:            [][2]uint16{{0, 1}, {1, 2}},
		FieldMapEntries: []FieldMapEntry{
			{FieldID: 1, ChildIndex: 0, Inherited: false},
			{FieldID: 2, ChildIndex: 1, Inherited: true},
		},
		AliasSequences: [][]Symbol{nil, {}, {1, 2}},
		ProductionSignatures: []ProductionSignature{
			{LHS: 3, ProductionID: 1, RHS: []Symbol{1, 2}},
			{LHS: 4, ProductionID: 2, RHS: nil},
		},
		PrimaryStateIDs:                []StateID{0, 1, 2, 1, 0},
		ReservedWords:                  []Symbol{1, 2},
		MaxReservedWordSetSize:         2,
		SupertypeSymbols:               []Symbol{3},
		SupertypeMapSlices:             [][2]uint16{{0, 1}},
		SupertypeMapEntries:            []Symbol{4},
		HiddenChoicePassthroughSymbols: []bool{false, true, false},
		Metadata:                       LanguageMetadata{MajorVersion: 1, MinorVersion: 2, PatchVersion: 3},
		ExternalSymbols:                []Symbol{2},
		ImmediateTokens:                []bool{true, false, true},
		ZeroWidthTokens:                []bool{false, true, false},
		ExternalLexStates:              [][]bool{{true, false}, nil, {}},
		InitialState:                   1,
		NonTerminalAliasMap:            [][]Symbol{nil, {4, 3}},
	}
}

func TestEncodeDecodeV3RoundTripAllFields(t *testing.T) {
	fields := buildRichTestLanguageFields()
	blob, err := EncodeLanguageBlobWithGenerator(NewLanguage(fields), "v3-unit-test")
	if err != nil {
		t.Fatalf("EncodeLanguageBlobWithGenerator: %v", err)
	}

	if _, err := gzip.NewReader(bytes.NewReader(blob)); err == nil {
		t.Fatal("legacy gzip reader accepted GTSV3 blob")
	}

	loaded, err := LoadLanguage(blob)
	if err != nil {
		t.Fatalf("LoadLanguage: %v", err)
	}
	if got := loaded.BlobInfo(); !got.HasHeader || got.GeneratorVersion != "v3-unit-test" {
		t.Fatalf("BlobInfo = %+v, want HasHeader=true GeneratorVersion=v3-unit-test", got)
	}
	got, err := DecodeLanguageBlobContent(blob)
	if err != nil {
		t.Fatalf("DecodeLanguageBlobContent: %v", err)
	}
	compareFields(t, got, fields)
}

func compareFields(t *testing.T, got, want *LanguageFields) {
	t.Helper()
	g, w := reflect.ValueOf(got).Elem(), reflect.ValueOf(want).Elem()
	for i := 0; i < g.NumField(); i++ {
		if a, b := g.Field(i).Interface(), w.Field(i).Interface(); !reflect.DeepEqual(a, b) {
			t.Errorf("%s = %#v, want %#v", g.Type().Field(i).Name, a, b)
		}
	}
}

func TestEncodeDecodeV3DeterministicWithLargeStateGotos(t *testing.T) {
	lsg := make(map[uint64]StateID, 500)
	for i := 0; i < 500; i++ {
		lsg[uint64(70000+i)<<32|uint64(i%32)] = StateID(80000 + i)
	}
	lang := NewLanguage(&LanguageFields{
		LanguageName:    "deterministic_v3",
		StateCount:      71000,
		LargeStateGotos: lsg,
		LexStates:       []LexState{{Default: -1, EOF: -1}},
	})
	first, err := EncodeLanguageBlob(lang)
	if err != nil {
		t.Fatalf("EncodeLanguageBlob: %v", err)
	}
	for i := 0; i < 15; i++ {
		got, err := EncodeLanguageBlob(lang)
		if err != nil {
			t.Fatalf("EncodeLanguageBlob run %d: %v", i, err)
		}
		if !bytes.Equal(first, got) {
			t.Fatalf("run %d: v3 encoding is nondeterministic", i)
		}
	}
}

func TestEncodeDecodeV3ParseTableVariantsAndRawSmallTableFallback(t *testing.T) {
	// Case A: empty / nil fields and custom compressor
	decodedEmpty, err := decodeLanguageFieldsV3(encodeLanguageFieldsV3(&LanguageFields{
		ParseTable:         nil,
		SmallParseTable:    []uint16{99, 100}, // triggers raw fallback
		SmallParseTableMap: nil,
		LexStates:          []LexState{},
	}))
	if err != nil {
		t.Fatalf("decodeLanguageFieldsV3: %v", err)
	}
	if decodedEmpty.ParseTable != nil {
		t.Fatalf("ParseTable = %v, want nil", decodedEmpty.ParseTable)
	}
	if !reflect.DeepEqual(decodedEmpty.SmallParseTable, []uint16{99, 100}) {
		t.Fatalf("SmallParseTable raw fallback mismatch: %v", decodedEmpty.SmallParseTable)
	}
	if decodedEmpty.SmallParseTableMap != nil {
		t.Fatalf("SmallParseTableMap = %v, want nil", decodedEmpty.SmallParseTableMap)
	}
	if decodedEmpty.LexStates == nil || len(decodedEmpty.LexStates) != 0 {
		t.Fatalf("LexStates = %#v, want non-nil empty slice", decodedEmpty.LexStates)
	}

	// Case B: Exercise P2 (repeated identical column runs) & P3 (row similarity) round-trips.
	rows := 40
	cols := 32
	pt := make([][]uint16, rows)
	for r := 0; r < rows; r++ {
		if r == 5 {
			continue
		}
		row := make([]uint16, cols)
		row[0] = 1
		row[cols-1] = uint16((r % 3) + 1)
		pt[r] = row
	}
	for _, encFn := range []func([][]uint16) ([]byte, bool){
		func(t [][]uint16) ([]byte, bool) { return encodeParseTableP1V3(t), true },
		encodeParseTableP2V3,
		encodeParseTableP3V3,
	} {
		enc, ok := encFn(pt)
		if !ok {
			t.Fatal("expected parse table encoder to accept matrix")
		}
		dec, err := decodeParseTableV3(enc, newV3AllocBudget())
		if err != nil {
			t.Fatalf("decodeParseTableV3: %v", err)
		}
		if !reflect.DeepEqual(dec, pt) {
			t.Fatalf("decoded parse table differs from original")
		}
	}
}

func TestUnwrapAndDecodeV3RejectsMalformedInputs(t *testing.T) {
	if _, isV3, err := unwrapLanguageBlobV3([]byte{0x1f, 0x8b}); isV3 || err != nil {
		t.Fatalf("legacy gzip incorrectly identified as v3: isV3=%v err=%v", isV3, err)
	}
	for name, blob := range map[string][]byte{
		"truncated":     []byte("GTSV3\x00"),
		"bad version":   []byte("GTSV3\x00\x00\x02\x1f\x8b"),
		"non-gzip body": []byte("GTSV3\x00\x00\x01notgzip"),
	} {
		t.Run(name, func(t *testing.T) {
			if _, isV3, err := unwrapLanguageBlobV3(blob); !isV3 || err == nil {
				t.Fatalf("expected error for %s, got isV3=%v err=%v", name, isV3, err)
			}
		})
	}

	// Oversized P2 matrix in raw v3 payload must be rejected by allocation budget, not OOM.
	var p2 v3Writer
	p2.byte(v3ParseTableP2)
	p2.byte(2)
	p2.u(1000000) // rows
	p2.u(60000)   // width
	p2.byte(0)    // no nil mask
	p2.bytes(nil)
	p2.bytes(nil)
	if _, err := decodeParseTableV3(p2.finish(), newV3AllocBudget()); err == nil {
		t.Fatal("decodeParseTableV3 accepted an oversized allocation bomb")
	}

	// A row whose changes go on behind its last column.
	var rows, bases, counts, columns, values, p3 v3Writer
	rows.u(1) // one row
	rows.u(2) // of two columns
	rows.byte(1)
	bases.u(0)
	counts.u(2)
	columns.u(1) // the second column
	columns.u(0) // and the one behind it
	values.u(7)
	values.u(8)
	p3.byte(v3ParseTableP3)
	for _, w := range []*v3Writer{&rows, &bases, &counts, &columns, &values} {
		p3.bytes(w.finish())
	}
	if _, err := decodeParseTableV3(p3.finish(), newV3AllocBudget()); err == nil || !strings.Contains(err.Error(), "overflows row width") {
		t.Fatalf("a change behind the last column: %v, want an error that names the row width", err)
	}

	// Trailing bytes rejected cleanly.
	validPayload := encodeLanguageFieldsV3(&LanguageFields{LanguageName: "x"})
	if _, err := decodeLanguageFieldsV3(append(validPayload, 0x00)); err == nil || !strings.Contains(err.Error(), "trailing") {
		t.Fatalf("expected trailing bytes error, got %v", err)
	}

	// Truncating any prefix of a valid v3 blob must return an error cleanly.
	wrapped, err := EncodeLanguageBlob(NewLanguage(&LanguageFields{LanguageName: "trunc"}))
	if err != nil {
		t.Fatalf("EncodeLanguageBlob: %v", err)
	}
	for cut := 0; cut < len(wrapped); cut += 7 {
		if _, err := LoadLanguage(wrapped[:cut]); err == nil {
			t.Fatalf("LoadLanguage accepted v3 blob truncated at %d/%d", cut, len(wrapped))
		}
	}

	// Unknown P2/small/lex modes fail cleanly.
	if _, err := decodeParseTableV3([]byte{99}, newV3AllocBudget()); err == nil {
		t.Fatal("accepted unknown parse_table mode")
	}
	if _, _, err := decodeSmallTablesV3([]byte{99}, newV3AllocBudget()); err == nil {
		t.Fatal("accepted unknown small_tables mode")
	}
	if _, err := decodeLexStatesStructuredV3([]byte{99}, newV3AllocBudget()); err == nil {
		t.Fatal("accepted unknown lex_states mode")
	}

	// Corrupt varint overflows cleanly caught.
	var hdr [10]byte
	binary.PutUvarint(hdr[:], 99)
	if _, err := decodeStringsBlockV3([]byte{0xff, 0xff}, newV3AllocBudget()); err == nil {
		t.Fatal("accepted truncated strings tag")
	}
}

// TestDecodeV3ChangedBytes changes each byte of the unpacked content of a file. The checksum of
// gzip stops a file that is damaged by accident, but not one that somebody made. Such a file
// can give an error or another language, but no panic.
func TestDecodeV3ChangedBytes(t *testing.T) {
	content := encodeLanguageFieldsV3(buildRichTestLanguageFields())
	decode := func(changed []byte, at int) (err error) {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("byte %d of %d changed from %#x to %#x: %v", at, len(content), content[at], changed[at], r)
			}
		}()
		_, err = decodeLanguageFieldsV3(changed)
		return err
	}
	refused, changes := 0, 0
	for at, old := range content {
		for _, b := range []byte{0, 1, old - 1, old + 1, old ^ 0x80, 0xff} {
			changed := slices.Clone(content)
			changed[at] = b
			changes++
			if decode(changed, at) != nil {
				refused++
			}
		}
	}
	if refused < changes/4 {
		t.Errorf("%d of %d changes refused, want more", refused, changes)
	}
}

// TestDecodeV3SharesTransitionLists wants states with equal transitions to share one
// list, as the blob does: Swift's lexer has 1.2 million transitions.
func TestDecodeV3SharesTransitionLists(t *testing.T) {
	states := buildRichTestLanguageFields().LexStates
	decoded, err := decodeLexStatesStructuredV3(encodeLexStatesStructuredV3(states), newV3AllocBudget())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, states) {
		t.Fatalf("decoded %+v, want %+v", decoded, states)
	}
	first, second := decoded[0].Transitions, decoded[1].Transitions
	if &first[0] != &second[0] {
		t.Error("states 0 and 1 have equal transitions in two lists")
	}
	if cap(first) != len(first) {
		t.Errorf("list of %d transitions has room for %d: an append would change another state", len(first), cap(first))
	}
}

// TestDecodeV3TransitionOrder round-trips random ordered lists, whose ranges the blob
// stores by target state.
func TestDecodeV3TransitionOrder(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	states := make([]LexState, 400)
	for i := range states {
		list := make([]LexTransition, 0, r.IntN(60))
		at := rune(0)
		for range cap(list) {
			at += rune(1 + r.IntN(3)*r.IntN(40)) // often no gap before the next range
			hi := at + rune(r.IntN(2)*r.IntN(30))
			// Most ranges lead to state 1, as the letters of an identifier do.
			list = append(list, LexTransition{Lo: at, Hi: hi, NextState: 1 + r.IntN(2)*r.IntN(6), Skip: r.IntN(8) == 0})
			at = hi
		}
		states[i] = LexState{Transitions: list}
	}
	decoded, err := decodeLexStatesStructuredV3(encodeLexStatesStructuredV3(states), newV3AllocBudget())
	if err != nil {
		t.Fatal(err)
	}
	folded := slices.Clone(states)
	foldLexStates(folded)
	for i := range states {
		if got, want := len(decoded[i].Transitions), len(folded[i].Transitions); got != want {
			t.Fatalf("state %d: decoded to %d transitions, want %d: %+v", i, got, want, decoded[i].Transitions)
		}
	}
	decoded = plainLexStates(decoded)
	for i := range states {
		if !slices.Equal(decoded[i].Transitions, states[i].Transitions) {
			t.Fatalf("state %d: decoded %+v, want %+v", i, decoded[i].Transitions, states[i].Transitions)
		}
	}
}

func TestValidateLexStatesPrefixDistinctLengths(t *testing.T) {
	backing := []LexTransition{
		{Lo: 'a', Hi: 'a', NextState: 0},
		{Lo: 'b', Hi: 'b', NextState: 0},
		{Lo: 'c', Hi: 'c', NextState: 0},
		{Lo: 'd', Hi: 'd', NextState: 99}, // out of range only in longer slice
	}
	lang := NewLanguage(&LanguageFields{
		SymbolCount: 2,
		LexStates: []LexState{
			{Default: -1, EOF: -1, Transitions: backing[:3]},
			{Default: -1, EOF: -1, Transitions: backing[:4]},
		},
	})
	if err := validateDecodedLanguage(lang); err == nil {
		t.Fatal("expected error for out-of-range NextState in longer slice sharing prefix")
	}
}

// A state with some tokens gets a dense row up to its highest token. In a file that somebody made
// for it, short rows with one high token each would take all memory.
func TestDenseRowsStayWithinTheirLimit(t *testing.T) {
	const states, high = 1500, 60000
	f := &LanguageFields{SymbolCount: high + 2, TokenCount: high + 1, StateCount: states}
	for range states {
		f.SmallParseTableMap = append(f.SmallParseTableMap, uint32(len(f.SmallParseTable)))
		f.SmallParseTable = append(f.SmallParseTable, 1, 7, 14, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, high, high+1)
	}
	dense, pairs := buildCcoreSmallTables(NewLanguage(f))
	cells, sparse := 0, 0
	for state, row := range dense {
		cells += cap(row)
		if len(row) > 0 {
			if row[high] != 7 || row[12] != 7 || row[13] != 0 || len(pairs[state]) != 1 {
				t.Fatalf("state %d: a wrong dense row", state)
			}
			continue
		}
		sparse++
		if n := len(pairs[state]); n != 14 || pairs[state][0] != (ccore.SmallPair{Sym: 1, Val: 7}) || pairs[state][n-2].Sym != high {
			t.Fatalf("state %d without a dense row: %v", state, pairs[state])
		}
	}
	if cells > maxDenseCells {
		t.Errorf("the dense rows take %d cells, more than %d", cells, maxDenseCells)
	}
	if dense[0] == nil || sparse == 0 {
		t.Errorf("%d of %d states have no dense row, want some", sparse, states)
	}
}

func TestBuildCcoreSmallTablesSharedOffsetsAndModes(t *testing.T) {
	// Section 0: 10 terminal symbols (exceeds threshold 8) + 1 nonterminal (unsorted order).
	// Section 1: 2 symbols (below threshold 8, unsorted order).
	// Section 2: truncated group header.
	spt := []uint16{
		// section 0 at offset 0: group(val=2, 11 syms)
		1, 2, 11, 25, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1,
		// section 1 at offset 14: group(val=3, 2 syms: 9, 2)
		1, 3, 2, 9, 2,
		// section 2 at offset 19: claims 1 group, header truncated
		1, 5,
	}
	lang := NewLanguage(&LanguageFields{
		SymbolCount:        30,
		TokenCount:         20,
		StateCount:         5,
		SmallParseTable:    spt,
		SmallParseTableMap: []uint32{0, 0, 14, 14, 19},
	})
	toks, pairs := buildCcoreSmallTables(lang)
	if len(toks[0]) != 20 || len(toks[1]) != 20 {
		t.Fatalf("expected dense rows of len 20: %d %d", len(toks[0]), len(toks[1]))
	}
	if toks[0][1] != 2 || toks[0][10] != 2 || toks[0][11] != 0 {
		t.Fatalf("unexpected dense row values: [1]=%d [10]=%d [11]=%d", toks[0][1], toks[0][10], toks[0][11])
	}
	if len(pairs[0]) != 1 || pairs[0][0].Sym != 25 || pairs[0][0].Val != 2 {
		t.Fatalf("unexpected overflow pairs[0]: %+v", pairs[0])
	}
	if len(toks[2]) != 0 || len(pairs[2]) != 2 || pairs[2][0].Sym != 2 || pairs[2][1].Sym != 9 {
		t.Fatalf("unexpected sparse state[2]: toks=%v pairs=%+v", toks[2], pairs[2])
	}
	if len(toks[4]) != 0 || len(pairs[4]) != 0 {
		t.Fatalf("truncated state should have no overflow pairs: toks=%v pairs=%+v", toks[4], pairs[4])
	}

	// Compact dense mode (> ccoreCompactSmallTokenMinTokens): row is trimmed to maxSym+1
	// and nonterminals remain in overflow pairs.
	compact := NewLanguage(&LanguageFields{
		LanguageName:       "large_token_grammar",
		TokenCount:         600,
		SymbolCount:        720,
		LargeStateCount:    1,
		SmallParseTableMap: []uint32{0},
		SmallParseTable: []uint16{
			2,
			11, 13, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13,
			17, 1, 700,
		},
	})
	ctoks, cpairs := buildCcoreSmallTables(compact)
	if len(ctoks) != 1 || len(ctoks[0]) != 14 {
		t.Fatalf("compact dense row len = %d (rows=%d), want 14", len(ctoks[0]), len(ctoks))
	}
	if ctoks[0][1] != 11 || ctoks[0][13] != 11 || ctoks[0][0] != 0 {
		t.Fatalf("unexpected compact dense row values: [0]=%d [1]=%d [13]=%d", ctoks[0][0], ctoks[0][1], ctoks[0][13])
	}
	if len(cpairs) != 1 || len(cpairs[0]) != 1 || cpairs[0][0].Sym != 700 || cpairs[0][0].Val != 17 {
		t.Fatalf("unexpected compact overflow pairs: %+v", cpairs)
	}
}
