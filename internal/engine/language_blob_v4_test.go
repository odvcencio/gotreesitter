package engine

import (
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

func buildRichV4TestLanguageFields() *LanguageFields {
	f := buildRichTestLanguageFields()
	// Add duplicate symbol rows across multiple sections to exercise v4SmallModeInterned.
	// Section 0 (off 0): gc=2, (val=1, syms=[5,6,7]), (val=2, syms=[5,6,7])
	// Section 1 (off 11): gc=2, (val=3, syms=[10,12]), (val=4, syms=[5,6,7])
	// Section 2 (off 21): gc=1, (val=5, syms=[10,12])
	f.SmallParseTable = []uint16{
		2, 1, 3, 1, 2, 3, 2, 3, 1, 2, 3,
		2, 3, 2, 4, 5, 4, 3, 1, 2, 3,
		1, 5, 2, 4, 5,
	}
	f.SmallParseTableMap = []uint32{0, 11, 21, 0}
	f.StateCount = f.LargeStateCount + uint32(len(f.SmallParseTableMap))
	f.PrimaryStateIDs = make([]StateID, f.StateCount)
	for i := range f.PrimaryStateIDs {
		f.PrimaryStateIDs[i] = StateID(i)
	}
	f.LexModes = make([]LexMode, f.StateCount)
	for i := range f.LexModes {
		f.LexModes[i] = LexMode{LexState: 2}
	}

	// Add sorted, nil, empty non-nil, and duplicate unsorted/overlapping/Hi<Lo lex states.
	unsortedDup := []LexTransition{
		{Lo: 'z', Hi: 'z', NextState: 2, Skip: false},
		{Lo: 'a', Hi: 'm', NextState: 1, Skip: true},
		{Lo: 'f', Hi: 'p', NextState: 3, Skip: false}, // overlaps prior range
		{Lo: 20, Hi: 10, NextState: 4, Skip: true},   // Hi < Lo preserved losslessly
	}
	unsortedDupCopy := append([]LexTransition(nil), unsortedDup...)
	f.LexStates = []LexState{
		{Default: -1, EOF: -1, Transitions: nil},
		{Default: -1, EOF: -1, Transitions: []LexTransition{}},
		{AcceptToken: 1, Default: -1, EOF: -1, Transitions: []LexTransition{
			{Lo: 'a', Hi: 'z', NextState: 2, Skip: false},
		}},
		{AcceptToken: 2, AcceptPriority: -3, Skip: true, Default: 1, EOF: 0, Transitions: unsortedDup},
		{AcceptToken: 3, AcceptPriority: 5, AcceptEOF: true, Default: -1, EOF: -1, Transitions: unsortedDupCopy},
		{Default: -1, EOF: -1, Transitions: []LexTransition{
			{Lo: 50, Hi: 60, NextState: 1, Skip: false},
			{Lo: 50, Hi: 55, NextState: 2, Skip: true},
		}},
	}
	// Mark state 0 (no acceptance, no Skip, no AcceptEOF) as a GTSLEX end state.
	if err := f.SetLexerEndStates([]uint32{0}); err != nil {
		panic(err)
	}
	return f
}

func TestEncodeDecodeV4RoundTripAllFields(t *testing.T) {
	fields := buildRichV4TestLanguageFields()
	lang := NewLanguage(fields)

	rawV4, err := EncodeLanguageBlobV4Payload(lang)
	if err != nil {
		t.Fatalf("EncodeLanguageBlobV4Payload: %v", err)
	}
	gotRaw, err := DecodeLanguageBlobV4Payload(rawV4)
	if err != nil {
		t.Fatalf("DecodeLanguageBlobV4Payload: %v", err)
	}
	wantRaw := *fields
	wantRaw.LexerEndStates = nil // GTSLEX end states live in the outer wrapper, not the raw payload.
	compareFields(t, gotRaw, &wantRaw)

	// Verify V4 unsorted slices are independent (no aliasing across duplicate states).
	if len(gotRaw.LexStates) > 4 && len(gotRaw.LexStates[3].Transitions) > 0 {
		origLo := gotRaw.LexStates[4].Transitions[0].Lo
		gotRaw.LexStates[3].Transitions[0].Lo = origLo + 1
		if gotRaw.LexStates[4].Transitions[0].Lo != origLo {
			t.Fatal("duplicate unsorted lex states share backing array")
		}
		gotRaw.LexStates[3].Transitions[0].Lo = origLo
	}

	blob, err := EncodeLanguageBlobV4(lang, "v4-unit-test")
	if err != nil {
		t.Fatalf("EncodeLanguageBlobV4: %v", err)
	}
	if !bytes.Contains(blob[:64], []byte("GTSV4")) {
		t.Fatalf("blob missing GTSV4 magic: %q", blob[:32])
	}
	if _, err := gzip.NewReader(bytes.NewReader(blob)); err == nil {
		t.Fatal("legacy gzip reader accepted GTSV4 blob")
	}

	loaded, err := LoadLanguage(blob)
	if err != nil {
		t.Fatalf("LoadLanguage(v4): %v", err)
	}
	if got := loaded.BlobInfo(); !got.HasHeader || got.GeneratorVersion != "v4-unit-test" {
		t.Fatalf("BlobInfo = %+v, want HasHeader=true GeneratorVersion=v4-unit-test", got)
	}
	gotContent, err := DecodeLanguageBlobContent(blob)
	if err != nil {
		t.Fatalf("DecodeLanguageBlobContent(v4): %v", err)
	}
	compareFields(t, gotContent, fields)
	if endStates, err := gotContent.lexerEndStateList(); err != nil || len(endStates) != 1 || endStates[0] != 0 {
		t.Fatalf("GTSLEX end states lost: %v err=%v", endStates, err)
	}

	// Empty and nil SmallParseTable/LexStates round-trip cleanly.
	minimal := &LanguageFields{
		LanguageName:       "v4_empty",
		SmallParseTable:    nil,
		SmallParseTableMap: nil,
		LexStates:          []LexState{},
		KeywordLexStates:   nil,
	}
	minBlob, err := EncodeLanguageBlobV4(NewLanguage(minimal), "v4-min")
	if err != nil {
		t.Fatalf("EncodeLanguageBlobV4(minimal): %v", err)
	}
	minGot, err := DecodeLanguageBlobContent(minBlob)
	if err != nil {
		t.Fatalf("DecodeLanguageBlobContent(minimal): %v", err)
	}
	compareFields(t, minGot, minimal)
}

func TestEncodeDecodeV4Deterministic(t *testing.T) {
	lang := NewLanguage(buildRichV4TestLanguageFields())
	first, err := EncodeLanguageBlobV4(lang, "v4-det")
	if err != nil {
		t.Fatalf("EncodeLanguageBlobV4: %v", err)
	}
	for i := 0; i < 15; i++ {
		got, err := EncodeLanguageBlobV4(lang, "v4-det")
		if err != nil {
			t.Fatalf("EncodeLanguageBlobV4 run %d: %v", i, err)
		}
		if !bytes.Equal(first, got) {
			t.Fatalf("run %d: v4 encoding is nondeterministic", i)
		}
	}
}

func TestUnwrapAndDecodeV4RejectsMalformedInputs(t *testing.T) {
	if _, err := WrapLanguageBlobV4([]byte("not-gzip")); err == nil {
		t.Fatal("WrapLanguageBlobV4 accepted non-gzip payload")
	}

	cases := []struct {
		name string
		data []byte
	}{
		{"truncated magic", []byte("GTSV4\x00")},
		{"bad version", []byte{'G', 'T', 'S', 'V', '4', 0, 0, 2, 0x1f, 0x8b}},
		{"non-gzip payload", []byte{'G', 'T', 'S', 'V', '4', 0, 0, 1, 'x', 'y'}},
	}
	for _, tc := range cases {
		if _, isV4, err := UnwrapLanguageBlobV4(tc.data); !isV4 || err == nil {
			t.Errorf("%s: got (isV4=%t, err=%v), want (true, error)", tc.name, isV4, err)
		}
	}

	if _, isV4, err := UnwrapLanguageBlobV4([]byte("GTSV3\x00\x00\x01")); isV4 || err != nil {
		t.Errorf("GTSV3 prefix treated as V4: isV4=%t err=%v", isV4, err)
	}

	rawV4, err := EncodeLanguageBlobV4Payload(NewLanguage(buildRichV4TestLanguageFields()))
	if err != nil {
		t.Fatal(err)
	}

	// Trailing bytes rejected.
	if _, err := DecodeLanguageBlobV4Payload(append(append([]byte(nil), rawV4...), 0x42)); err == nil {
		t.Fatal("DecodeLanguageBlobV4Payload accepted trailing bytes")
	}
	// Truncated prefixes rejected.
	for _, cut := range []int{0, 1, 4, len(rawV4) / 2, len(rawV4) - 1} {
		if _, err := DecodeLanguageBlobV4Payload(rawV4[:cut]); err == nil {
			t.Fatalf("DecodeLanguageBlobV4Payload accepted truncated input (%d bytes)", cut)
		}
	}
	// V3 decoder strictly rejects V4 payload (contains v4SmallModeInterned / v4LexModeColumnar).
	if _, err := decodeLanguageFieldsV3(rawV4); err == nil {
		t.Fatal("V3 decoder accepted V4 sub-modes")
	}

	// Unknown modes rejected.
	if _, _, err := decodeSmallTablesV4([]byte{99}, newV3AllocBudget()); err == nil {
		t.Fatal("decodeSmallTablesV4 accepted unknown mode 99")
	}
	if _, err := decodeLexStatesV4([]byte{99}, newV3AllocBudget()); err == nil {
		t.Fatal("decodeLexStatesV4 accepted unknown mode 99")
	}

	// Build a minimal V4 small_tables payload and check declared-length mismatch.
	makeSmall := func(declaredLen uint64) []byte {
		var dictLen, dictSym, gc, val, symID, mp v3Writer
		dictLen.u(1)
		dictLen.u(1)
		dictSym.s(7)
		gc.u(1)
		gc.u(1)
		val.s(3)
		symID.u(0)
		mp.u(1)
		mp.s(0)
		var out v3Writer
		out.byte(v4SmallModeInterned)
		out.u(declaredLen)
		out.bytes(dictLen.finish())
		out.bytes(dictSym.finish())
		out.bytes(gc.finish())
		out.bytes(val.finish())
		out.bytes(symID.finish())
		out.bytes(mp.finish())
		return out.finish()
	}
	if _, _, err := decodeSmallTablesV4(makeSmall(4), newV3AllocBudget()); err != nil {
		t.Fatalf("valid minimal v4 small_tables failed: %v", err)
	}
	if _, _, err := decodeSmallTablesV4(makeSmall(3), newV3AllocBudget()); err == nil {
		t.Fatal("decodeSmallTablesV4 accepted under-declared totalSptLen")
	}
	if _, _, err := decodeSmallTablesV4(makeSmall(5), newV3AllocBudget()); err == nil {
		t.Fatal("decodeSmallTablesV4 accepted over-declared totalSptLen")
	}

	// Build minimal V4 lex_states payloads checking bad flag bits and nil+unsorted conflict.
	makeLexWithFlag := func(flag byte) []byte {
		var flagS, tokS, prioS, defS, eofS, listIDS v3Writer
		flagS.byte(flag)
		tokS.u(0)
		prioS.s(0)
		defS.s(-1)
		eofS.s(-1)
		var rsLenS, rsLoS, rsSpanS v3Writer
		rsLenS.u(0)
		var ulCntS, ulTgtS, ulSkipS, ulRsIDS v3Writer
		ulCntS.u(0)
		var uuListIDS, uuCntS, uuLoS, uuSpanS, uuNextS v3Writer
		uuCntS.u(0)
		var out v3Writer
		out.byte(v4LexModeColumnar)
		out.u(1)
		out.bytes(flagS.finish())
		out.bytes(tokS.finish())
		out.bytes(prioS.finish())
		out.bytes(defS.finish())
		out.bytes(eofS.finish())
		out.bytes(listIDS.finish())
		out.bytes(rsLenS.finish())
		out.bytes(rsLoS.finish())
		out.bytes(rsSpanS.finish())
		out.bytes(ulCntS.finish())
		out.bytes(ulTgtS.finish())
		out.bytes(ulSkipS.finish())
		out.bytes(ulRsIDS.finish())
		out.bytes(uuListIDS.finish())
		out.bytes(uuCntS.finish())
		out.bytes(uuLoS.finish())
		out.bytes(uuSpanS.finish())
		out.bytes(uuNextS.finish())
		out.bytes(nil)
		return out.finish()
	}
	if _, err := decodeLexStatesV4(makeLexWithFlag(0x10), newV3AllocBudget()); err == nil {
		t.Fatal("decodeLexStatesV4 accepted unknown high flag bit")
	}
	if _, err := decodeLexStatesV4(makeLexWithFlag(4|8), newV3AllocBudget()); err == nil {
		t.Fatal("decodeLexStatesV4 accepted conflicting nil and unsorted flags")
	}
}

func TestV4RejectsSmallTableExpansionBomb(t *testing.T) {
	// One dictionary row of 10,000 syms referenced 1,000 times = ~20 MiB declared expansion.
	const rowLen = 10_000
	const groups = 1_000
	var dictLen, dictSym, gc, val, symID, mp v3Writer
	dictLen.u(1)
	dictLen.u(rowLen)
	for k := 0; k < rowLen; k++ {
		dictSym.s(0)
	}
	gc.u(1)
	gc.u(groups)
	for g := 0; g < groups; g++ {
		val.s(0)
		symID.u(0)
	}
	mp.u(1)
	mp.s(0)

	var out v3Writer
	out.byte(v4SmallModeInterned)
	out.u(uint64(1 + groups*(2+rowLen))) // exceeds maxSaneLanguageTableCount (4M)
	out.bytes(dictLen.finish())
	out.bytes(dictSym.finish())
	out.bytes(gc.finish())
	out.bytes(val.finish())
	out.bytes(symID.finish())
	out.bytes(mp.finish())

	if _, _, err := decodeSmallTablesV4(out.finish(), newV3AllocBudget()); err == nil {
		t.Fatal("expected small-table expansion bomb error")
	}

	// Also test under maxSaneLanguageTableCount but exceeding a tight alloc budget.
	var smallOut v3Writer
	smallOut.byte(v4SmallModeInterned)
	smallOut.u(uint64(1 + 10*(2+rowLen)))
	var gc2, val2, symID2 v3Writer
	gc2.u(1)
	gc2.u(10)
	for g := 0; g < 10; g++ {
		val2.s(0)
		symID2.u(0)
	}
	smallOut.bytes(dictLen.finish())
	smallOut.bytes(dictSym.finish())
	smallOut.bytes(gc2.finish())
	smallOut.bytes(val2.finish())
	smallOut.bytes(symID2.finish())
	smallOut.bytes(mp.finish())

	tight := &v3AllocBudget{remaining: 4096}
	if _, _, err := decodeSmallTablesV4(smallOut.finish(), tight); err == nil {
		t.Fatal("expected budget exhaustion on small-table expansion bomb")
	}
}

func TestV4RejectsLexUnsortedExpansionBomb(t *testing.T) {
	// One unsorted list of 1,000 transitions referenced by 500 states = 500,000 * 24 B = 12 MiB.
	const listLen = 1_000
	const nStates = 500
	var flagS, tokS, prioS, defS, eofS, listIDS, uuListIDS v3Writer
	for i := 0; i < nStates; i++ {
		flagS.byte(8) // unsorted
		tokS.u(0)
		prioS.s(0)
		defS.s(int64(-1 - i))
		eofS.s(int64(-1 - i))
		uuListIDS.u(0)
	}
	var rsLenS, rsLoS, rsSpanS v3Writer
	rsLenS.u(0)
	var ulCntS, ulTgtS, ulSkipS, ulRsIDS v3Writer
	ulCntS.u(0)
	var uuCntS, uuLoS, uuSpanS, uuNextS v3Writer
	uuCntS.u(1)
	uuCntS.u(listLen)
	for k := 0; k < listLen; k++ {
		uuLoS.s(0)
		uuSpanS.s(0)
		uuNextS.s(0)
	}
	uuSkipBytes := make([]byte, (listLen+7)/8)

	var out v3Writer
	out.byte(v4LexModeColumnar)
	out.u(nStates)
	out.bytes(flagS.finish())
	out.bytes(tokS.finish())
	out.bytes(prioS.finish())
	out.bytes(defS.finish())
	out.bytes(eofS.finish())
	out.bytes(listIDS.finish())
	out.bytes(rsLenS.finish())
	out.bytes(rsLoS.finish())
	out.bytes(rsSpanS.finish())
	out.bytes(ulCntS.finish())
	out.bytes(ulTgtS.finish())
	out.bytes(ulSkipS.finish())
	out.bytes(ulRsIDS.finish())
	out.bytes(uuListIDS.finish())
	out.bytes(uuCntS.finish())
	out.bytes(uuLoS.finish())
	out.bytes(uuSpanS.finish())
	out.bytes(uuNextS.finish())
	out.bytes(uuSkipBytes)

	payload := out.finish()
	// Budget comfortably fits the unique list (24 KB) and headers (~24 KB),
	// but rejects the 12 MiB shared-list assembly expansion in Pass 1.
	tight := &v3AllocBudget{remaining: 256 * 1024}
	_, err := decodeLexStatesV4(payload, tight)
	if err == nil {
		t.Fatal("expected budget exhaustion on unsorted lex expansion bomb")
	}
	if !strings.Contains(err.Error(), "budget") && !strings.Contains(err.Error(), "limit") && !strings.Contains(err.Error(), "exceed") {
		// Ensure it failed cleanly on allocation reservation rather than EOF/corruption.
		t.Fatalf("unexpected error for lex expansion bomb: %v", err)
	}

	// Test mismatched uuSkipBytes length.
	var shortOut v3Writer
	shortOut.byte(v4LexModeColumnar)
	shortOut.u(1)
	var f1, t1, p1, d1, e1, l1, ul1 v3Writer
	f1.byte(8)
	t1.u(0)
	p1.s(0)
	d1.s(-1)
	e1.s(-1)
	ul1.u(0)
	var uuc, uul, uus, uun v3Writer
	uuc.u(1)
	uuc.u(9)
	for k := 0; k < 9; k++ {
		uul.s(0)
		uus.s(0)
		uun.s(0)
	}
	shortOut.bytes(f1.finish())
	shortOut.bytes(t1.finish())
	shortOut.bytes(p1.finish())
	shortOut.bytes(d1.finish())
	shortOut.bytes(e1.finish())
	shortOut.bytes(l1.finish())
	shortOut.bytes(rsLenS.finish())
	shortOut.bytes(rsLoS.finish())
	shortOut.bytes(rsSpanS.finish())
	shortOut.bytes(ulCntS.finish())
	shortOut.bytes(ulTgtS.finish())
	shortOut.bytes(ulSkipS.finish())
	shortOut.bytes(ulRsIDS.finish())
	shortOut.bytes(ul1.finish())
	shortOut.bytes(uuc.finish())
	shortOut.bytes(uul.finish())
	shortOut.bytes(uus.finish())
	shortOut.bytes(uun.finish())
	shortOut.bytes([]byte{0}) // need 2 bytes for 9 transitions
	if _, err := decodeLexStatesV4(shortOut.finish(), newV3AllocBudget()); err == nil {
		t.Fatal("decodeLexStatesV4 accepted truncated uuSkipBytes")
	}
}
