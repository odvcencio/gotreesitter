package engine

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"slices"
	"sort"

	"github.com/odvcencio/gotreesitter/internal/lexrun"
)

// languageBlobV3Magic identifies a structured, compressed GTSV3 grammar blob.
// Its leading bytes intentionally differ from gzip (0x1f 0x8b) and GTSBLOB\0
// so runtimes without GTSV3 support fail closed at gzip.NewReader or envelope unwrap.
var languageBlobV3Magic = [8]byte{'G', 'T', 'S', 'V', '3', 0, 0, 1}

const languageBlobV3FormatVersion uint16 = 1

const (
	v3ParseTableNil byte = 0
	v3ParseTableP1  byte = 1
	v3ParseTableP2  byte = 2
	v3ParseTableP3  byte = 3
)

const (
	v3SmallModeRaw        byte = 0
	v3SmallModeEmptyOrNil byte = 1
	v3SmallModeStructured byte = 2
)

const (
	v3LexModeNil        byte = 0
	v3LexModeEmpty      byte = 1
	v3LexModeStructured byte = 2
)

// WrapLanguageBlobV3 wraps a standard RFC 1952 gzip stream holding a
// GTSV3-encoded Language payload.
func WrapLanguageBlobV3(compressed []byte) ([]byte, error) {
	if !hasGzipHeader(compressed) {
		return nil, fmt.Errorf("wrap language blob v3: payload is not gzip data")
	}
	out := make([]byte, len(languageBlobV3Magic)+len(compressed))
	copy(out, languageBlobV3Magic[:])
	copy(out[len(languageBlobV3Magic):], compressed)
	return out, nil
}

// UnwrapLanguageBlobV3 checks whether data carries a GTSV3 header. If it does
// not match the GTSV3 prefix, it returns (data, false, nil) so callers can fall
// back to the legacy envelope/gob path.
func UnwrapLanguageBlobV3(data []byte) (compressed []byte, isV3 bool, err error) {
	if !bytes.HasPrefix(data, languageBlobV3Magic[:6]) {
		return data, false, nil
	}
	if len(data) < len(languageBlobV3Magic) {
		return nil, true, fmt.Errorf("unwrap language blob v3: truncated header: got %d bytes, need %d", len(data), len(languageBlobV3Magic))
	}
	ver := binary.BigEndian.Uint16(data[6:8])
	if ver != languageBlobV3FormatVersion {
		return nil, true, fmt.Errorf("unwrap language blob v3: unsupported format version %d", ver)
	}
	payload := data[len(languageBlobV3Magic):]
	if !hasGzipHeader(payload) {
		return nil, true, fmt.Errorf("unwrap language blob v3: payload is not gzip data")
	}
	return payload, true, nil
}

// EncodeLanguageBlobV3 serializes lang in the structured GTSV3 format using
// standard-library gzip at BestCompression, with optional GTSLEX end states
// and GTSVER1 version header matching EncodeLanguageBlobWithGenerator.
func EncodeLanguageBlobV3(lang *Language, generatorVersion string) ([]byte, error) {
	return EncodeLanguageBlobV3WithCompressor(lang, generatorVersion, gzipBestCompression)
}

func gzipBestCompression(raw []byte) ([]byte, error) {
	var out bytes.Buffer
	gzw, err := gzip.NewWriterLevel(&out, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := gzw.Write(raw); err != nil {
		_ = gzw.Close()
		return nil, err
	}
	if err := gzw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// EncodeLanguageBlobV3WithCompressor serializes lang in GTSV3 format using a
// caller-supplied deterministic RFC 1952 gzip compressor (for example gzip-9 or
// Zopfli via pigz -11). If compress is nil, standard-library gzip BestCompression
// is used.
func EncodeLanguageBlobV3WithCompressor(lang *Language, generatorVersion string, compress func(raw []byte) ([]byte, error)) ([]byte, error) {
	if compress == nil {
		compress = gzipBestCompression
	}
	raw, endStates, err := encodeLanguageBlobV3PayloadWithEndStates(lang)
	if err != nil {
		return nil, err
	}
	compressed, err := compress(raw)
	if err != nil {
		return nil, fmt.Errorf("compress language blob v3: %w", err)
	}
	wrapped, err := WrapLanguageBlobV3(compressed)
	if err != nil {
		return nil, fmt.Errorf("finalize language blob v3: %w", err)
	}

	minVersion := baseBlobRuntimeVersion
	if len(endStates) != 0 {
		wrapped = lexrun.WrapBuiltinEndStates(wrapped, endStates)
		minVersion = lexrun.BuiltinEndBlobRuntimeVersion
	}
	headered, err := WrapLanguageBlobVersionHeader(wrapped, minVersion, generatorVersion)
	if err != nil {
		return nil, fmt.Errorf("finalize language blob v3: %w", err)
	}
	return headered, nil
}

// EncodeLanguageBlobV3Payload serializes lang's table payload into the raw,
// uncompressed GTSV3 byte representation.
func EncodeLanguageBlobV3Payload(lang *Language) ([]byte, error) {
	raw, _, err := encodeLanguageBlobV3PayloadWithEndStates(lang)
	return raw, err
}

func encodeLanguageBlobV3PayloadWithEndStates(lang *Language) ([]byte, []uint32, error) {
	f, endStates, err := snapshotLanguageFieldsAndEndStates(lang)
	if err != nil {
		return nil, nil, err
	}
	raw := encodeLanguageFieldsV3(f)
	return raw, endStates, nil
}

func snapshotLanguageFieldsAndEndStates(l *Language) (*LanguageFields, []uint32, error) {
	if l == nil {
		return &LanguageFields{}, nil, nil
	}
	lexStates := l.lexStates()
	var endStates []uint32
	for i, marked := range l.lexerEndStates {
		if !marked {
			continue
		}
		if i >= len(lexStates) {
			return nil, nil, fmt.Errorf("encode language blob: lexer end state %d outside LexStates", i)
		}
		state := &lexStates[i]
		if state.AcceptToken != 0 || state.Skip || state.AcceptEOF {
			return nil, nil, fmt.Errorf("encode language blob: lexer end state %d already has an acceptance", i)
		}
		endStates = append(endStates, uint32(i))
	}

	lsg := l.copyLargeStateGotos()
	layoutFallback, hasLayoutFallback := l.layoutFallbackLexState()

	return &LanguageFields{
		LanguageName:                   l.langName(),
		GeneratedByGrammargen:          l.generatedByGrammargen(),
		LanguageVersion:                l.languageVersion(),
		SymbolCount:                    l.symbolCount(),
		TokenCount:                     l.tokenCount(),
		ExternalTokenCount:             l.externalTokenCount(),
		StateCount:                     l.stateCount(),
		LargeStateCount:                l.largeStateCount(),
		FieldCount:                     l.fieldCount(),
		ProductionIDCount:              l.productionIDCount(),
		SymbolNames:                    l.symbolNames(),
		SymbolMetadata:                 l.symbolMetadata(),
		FieldNames:                     l.fieldNames(),
		ParseTable:                     l.parseTable(),
		SmallParseTable:                l.smallParseTable(),
		SmallParseTableMap:             l.smallParseTableMap(),
		ParseActions:                   l.parseActions(),
		LargeStateGotos:                lsg,
		LexModes:                       l.lexModes(),
		LexStates:                      lexStates,
		KeywordLexStates:               l.keywordLexStates(),
		KeywordCaptureToken:            l.keywordCaptureToken(),
		LayoutFallbackLexState:         layoutFallback,
		HasLayoutFallbackLexState:      hasLayoutFallback,
		FieldMapSlices:                 l.fieldMapSlices(),
		FieldMapEntries:                l.fieldMapEntries(),
		AliasSequences:                 l.aliasSequences(),
		ProductionSignatures:           l.productionSignatures(),
		PrimaryStateIDs:                l.primaryStateIDs(),
		ReservedWords:                  l.reservedWords(),
		MaxReservedWordSetSize:         l.maxReservedWordSetSize(),
		SupertypeSymbols:               l.supertypeSymbols(),
		SupertypeMapSlices:             l.supertypeMapSlices(),
		SupertypeMapEntries:            l.supertypeMapEntries(),
		HiddenChoicePassthroughSymbols: l.hiddenChoicePassthroughSymbols(),
		Metadata:                       l.metadata(),
		ExternalSymbols:                l.externalSymbols(),
		ImmediateTokens:                l.immediateTokens(),
		ZeroWidthTokens:                l.zeroWidthTokens(),
		ExternalLexStates:              l.externalLexStates(),
		InitialState:                   l.initialState(),
		NonTerminalAliasMap:            l.nonTerminalAliasMap(),
	}, endStates, nil
}

// ---------- Low-level stream writer & checked reader ----------

type v3Writer struct {
	b   bytes.Buffer
	tmp [binary.MaxVarintLen64]byte
}

func (w *v3Writer) u(v uint64) {
	n := binary.PutUvarint(w.tmp[:], v)
	w.b.Write(w.tmp[:n])
}

func (w *v3Writer) s(v int64) {
	n := binary.PutVarint(w.tmp[:], v)
	w.b.Write(w.tmp[:n])
}

func (w *v3Writer) byte(v byte) {
	w.b.WriteByte(v)
}

func (w *v3Writer) bytes(p []byte) {
	w.u(uint64(len(p)))
	w.b.Write(p)
}

func (w *v3Writer) rawBytes(p []byte) {
	w.b.Write(p)
}

func (w *v3Writer) finish() []byte {
	return w.b.Bytes()
}

type v3AllocBudget struct {
	remaining int64
}

func newV3AllocBudget() *v3AllocBudget {
	limit := currentMaxDecompressedBlobSize()
	if limit <= 0 {
		limit = 64 * 1024 * 1024
	}
	budget := limit * 8
	const minBudget = 256 * 1024 * 1024
	if budget < minBudget {
		budget = minBudget
	}
	return &v3AllocBudget{remaining: budget}
}

func (b *v3AllocBudget) reserve(count int, elemBytes int64) error {
	if count < 0 {
		return fmt.Errorf("negative slice count %d", count)
	}
	if count == 0 {
		return nil
	}
	c := int64(count)
	if elemBytes > 0 {
		if c <= 1<<40 && elemBytes <= 1<<20 {
			need := c * elemBytes
			if need > b.remaining {
				return fmt.Errorf("allocation budget exceeded: count=%d elem=%d remaining=%d", count, elemBytes, b.remaining)
			}
			b.remaining -= need
			return nil
		}
		if c > b.remaining/elemBytes {
			return fmt.Errorf("allocation budget exceeded: count=%d elem=%d remaining=%d", count, elemBytes, b.remaining)
		}
	}
	b.remaining -= c * elemBytes
	return nil
}

type v3Reader struct {
	data   []byte
	pos    int
	err    error
	budget *v3AllocBudget
}

func newV3Reader(data []byte, budget *v3AllocBudget) *v3Reader {
	return &v3Reader{data: data, budget: budget}
}

// fail keeps the first error and drops the input, so later reads return zero.
func (r *v3Reader) fail(format string, args ...any) {
	if r.err == nil {
		r.err = fmt.Errorf(format, args...)
		r.data, r.pos = nil, 0
	}
}

// u reads an unsigned varint. Nearly all of them fit in one byte.
func (r *v3Reader) u() uint64 {
	if r.pos < len(r.data) && r.data[r.pos] < 0x80 {
		r.pos++
		return uint64(r.data[r.pos-1])
	}
	return r.longU()
}

func (r *v3Reader) longU() uint64 {
	if r.err != nil {
		return 0
	}
	v, n := binary.Uvarint(r.data[r.pos:])
	if n <= 0 {
		r.fail("invalid uvarint at offset %d", r.pos)
		return 0
	}
	r.pos += n
	return v
}

func (r *v3Reader) uIntBounded(maxVal int) int {
	v := r.u()
	if r.err != nil {
		return 0
	}
	if v > uint64(maxVal) {
		r.fail("count %d exceeds bound %d", v, maxVal)
		return 0
	}
	return int(v)
}

// s reads a signed varint: an unsigned one with the sign in the lowest bit.
func (r *v3Reader) s() int64 {
	v := r.u()
	return int64(v>>1) ^ -int64(v&1)
}

func (r *v3Reader) byte() byte {
	if r.err != nil {
		return 0
	}
	if r.pos >= len(r.data) {
		r.fail("unexpected EOF at offset %d", r.pos)
		return 0
	}
	v := r.data[r.pos]
	r.pos++
	return v
}

func (r *v3Reader) slice() []byte {
	if r.err != nil {
		return nil
	}
	n := r.u()
	if r.err != nil {
		return nil
	}
	if n > uint64(len(r.data)-r.pos) {
		r.fail("slice length %d exceeds remaining %d bytes", n, len(r.data)-r.pos)
		return nil
	}
	end := r.pos + int(n)
	sub := r.data[r.pos:end]
	r.pos = end
	return sub
}

func (r *v3Reader) subReader() *v3Reader {
	return newV3Reader(r.slice(), r.budget)
}

func (r *v3Reader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || n > len(r.data)-r.pos {
		r.fail("requested %d bytes exceeds remaining %d", n, len(r.data)-r.pos)
		return nil
	}
	sub := r.data[r.pos : r.pos+n]
	r.pos += n
	return sub
}

func (r *v3Reader) rest() []byte {
	if r.err != nil {
		return nil
	}
	sub := r.data[r.pos:]
	r.pos = len(r.data)
	return sub
}

// varints returns the number of varints that are left.
func (r *v3Reader) varints() int {
	n := 0
	for _, b := range r.data[r.pos:] {
		if b < 0x80 {
			n++
		}
	}
	return n
}

func (r *v3Reader) reserve(count int, elemBytes int64) bool {
	if r.err != nil {
		return false
	}
	if err := r.budget.reserve(count, elemBytes); err != nil {
		r.fail("%v", err)
		return false
	}
	return true
}

func (r *v3Reader) done(section string) error {
	if r.err != nil {
		return fmt.Errorf("%s: %w", section, r.err)
	}
	if r.pos != len(r.data) {
		return fmt.Errorf("%s: %d trailing bytes", section, len(r.data)-r.pos)
	}
	return nil
}

func sliceNilTag(isNil bool, n int) uint64 {
	if isNil {
		return 0
	}
	return uint64(n) + 1
}

func boolMask(bs ...bool) byte {
	var m byte
	for i, b := range bs {
		if b {
			m |= 1 << i
		}
	}
	return m
}

// ---------- Strings ----------

func encodeStringsBlockV3(ss []string) []byte {
	var sb v3Writer
	sb.u(sliceNilTag(ss == nil, len(ss)))
	if len(ss) == 0 {
		return sb.finish()
	}
	hasNul := false
	for _, s := range ss {
		if bytes.IndexByte([]byte(s), 0) >= 0 {
			hasNul = true
			break
		}
	}
	if !hasNul {
		sb.byte(0)
		for _, s := range ss {
			sb.rawBytes([]byte(s))
			sb.byte(0)
		}
	} else {
		sb.byte(1)
		for _, s := range ss {
			sb.bytes([]byte(s))
		}
	}
	return sb.finish()
}

func decodeStringsBlockV3(p []byte, budget *v3AllocBudget) ([]string, error) {
	sr := newV3Reader(p, budget)
	tag := sr.uIntBounded(maxSaneLanguageTableCount + 1)
	if sr.err != nil {
		return nil, sr.err
	}
	if tag == 0 {
		return nil, sr.done("strings nil")
	}
	n := tag - 1
	if n == 0 {
		return []string{}, sr.done("strings empty")
	}
	if !sr.reserve(n, 16) {
		return nil, sr.err
	}
	mode := sr.byte()
	if sr.err != nil {
		return nil, sr.err
	}
	out := make([]string, n)
	switch mode {
	case 0:
		rest := sr.rest()
		start := 0
		for i := 0; i < n; i++ {
			idx := bytes.IndexByte(rest[start:], 0)
			if idx < 0 {
				return nil, fmt.Errorf("strings: missing NUL terminator at index %d", i)
			}
			out[i] = string(rest[start : start+idx])
			start += idx + 1
		}
		if start != len(rest) {
			return nil, fmt.Errorf("strings: %d trailing bytes after NUL block", len(rest)-start)
		}
		return out, nil
	case 1:
		for i := 0; i < n; i++ {
			out[i] = string(sr.slice())
		}
		return out, sr.done("strings prefixed")
	default:
		return nil, fmt.Errorf("strings: unknown mode %d", mode)
	}
}

// ---------- ParseTable P1 / P2 / P3 ----------

func encodeParseTableAdaptiveV3(pt [][]uint16) []byte {
	p1 := encodeParseTableP1V3(pt)
	if pt == nil {
		return p1
	}
	best := p1
	bestGz := gzip9LenV3(best)
	if p2, ok := encodeParseTableP2V3(pt); ok {
		if gz := gzip9LenV3(p2); gz < bestGz {
			best = p2
			bestGz = gz
		}
	}
	if p3, ok := encodeParseTableP3V3(pt); ok {
		if gz := gzip9LenV3(p3); gz < bestGz {
			best = p3
		}
	}
	return best
}

func gzip9LenV3(p []byte) int {
	var b bytes.Buffer
	w, err := gzip.NewWriterLevel(&b, gzip.BestCompression)
	if err != nil {
		return len(p)
	}
	_, _ = w.Write(p)
	_ = w.Close()
	return b.Len()
}

func encodeParseTableP1V3(pt [][]uint16) []byte {
	if pt == nil {
		var sb v3Writer
		sb.byte(v3ParseTableNil)
		return sb.finish()
	}
	var hdr, actS, cntS, colS v3Writer
	hdr.u(uint64(len(pt)))
	for _, row := range pt {
		if row == nil {
			hdr.u(0)
			continue
		}
		hdr.u(uint64(len(row) + 1))
		type kv struct {
			col uint16
			act uint16
		}
		var nonZero []kv
		for c, v := range row {
			if v != 0 {
				nonZero = append(nonZero, kv{uint16(c), v})
			}
		}
		sort.Slice(nonZero, func(i, j int) bool {
			if nonZero[i].act != nonZero[j].act {
				return nonZero[i].act < nonZero[j].act
			}
			return nonZero[i].col < nonZero[j].col
		})
		groups := 0
		for i := 0; i < len(nonZero); {
			j := i + 1
			for j < len(nonZero) && nonZero[j].act == nonZero[i].act {
				j++
			}
			groups++
			i = j
		}
		hdr.u(uint64(groups))
		var prevAct uint16
		for i := 0; i < len(nonZero); {
			j := i + 1
			for j < len(nonZero) && nonZero[j].act == nonZero[i].act {
				j++
			}
			act := nonZero[i].act
			if i == 0 {
				actS.u(uint64(act))
			} else {
				actS.u(uint64(act - prevAct - 1))
			}
			prevAct = act
			cntS.u(uint64(j - i))
			var prevCol uint16
			for k := i; k < j; k++ {
				if k == i {
					colS.u(uint64(nonZero[k].col))
				} else {
					colS.u(uint64(nonZero[k].col - prevCol - 1))
				}
				prevCol = nonZero[k].col
			}
			i = j
		}
	}
	var out v3Writer
	out.byte(v3ParseTableP1)
	out.bytes(hdr.finish())
	out.bytes(actS.finish())
	out.bytes(cntS.finish())
	out.bytes(colS.finish())
	return out.finish()
}

func decodeParseTableP1V3(sr *v3Reader) ([][]uint16, error) {
	hdr := sr.subReader()
	actS := sr.subReader()
	cntS := sr.subReader()
	colS := sr.subReader()
	if err := sr.done("parse_table P1 outer"); err != nil {
		return nil, err
	}
	n := hdr.uIntBounded(maxSaneLanguageTableCount)
	if !hdr.reserve(n, 24) {
		return nil, hdr.err
	}
	pt := make([][]uint16, n)
	for i := 0; i < n; i++ {
		wPlus := hdr.uIntBounded(maxOrdinarySymbolCount + 2)
		if hdr.err != nil {
			return nil, hdr.err
		}
		if wPlus == 0 {
			continue
		}
		w := wPlus - 1
		if !hdr.reserve(w, 2) {
			return nil, hdr.err
		}
		row := make([]uint16, w)
		groups := hdr.uIntBounded(w + 1)
		if hdr.err != nil {
			return nil, hdr.err
		}
		var prevAct uint32
		for g := 0; g < groups; g++ {
			deltaAct := actS.u()
			var act32 uint64
			if g == 0 {
				act32 = deltaAct
			} else {
				act32 = uint64(prevAct) + 1 + deltaAct
			}
			if act32 > 0xFFFF {
				return nil, fmt.Errorf("parse_table P1: action %d overflows uint16", act32)
			}
			act := uint16(act32)
			prevAct = uint32(act)
			cnt := cntS.uIntBounded(w)
			if cntS.err != nil {
				return nil, cntS.err
			}
			var prevCol uint32
			for k := 0; k < cnt; k++ {
				dc := colS.u()
				var col32 uint64
				if k == 0 {
					col32 = dc
				} else {
					col32 = uint64(prevCol) + 1 + dc
				}
				if col32 >= uint64(w) {
					return nil, fmt.Errorf("parse_table P1: col %d out of row width %d", col32, w)
				}
				prevCol = uint32(col32)
				row[int(col32)] = act
			}
		}
		pt[i] = row
	}
	if err := hdr.done("parse_table P1 hdr"); err != nil {
		return nil, err
	}
	if err := actS.done("parse_table P1 act"); err != nil {
		return nil, err
	}
	if err := cntS.done("parse_table P1 cnt"); err != nil {
		return nil, err
	}
	if err := colS.done("parse_table P1 col"); err != nil {
		return nil, err
	}
	return pt, nil
}

func encodeParseTableP2V3(pt [][]uint16) ([]byte, bool) {
	if pt == nil {
		return nil, false
	}
	if len(pt) == 0 {
		var sb v3Writer
		sb.byte(v3ParseTableP2)
		sb.byte(1)
		return sb.finish(), true
	}
	width := -1
	hasNil := false
	nilRows := make([]bool, len(pt))
	for i, r := range pt {
		if r == nil {
			hasNil = true
			nilRows[i] = true
			continue
		}
		if width == -1 {
			width = len(r)
		} else if len(r) != width {
			return nil, false
		}
	}
	if width <= 0 {
		return nil, false
	}

	var opS, valS v3Writer
	for col := 0; col < width; col++ {
		r := 0
		for r < len(pt) {
			var v uint16
			if pt[r] != nil {
				v = pt[r][col]
			}
			if v == 0 {
				start := r
				for r < len(pt) && (pt[r] == nil || pt[r][col] == 0) {
					r++
				}
				opS.u(uint64((r-start)-1) << 1)
				continue
			}
			start := r
			for r < len(pt) && pt[r] != nil && pt[r][col] == v {
				r++
			}
			if r-start >= 2 {
				opS.u(uint64(((r-start)-1)<<2) | 1)
				valS.u(uint64(v))
			} else {
				litStart := start
				r = start + 1
				for r < len(pt) && pt[r] != nil && pt[r][col] != 0 {
					if r+2 < len(pt) && pt[r+1] != nil && pt[r+2] != nil &&
						pt[r][col] == pt[r+1][col] && pt[r][col] == pt[r+2][col] {
						break
					}
					r++
				}
				opS.u(uint64(((r-litStart)-1)<<2) | 3)
				for k := litStart; k < r; k++ {
					valS.u(uint64(pt[k][col]))
				}
			}
		}
	}

	var out v3Writer
	out.byte(v3ParseTableP2)
	out.byte(2)
	out.u(uint64(len(pt)))
	out.u(uint64(width))
	if hasNil {
		out.byte(1)
		for i := 0; i < len(nilRows); i += 8 {
			var m byte
			for j := 0; j < 8 && i+j < len(nilRows); j++ {
				if nilRows[i+j] {
					m |= 1 << j
				}
			}
			out.byte(m)
		}
	} else {
		out.byte(0)
	}
	out.bytes(opS.finish())
	out.bytes(valS.finish())
	return out.finish(), true
}

func decodeParseTableP2V3(sr *v3Reader) ([][]uint16, error) {
	kind := sr.byte()
	if sr.err != nil {
		return nil, sr.err
	}
	if kind == 1 {
		return [][]uint16{}, sr.done("parse_table P2 empty")
	}
	if kind != 2 {
		return nil, fmt.Errorf("parse_table P2: unknown kind %d", kind)
	}
	rows := sr.uIntBounded(maxSaneLanguageTableCount)
	width := sr.uIntBounded(maxOrdinarySymbolCount + 1)
	hasNilFlag := sr.byte()
	if sr.err != nil {
		return nil, sr.err
	}
	if !sr.reserve(rows, 24) {
		return nil, sr.err
	}
	nilRows := make([]bool, rows)
	if hasNilFlag != 0 {
		nBytes := (rows + 7) / 8
		maskBytes := sr.take(nBytes)
		if sr.err != nil {
			return nil, sr.err
		}
		for i := 0; i < rows; i++ {
			nilRows[i] = maskBytes[i/8]&(1<<(i%8)) != 0
		}
	}
	opS := sr.subReader()
	valS := sr.subReader()
	if err := sr.done("parse_table P2 outer"); err != nil {
		return nil, err
	}

	nonNilRows := 0
	for _, isNil := range nilRows {
		if !isNil {
			nonNilRows++
		}
	}
	if nonNilRows > 0 && width > 0 {
		for i := 0; i < nonNilRows; i++ {
			if !sr.reserve(width, 2) {
				return nil, sr.err
			}
		}
	}

	pt := make([][]uint16, rows)
	for i := 0; i < rows; i++ {
		if !nilRows[i] {
			pt[i] = make([]uint16, width)
		}
	}

	for col := 0; col < width; col++ {
		r := 0
		for r < rows {
			op := opS.u()
			if opS.err != nil {
				return nil, opS.err
			}
			if op&1 == 0 {
				runU := (op >> 1) + 1
				if runU > uint64(rows-r) {
					return nil, fmt.Errorf("parse_table P2: zero run %d exceeds remaining rows %d", runU, rows-r)
				}
				r += int(runU)
				continue
			}
			cntU := (op >> 2) + 1
			if cntU > uint64(rows-r) {
				return nil, fmt.Errorf("parse_table P2: value run %d exceeds remaining rows %d", cntU, rows-r)
			}
			cnt := int(cntU)
			if op&2 == 0 {
				valU := valS.u()
				if valS.err != nil {
					return nil, valS.err
				}
				if valU > 0xFFFF {
					return nil, fmt.Errorf("parse_table P2: action %d overflows uint16", valU)
				}
				v := uint16(valU)
				for k := 0; k < cnt; k++ {
					if nilRows[r] {
						return nil, fmt.Errorf("parse_table P2: non-zero value written into nil row %d", r)
					}
					pt[r][col] = v
					r++
				}
			} else {
				for k := 0; k < cnt; k++ {
					valU := valS.u()
					if valS.err != nil {
						return nil, valS.err
					}
					if valU > 0xFFFF {
						return nil, fmt.Errorf("parse_table P2: action %d overflows uint16", valU)
					}
					if nilRows[r] {
						return nil, fmt.Errorf("parse_table P2: literal value written into nil row %d", r)
					}
					pt[r][col] = uint16(valU)
					r++
				}
			}
		}
	}
	if err := opS.done("parse_table P2 ops"); err != nil {
		return nil, err
	}
	if err := valS.done("parse_table P2 vals"); err != nil {
		return nil, err
	}
	return pt, nil
}

func encodeParseTableP3V3(pt [][]uint16) ([]byte, bool) {
	if pt == nil {
		return nil, false
	}
	width := -1
	for _, r := range pt {
		if r != nil {
			if width == -1 {
				width = len(r)
			} else if len(r) != width {
				return nil, false
			}
		}
	}
	if width <= 0 {
		return nil, false
	}
	const win = 32
	var hdr, baseS, cntS, colS, valS v3Writer
	hdr.u(uint64(len(pt)))
	hdr.u(uint64(width))
	for i, row := range pt {
		if row == nil {
			hdr.byte(0)
			continue
		}
		hdr.byte(1)
		bestBase := 0
		bestDiffs := 0
		for _, v := range row {
			if v != 0 {
				bestDiffs++
			}
		}
		for k := 1; k <= win && i-k >= 0; k++ {
			cand := pt[i-k]
			if cand == nil {
				continue
			}
			diffs := 0
			for c := 0; c < width; c++ {
				if row[c] != cand[c] {
					diffs++
					if diffs >= bestDiffs {
						break
					}
				}
			}
			if diffs < bestDiffs {
				bestDiffs = diffs
				bestBase = k
				if bestDiffs == 0 {
					break
				}
			}
		}
		baseS.u(uint64(bestBase))
		cntS.u(uint64(bestDiffs))
		var baseRow []uint16
		if bestBase > 0 {
			baseRow = pt[i-bestBase]
		}
		prevCol := -1
		for c := 0; c < width; c++ {
			var bv uint16
			if baseRow != nil {
				bv = baseRow[c]
			}
			if row[c] != bv {
				colS.u(uint64(c - prevCol - 1))
				prevCol = c
				valS.u(uint64(row[c]))
			}
		}
	}
	var out v3Writer
	out.byte(v3ParseTableP3)
	out.bytes(hdr.finish())
	out.bytes(baseS.finish())
	out.bytes(cntS.finish())
	out.bytes(colS.finish())
	out.bytes(valS.finish())
	return out.finish(), true
}

func decodeParseTableP3V3(sr *v3Reader) ([][]uint16, error) {
	hdr := sr.subReader()
	baseS := sr.subReader()
	cntS := sr.subReader()
	colS := sr.subReader()
	valS := sr.subReader()
	if err := sr.done("parse_table P3 outer"); err != nil {
		return nil, err
	}
	rows := hdr.uIntBounded(maxSaneLanguageTableCount)
	width := hdr.uIntBounded(maxOrdinarySymbolCount + 1)
	if hdr.err != nil {
		return nil, hdr.err
	}
	if !hdr.reserve(rows, 24) {
		return nil, hdr.err
	}
	pt := make([][]uint16, rows)
	for i := 0; i < rows; i++ {
		nonNil := hdr.byte()
		if hdr.err != nil {
			return nil, hdr.err
		}
		if nonNil == 0 {
			continue
		}
		if !hdr.reserve(width, 2) {
			return nil, hdr.err
		}
		row := make([]uint16, width)
		b := baseS.uIntBounded(i)
		if baseS.err != nil {
			return nil, baseS.err
		}
		if b > 0 {
			if pt[i-b] == nil {
				return nil, fmt.Errorf("parse_table P3: row %d references nil base row %d", i, i-b)
			}
			copy(row, pt[i-b])
		}
		diffs := cntS.uIntBounded(width)
		if cntS.err != nil {
			return nil, cntS.err
		}
		prevCol := -1
		for d := 0; d < diffs; d++ {
			dc := colS.u()
			if colS.err != nil {
				return nil, colS.err
			}
			if dc > uint64(width-prevCol-2) {
				return nil, fmt.Errorf("parse_table P3: column step %d overflows row width %d", dc, width)
			}
			c := prevCol + 1 + int(dc)
			prevCol = c
			valU := valS.u()
			if valS.err != nil {
				return nil, valS.err
			}
			if valU > 0xFFFF {
				return nil, fmt.Errorf("parse_table P3: action %d overflows uint16", valU)
			}
			row[c] = uint16(valU)
		}
		pt[i] = row
	}
	if err := hdr.done("parse_table P3 hdr"); err != nil {
		return nil, err
	}
	if err := baseS.done("parse_table P3 base"); err != nil {
		return nil, err
	}
	if err := cntS.done("parse_table P3 cnt"); err != nil {
		return nil, err
	}
	if err := colS.done("parse_table P3 col"); err != nil {
		return nil, err
	}
	if err := valS.done("parse_table P3 val"); err != nil {
		return nil, err
	}
	return pt, nil
}

func decodeParseTableV3(p []byte, budget *v3AllocBudget) ([][]uint16, error) {
	sr := newV3Reader(p, budget)
	mode := sr.byte()
	if sr.err != nil {
		return nil, sr.err
	}
	switch mode {
	case v3ParseTableNil:
		return nil, sr.done("parse_table nil")
	case v3ParseTableP1:
		return decodeParseTableP1V3(sr)
	case v3ParseTableP2:
		return decodeParseTableP2V3(sr)
	case v3ParseTableP3:
		return decodeParseTableP3V3(sr)
	default:
		return nil, fmt.Errorf("parse_table: unknown mode %d", mode)
	}
}

// ---------- SmallParseTable & SmallParseTableMap ----------

type smallTableSectionV3 struct {
	groupCount uint16
	vals       []uint16
	syms       [][]uint16
}

func tryEncodeSmallTablesV3(spt []uint16, sptMap []uint32) ([]byte, bool) {
	if len(spt) == 0 && len(sptMap) == 0 {
		var out v3Writer
		out.byte(v3SmallModeEmptyOrNil)
		out.byte(boolMask(spt == nil, sptMap == nil))
		return out.finish(), true
	}
	if len(spt) == 0 || len(sptMap) == 0 {
		return nil, false
	}

	offSet := make(map[uint32]int, len(sptMap))
	uniqueOffs := make([]uint32, 0, len(sptMap))
	for _, off := range sptMap {
		if int(off) >= len(spt) {
			return nil, false
		}
		if _, ok := offSet[off]; !ok {
			offSet[off] = 0
			uniqueOffs = append(uniqueOffs, off)
		}
	}
	sort.Slice(uniqueOffs, func(i, j int) bool { return uniqueOffs[i] < uniqueOffs[j] })
	if uniqueOffs[0] != 0 {
		return nil, false
	}
	for idx, off := range uniqueOffs {
		offSet[off] = idx
	}

	secs := make([]smallTableSectionV3, len(uniqueOffs))
	pos := 0
	for si, off := range uniqueOffs {
		if int(off) != pos || pos >= len(spt) {
			return nil, false
		}
		gc := spt[pos]
		pos++
		sec := smallTableSectionV3{
			groupCount: gc,
			vals:       make([]uint16, gc),
			syms:       make([][]uint16, gc),
		}
		for g := 0; g < int(gc); g++ {
			if pos+2 > len(spt) {
				return nil, false
			}
			sec.vals[g] = spt[pos]
			sc := int(spt[pos+1])
			pos += 2
			if pos+sc > len(spt) {
				return nil, false
			}
			row := make([]uint16, sc)
			copy(row, spt[pos:pos+sc])
			sec.syms[g] = row
			pos += sc
		}
		secs[si] = sec
	}
	if pos != len(spt) {
		return nil, false
	}

	var gcS, valS, scS, symS, mapS v3Writer
	gcS.u(uint64(len(secs)))
	for _, sec := range secs {
		gcS.u(uint64(sec.groupCount))
		var prevVal uint16
		for g, v := range sec.vals {
			if g == 0 {
				valS.s(int64(v))
			} else {
				valS.s(int64(v) - int64(prevVal))
			}
			prevVal = v
			row := sec.syms[g]
			scS.u(uint64(len(row)))
			var prevSym uint16
			for k, s := range row {
				if k == 0 {
					symS.s(int64(s))
				} else {
					symS.s(int64(s) - int64(prevSym) - 1)
				}
				prevSym = s
			}
		}
	}
	mapS.u(uint64(len(sptMap)))
	prevIdx := 0
	for i, off := range sptMap {
		idx := offSet[off]
		if i == 0 {
			mapS.s(int64(idx))
		} else {
			mapS.s(int64(idx - prevIdx - 1))
		}
		prevIdx = idx
	}

	var out v3Writer
	out.byte(v3SmallModeStructured)
	out.bytes(gcS.finish())
	out.bytes(valS.finish())
	out.bytes(scS.finish())
	out.bytes(symS.finish())
	out.bytes(mapS.finish())
	return out.finish(), true
}

func encodeSmallTablesV3(spt []uint16, sptMap []uint32) []byte {
	if b, ok := tryEncodeSmallTablesV3(spt, sptMap); ok {
		return b
	}
	var out v3Writer
	out.byte(v3SmallModeRaw)
	out.u(sliceNilTag(spt == nil, len(spt)))
	for _, v := range spt {
		out.u(uint64(v))
	}
	out.u(sliceNilTag(sptMap == nil, len(sptMap)))
	var prev uint32
	for _, v := range sptMap {
		out.s(int64(v) - int64(prev))
		prev = v
	}
	return out.finish()
}

func decodeSmallTablesV3(data []byte, budget *v3AllocBudget) ([]uint16, []uint32, error) {
	sr := newV3Reader(data, budget)
	mode := sr.byte()
	if sr.err != nil {
		return nil, nil, sr.err
	}
	switch mode {
	case v3SmallModeEmptyOrNil:
		mask := sr.byte()
		if err := sr.done("small_tables empty"); err != nil {
			return nil, nil, err
		}
		var spt []uint16
		var sptMap []uint32
		if mask&1 == 0 {
			spt = []uint16{}
		}
		if mask&2 == 0 {
			sptMap = []uint32{}
		}
		return spt, sptMap, nil
	case v3SmallModeRaw:
		var spt []uint16
		if n1 := sr.uIntBounded(maxSaneLanguageTableCount + 1); n1 > 0 {
			l1 := n1 - 1
			if !sr.reserve(l1, 2) {
				return nil, nil, sr.err
			}
			spt = make([]uint16, l1)
			for i := range spt {
				v := sr.u()
				if v > 0xFFFF {
					return nil, nil, fmt.Errorf("small_tables raw: entry %d overflows uint16", v)
				}
				spt[i] = uint16(v)
			}
		}
		var sptMap []uint32
		if n2 := sr.uIntBounded(maxSaneLanguageTableCount + 1); n2 > 0 {
			l2 := n2 - 1
			if !sr.reserve(l2, 4) {
				return nil, nil, sr.err
			}
			sptMap = make([]uint32, l2)
			var prev int64
			for i := range sptMap {
				prev += sr.s()
				if prev < 0 || prev > 0xFFFFFFFF {
					return nil, nil, fmt.Errorf("small_tables raw: offset %d out of uint32 range", prev)
				}
				sptMap[i] = uint32(prev)
			}
		}
		return spt, sptMap, sr.done("small_tables raw")
	case v3SmallModeStructured:
		gcS := sr.subReader()
		valS := sr.subReader()
		scS := sr.subReader()
		symS := sr.subReader()
		mapS := sr.subReader()
		if err := sr.done("small_tables structured outer"); err != nil {
			return nil, nil, err
		}
		nSecs := gcS.uIntBounded(maxSaneLanguageTableCount)
		if !gcS.reserve(nSecs, 4) {
			return nil, nil, gcS.err
		}
		secStarts := make([]uint32, nSecs)
		// A section is a group count, and for each group an action, a symbol count and
		// the symbols.
		spt := make([]uint16, 0, min(nSecs+2*valS.varints()+symS.varints(), maxSaneLanguageTableCount))
		gcData, gcPos := gcS.data, gcS.pos
		valData, valPos := valS.data, valS.pos
		scData, scPos := scS.data, scS.pos
		symData, symPos := symS.data, symS.pos
		for si := 0; si < nSecs; si++ {
			if len(spt) > maxSaneLanguageTableCount {
				return nil, nil, fmt.Errorf("small_tables structured: table exceeds sane limit")
			}
			secStarts[si] = uint32(len(spt))
			var gcU uint64
			if gcPos < len(gcData) && gcData[gcPos] < 0x80 {
				gcU = uint64(gcData[gcPos])
				gcPos++
			} else {
				gcS.pos = gcPos
				gcU = gcS.u()
				if gcS.err != nil {
					return nil, nil, gcS.err
				}
				gcPos = gcS.pos
			}
			if gcU > 0xFFFF {
				return nil, nil, fmt.Errorf("small_tables structured: groupCount %d overflows uint16", gcU)
			}
			gc := uint16(gcU)
			if !gcS.reserve(1, 2) {
				return nil, nil, gcS.err
			}
			spt = append(spt, gc)
			var prevVal uint16
			for g := 0; g < int(gc); g++ {
				var vDelta int64
				if valPos < len(valData) && valData[valPos] < 0x80 {
					b := valData[valPos]
					valPos++
					vDelta = int64(b>>1) ^ -int64(b&1)
				} else {
					valS.pos = valPos
					vDelta = valS.s()
					if valS.err != nil {
						return nil, nil, valS.err
					}
					valPos = valS.pos
				}
				var v64 int64
				if g == 0 {
					v64 = vDelta
				} else {
					v64 = int64(prevVal) + vDelta
				}
				if v64 < 0 || v64 > 0xFFFF {
					return nil, nil, fmt.Errorf("small_tables structured: action %d out of uint16 range", v64)
				}
				v := uint16(v64)
				prevVal = v
				var scU uint64
				if scPos < len(scData) && scData[scPos] < 0x80 {
					scU = uint64(scData[scPos])
					scPos++
				} else {
					scS.pos = scPos
					scU = scS.u()
					if scS.err != nil {
						return nil, nil, scS.err
					}
					scPos = scS.pos
				}
				if scU > 0xFFFF {
					return nil, nil, fmt.Errorf("small_tables structured: count %d exceeds bound %d", scU, 0xFFFF)
				}
				sc := int(scU)
				if !scS.reserve(2+sc, 2) {
					return nil, nil, scS.err
				}
				off := len(spt)
				need := 2 + sc
				if cap(spt)-off < need {
					newCap := cap(spt) * 2
					if newCap < off+need {
						newCap = off + need
					}
					grown := make([]uint16, off+need, newCap)
					copy(grown, spt)
					spt = grown
				} else {
					spt = spt[:off+need]
				}
				spt[off] = v
				spt[off+1] = uint16(sc)
				if sc > 0 {
					dst := spt[off+2 : off+need]
					var sDelta int64
					if symPos < len(symData) && symData[symPos] < 0x80 {
						b := symData[symPos]
						symPos++
						sDelta = int64(b>>1) ^ -int64(b&1)
					} else {
						symS.pos = symPos
						sDelta = symS.s()
						if symS.err != nil {
							return nil, nil, symS.err
						}
						symPos = symS.pos
					}
					s64 := sDelta
					if s64 < 0 || s64 > 0xFFFF {
						return nil, nil, fmt.Errorf("small_tables structured: symbol %d out of uint16 range", s64)
					}
					prevSym := uint16(s64)
					dst[0] = prevSym
					for k := 1; k < sc; k++ {
						if symPos < len(symData) && symData[symPos] < 0x80 {
							b := symData[symPos]
							symPos++
							sDelta = int64(b>>1) ^ -int64(b&1)
						} else {
							symS.pos = symPos
							sDelta = symS.s()
							if symS.err != nil {
								return nil, nil, symS.err
							}
							symPos = symS.pos
						}
						s64 = int64(prevSym) + 1 + sDelta
						if s64 < 0 || s64 > 0xFFFF {
							return nil, nil, fmt.Errorf("small_tables structured: symbol %d out of uint16 range", s64)
						}
						prevSym = uint16(s64)
						dst[k] = prevSym
					}
				}
			}
		}
		gcS.pos = gcPos
		valS.pos = valPos
		scS.pos = scPos
		symS.pos = symPos
		mLen := mapS.uIntBounded(maxSaneLanguageTableCount)
		if !mapS.reserve(mLen, 4) {
			return nil, nil, mapS.err
		}
		sptMap := make([]uint32, mLen)
		prevIdx := 0
		for i := 0; i < mLen; i++ {
			var idx64 int64
			if i == 0 {
				idx64 = mapS.s()
			} else {
				idx64 = int64(prevIdx) + 1 + mapS.s()
			}
			if mapS.err != nil {
				return nil, nil, mapS.err
			}
			if idx64 < 0 || idx64 >= int64(nSecs) {
				return nil, nil, fmt.Errorf("small_tables structured: section index %d out of range [0,%d)", idx64, nSecs)
			}
			prevIdx = int(idx64)
			sptMap[i] = secStarts[prevIdx]
		}
		if err := gcS.done("small_tables gc"); err != nil {
			return nil, nil, err
		}
		if err := valS.done("small_tables val"); err != nil {
			return nil, nil, err
		}
		if err := scS.done("small_tables sc"); err != nil {
			return nil, nil, err
		}
		if err := symS.done("small_tables sym"); err != nil {
			return nil, nil, err
		}
		if err := mapS.done("small_tables map"); err != nil {
			return nil, nil, err
		}
		return spt, sptMap, nil
	default:
		return nil, nil, fmt.Errorf("small_tables: unknown mode %d", mode)
	}
}

// ---------- ParseActions (columnar) ----------

func parseActionNeedsExtraFallback(a ParseAction) bool {
	switch a.Type {
	case ParseActionShift, ParseActionRecover:
		return a.Symbol != 0 || a.ChildCount != 0
	case ParseActionReduce:
		return a.State != 0
	case ParseActionAccept:
		return a.State != 0 || a.Symbol != 0 || a.ChildCount != 0
	default:
		return true
	}
}

func encodeParseActionsColV3(actions []ParseActionEntry) []byte {
	var out v3Writer
	out.u(sliceNilTag(actions == nil, len(actions)))
	if actions == nil {
		return out.finish()
	}
	var hdrS, tagS, shiftStateS, redSymS, redChildS, dynValS, prodValS, extraS v3Writer
	for _, pa := range actions {
		h := uint64(len(pa.Actions)) << 2
		if pa.Reusable {
			h |= 1
		}
		if pa.Actions == nil {
			h |= 2
		}
		hdrS.u(h)
		for _, a := range pa.Actions {
			t := byte(a.Type) & 0x3
			if a.Extra {
				t |= 4
			}
			if a.ExtraChain {
				t |= 8
			}
			if a.Repetition {
				t |= 16
			}
			if a.DynamicPrecedence != 0 {
				t |= 32
				dynValS.s(int64(a.DynamicPrecedence))
			}
			if a.ProductionID != 0 {
				t |= 64
				prodValS.u(uint64(a.ProductionID))
			}
			if parseActionNeedsExtraFallback(a) {
				t |= 128
				extraS.byte(byte(a.Type))
				extraS.u(uint64(a.State))
				extraS.u(uint64(a.Symbol))
				extraS.byte(a.ChildCount)
			} else if a.Type == ParseActionShift || a.Type == ParseActionRecover {
				shiftStateS.u(uint64(a.State))
			} else if a.Type == ParseActionReduce {
				redSymS.u(uint64(a.Symbol))
				redChildS.u(uint64(a.ChildCount))
			}
			tagS.byte(t)
		}
	}
	out.bytes(hdrS.finish())
	out.bytes(tagS.finish())
	out.bytes(shiftStateS.finish())
	out.bytes(redSymS.finish())
	out.bytes(redChildS.finish())
	out.bytes(dynValS.finish())
	out.bytes(prodValS.finish())
	out.bytes(extraS.finish())
	return out.finish()
}

func decodeParseActionsColV3(p []byte, budget *v3AllocBudget) ([]ParseActionEntry, error) {
	sr := newV3Reader(p, budget)
	tag := sr.uIntBounded(maxSaneLanguageTableCount + 1)
	if sr.err != nil {
		return nil, sr.err
	}
	if tag == 0 {
		return nil, sr.done("parse_actions nil")
	}
	n := tag - 1
	hdrS := sr.subReader()
	tagS := sr.subReader()
	shiftStateS := sr.subReader()
	redSymS := sr.subReader()
	redChildS := sr.subReader()
	dynValS := sr.subReader()
	prodValS := sr.subReader()
	extraS := sr.subReader()
	if err := sr.done("parse_actions outer"); err != nil {
		return nil, err
	}
	if !sr.reserve(n, 32) {
		return nil, sr.err
	}
	var actPool []ParseAction
	if len(tagS.data) > 0 {
		if !sr.reserve(len(tagS.data), 24) {
			return nil, sr.err
		}
		actPool = make([]ParseAction, 0, len(tagS.data))
	}
	emptyActions := []ParseAction{}
	out := make([]ParseActionEntry, n)
	for i := 0; i < n; i++ {
		h := hdrS.u()
		if hdrS.err != nil {
			return nil, hdrS.err
		}
		mU := h >> 2
		if mU > maxSaneLanguageTableCount {
			return nil, fmt.Errorf("parse_actions: entry action count %d exceeds sane limit", mU)
		}
		m := int(mU)
		reusable := h&1 != 0
		isNil := h&2 != 0
		if isNil && m != 0 {
			return nil, fmt.Errorf("parse_actions: nil entry with non-zero count %d", m)
		}
		var acts []ParseAction
		if !isNil {
			if m == 0 {
				acts = emptyActions
			} else {
				if m > len(tagS.data)-tagS.pos {
					return nil, fmt.Errorf("parse_actions: entry action count %d exceeds remaining tags %d", m, len(tagS.data)-tagS.pos)
				}
				start := len(actPool)
				actPool = actPool[:start+m]
				acts = actPool[start : start+m : start+m]
				for j := 0; j < m; j++ {
					t := tagS.byte()
					if tagS.err != nil {
						return nil, tagS.err
					}
					pa := ParseAction{
						Type:       ParseActionType(t & 0x3),
						Extra:      t&4 != 0,
						ExtraChain: t&8 != 0,
						Repetition: t&16 != 0,
					}
					if t&128 != 0 {
						pa.Type = ParseActionType(extraS.byte())
						st := extraS.u()
						sym := extraS.u()
						if st > 0xFFFFFFFF || sym > 0xFFFF {
							return nil, fmt.Errorf("parse_actions: extra field overflow state=%d symbol=%d", st, sym)
						}
						pa.State = StateID(st)
						pa.Symbol = Symbol(sym)
						pa.ChildCount = extraS.byte()
					} else if pa.Type == ParseActionShift || pa.Type == ParseActionRecover {
						st := shiftStateS.u()
						if st > 0xFFFFFFFF {
							return nil, fmt.Errorf("parse_actions: state %d overflows uint32", st)
						}
						pa.State = StateID(st)
					} else if pa.Type == ParseActionReduce {
						sym := redSymS.u()
						cc := redChildS.u()
						if sym > 0xFFFF || cc > 0xFF {
							return nil, fmt.Errorf("parse_actions: reduce overflow symbol=%d childCount=%d", sym, cc)
						}
						pa.Symbol = Symbol(sym)
						pa.ChildCount = uint8(cc)
					}
					if t&32 != 0 {
						dp := dynValS.s()
						if dp < -32768 || dp > 32767 {
							return nil, fmt.Errorf("parse_actions: dynamic precedence %d overflows int16", dp)
						}
						pa.DynamicPrecedence = int16(dp)
					}
					if t&64 != 0 {
						pid := prodValS.u()
						if pid > 0xFFFF {
							return nil, fmt.Errorf("parse_actions: production ID %d overflows uint16", pid)
						}
						pa.ProductionID = uint16(pid)
					}
					acts[j] = pa
				}
			}
		}
		out[i] = ParseActionEntry{Reusable: reusable, Actions: acts}
	}
	if err := hdrS.done("parse_actions hdr"); err != nil {
		return nil, err
	}
	if err := tagS.done("parse_actions tag"); err != nil {
		return nil, err
	}
	if err := shiftStateS.done("parse_actions shiftState"); err != nil {
		return nil, err
	}
	if err := redSymS.done("parse_actions redSym"); err != nil {
		return nil, err
	}
	if err := redChildS.done("parse_actions redChild"); err != nil {
		return nil, err
	}
	if err := dynValS.done("parse_actions dynVal"); err != nil {
		return nil, err
	}
	if err := prodValS.done("parse_actions prodVal"); err != nil {
		return nil, err
	}
	if err := extraS.done("parse_actions extra"); err != nil {
		return nil, err
	}
	return out, nil
}

// ---------- LexStates (RangeSet Dictionary + Deduplicated Transition Lists) ----------

type v3RuneRange struct {
	lo, hi rune
}

func lexTransitionsSortedCanonicalV3(trs []LexTransition) bool {
	if len(trs) > 0 && trs[0].Hi < trs[0].Lo {
		return false
	}
	for i := 1; i < len(trs); i++ {
		if trs[i].Hi < trs[i].Lo {
			return false
		}
		if trs[i].Lo < trs[i-1].Lo || (trs[i].Lo == trs[i-1].Lo && trs[i].Hi <= trs[i-1].Hi) {
			return false
		}
	}
	return true
}

func encodeLexStatesStructuredV3(states []LexState) []byte {
	if states == nil {
		var sb v3Writer
		sb.byte(v3LexModeNil)
		return sb.finish()
	}
	if len(states) == 0 {
		var sb v3Writer
		sb.byte(v3LexModeEmpty)
		return sb.finish()
	}

	type groupKey struct {
		next int
		skip bool
	}
	type lexGroup struct {
		next       int
		skip       bool
		rangeSetID int
	}
	type rawStatePlan struct {
		sorted bool
		groups []lexGroup
	}

	rangeMap := make(map[string]int)
	var rangeSets [][]v3RuneRange
	var rangeCounts []int

	internRangeSet := func(rs []v3RuneRange) int {
		var kb v3Writer
		var prevHi int32 = -1
		for _, r := range rs {
			kb.s(int64(r.lo) - int64(prevHi) - 1)
			kb.u(uint64(int64(r.hi) - int64(r.lo)))
			prevHi = r.hi
		}
		key := string(kb.finish())
		if id, ok := rangeMap[key]; ok {
			rangeCounts[id]++
			return id
		}
		id := len(rangeSets)
		rangeMap[key] = id
		rangeSets = append(rangeSets, rs)
		rangeCounts = append(rangeCounts, 1)
		return id
	}

	plans := make([]rawStatePlan, len(states))
	var unsortedIndices []int
	for i, ls := range states {
		if !lexTransitionsSortedCanonicalV3(ls.Transitions) {
			unsortedIndices = append(unsortedIndices, i)
			plans[i] = rawStatePlan{sorted: false}
			continue
		}
		byKey := make(map[groupKey][]v3RuneRange)
		var keys []groupKey
		for _, tr := range ls.Transitions {
			gk := groupKey{tr.NextState, tr.Skip}
			if _, ok := byKey[gk]; !ok {
				keys = append(keys, gk)
			}
			byKey[gk] = append(byKey[gk], v3RuneRange{tr.Lo, tr.Hi})
		}
		sort.Slice(keys, func(a, b int) bool {
			if keys[a].next != keys[b].next {
				return keys[a].next < keys[b].next
			}
			return !keys[a].skip && keys[b].skip
		})
		groups := make([]lexGroup, len(keys))
		for kIdx, gk := range keys {
			groups[kIdx] = lexGroup{
				next:       gk.next,
				skip:       gk.skip,
				rangeSetID: internRangeSet(byKey[gk]),
			}
		}
		plans[i] = rawStatePlan{sorted: true, groups: groups}
	}

	orderedRS := make([][]v3RuneRange, len(rangeSets))
	if len(rangeSets) > 0 {
		perm := make([]int, len(rangeSets))
		for i := range perm {
			perm[i] = i
		}
		sort.Slice(perm, func(i, j int) bool {
			if rangeCounts[perm[i]] != rangeCounts[perm[j]] {
				return rangeCounts[perm[i]] > rangeCounts[perm[j]]
			}
			return perm[i] < perm[j]
		})
		oldToNewRS := make([]int, len(rangeSets))
		for newID, oldID := range perm {
			oldToNewRS[oldID] = newID
			orderedRS[newID] = rangeSets[oldID]
		}
		for i := range plans {
			for g := range plans[i].groups {
				plans[i].groups[g].rangeSetID = oldToNewRS[plans[i].groups[g].rangeSetID]
			}
		}
	}

	listMap := make(map[string]int)
	var uniqueLists [][]lexGroup
	stateListID := make([]int, len(states))
	for i, pl := range plans {
		if !pl.sorted || states[i].Transitions == nil {
			continue
		}
		var kb v3Writer
		kb.u(uint64(len(pl.groups)))
		for _, g := range pl.groups {
			kb.s(int64(g.next))
			if g.skip {
				kb.byte(1)
			} else {
				kb.byte(0)
			}
			kb.u(uint64(g.rangeSetID))
		}
		key := string(kb.finish())
		if id, ok := listMap[key]; ok {
			stateListID[i] = id
		} else {
			id = len(uniqueLists)
			listMap[key] = id
			uniqueLists = append(uniqueLists, pl.groups)
			stateListID[i] = id
		}
	}

	var flagS, tokS, prioS, defS, eofS, listIDS v3Writer
	for i, ls := range states {
		var f byte
		if ls.Skip {
			f |= 1
		}
		if ls.AcceptEOF {
			f |= 2
		}
		if ls.Transitions == nil {
			f |= 4
		}
		if !plans[i].sorted {
			f |= 8
		}
		flagS.byte(f)
		tokS.u(uint64(ls.AcceptToken))
		prioS.s(int64(ls.AcceptPriority))
		defS.s(int64(ls.Default) - int64(i))
		eofS.s(int64(ls.EOF) - int64(i))
		if plans[i].sorted && ls.Transitions != nil {
			listIDS.u(uint64(stateListID[i]))
		}
	}

	var rsLenS, rsLoS, rsSpanS v3Writer
	rsLenS.u(uint64(len(orderedRS)))
	for _, rs := range orderedRS {
		rsLenS.u(uint64(len(rs)))
		var prevHi int32 = -1
		for _, r := range rs {
			rsLoS.s(int64(r.lo) - int64(prevHi) - 1)
			rsSpanS.u(uint64(int64(r.hi) - int64(r.lo)))
			prevHi = r.hi
		}
	}

	var ulCntS, ulTgtS, ulSkipS, ulRsIDS v3Writer
	ulCntS.u(uint64(len(uniqueLists)))
	for _, ul := range uniqueLists {
		ulCntS.u(uint64(len(ul)))
		prevNext := 0
		for gIdx, g := range ul {
			if gIdx == 0 {
				ulTgtS.s(int64(g.next))
			} else {
				ulTgtS.s(int64(g.next) - int64(prevNext))
			}
			prevNext = g.next
			if g.skip {
				ulSkipS.byte(1)
			} else {
				ulSkipS.byte(0)
			}
			ulRsIDS.u(uint64(g.rangeSetID))
		}
	}

	var rawUnsorted v3Writer
	rawUnsorted.u(uint64(len(unsortedIndices)))
	for _, idx := range unsortedIndices {
		trs := states[idx].Transitions
		rawUnsorted.u(sliceNilTag(trs == nil, len(trs)))
		var prevLo int64
		for _, tr := range trs {
			rawUnsorted.s(int64(tr.Lo) - prevLo)
			prevLo = int64(tr.Lo)
			rawUnsorted.s(int64(tr.Hi) - int64(tr.Lo))
			rawUnsorted.s(int64(tr.NextState))
			if tr.Skip {
				rawUnsorted.byte(1)
			} else {
				rawUnsorted.byte(0)
			}
		}
	}

	var out v3Writer
	out.byte(v3LexModeStructured)
	out.u(uint64(len(states)))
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
	out.bytes(rawUnsorted.finish())
	return out.finish()
}

// v3LexGroup is the ranges of a transition list that lead to one state.
type v3LexGroup struct {
	next   int
	skip   bool
	sorted bool
	ranges []v3RuneRange
}

func lexTransLess(a, b LexTransition) bool {
	return a.Lo < b.Lo || (a.Lo == b.Lo && a.Hi < b.Hi)
}

func compareLexTransitions(a, b LexTransition) int {
	if a.Lo < b.Lo {
		return -1
	}
	if a.Lo > b.Lo {
		return 1
	}
	if a.Hi < b.Hi {
		return -1
	}
	if a.Hi > b.Hi {
		return 1
	}
	return 0
}

// joinLexGroupsV3 returns the transitions of the groups in order. A list is mostly one
// long group, such as the letters of an identifier, and a few short ones: it sorts the
// short ones, in the scratch slice, and merges them into the long one.
func joinLexGroupsV3(groups []v3LexGroup, total int, short []LexTransition) (list, scratch []LexTransition) {
	if len(groups) == 0 || total == 0 {
		return make([]LexTransition, 0, total), short
	}
	list = make([]LexTransition, total)
	if len(groups) == 1 {
		g := groups[0]
		next, skip := g.next, g.skip
		for k, r := range g.ranges {
			list[k] = LexTransition{Lo: r.lo, Hi: r.hi, NextState: next, Skip: skip}
		}
		return list, short
	}
	if len(groups) == 2 && groups[0].sorted && groups[1].sorted {
		g0, g1 := groups[0], groups[1]
		if len(g1.ranges) > len(g0.ranges) {
			g0, g1 = g1, g0
		}
		r0, r1 := g0.ranges, g1.ranges
		n0, s0 := g0.next, g0.skip
		n1, s1 := g1.next, g1.skip
		i, j, k := 0, 0, 0
		for i < len(r0) && j < len(r1) {
			a, b := r0[i], r1[j]
			if b.lo < a.lo || (b.lo == a.lo && b.hi < a.hi) {
				list[k] = LexTransition{Lo: b.lo, Hi: b.hi, NextState: n1, Skip: s1}
				j++
			} else {
				list[k] = LexTransition{Lo: a.lo, Hi: a.hi, NextState: n0, Skip: s0}
				i++
			}
			k++
		}
		for ; i < len(r0); i++ {
			list[k] = LexTransition{Lo: r0[i].lo, Hi: r0[i].hi, NextState: n0, Skip: s0}
			k++
		}
		for ; j < len(r1); j++ {
			list[k] = LexTransition{Lo: r1[j].lo, Hi: r1[j].hi, NextState: n1, Skip: s1}
			k++
		}
		return list, short
	}
	long := 0
	for i := range groups {
		if len(groups[i].ranges) > len(groups[long].ranges) {
			long = i
		}
	}
	short = short[:0]
	for i, g := range groups {
		if i == long {
			continue
		}
		for _, r := range g.ranges {
			short = append(short, LexTransition{Lo: r.lo, Hi: r.hi, NextState: g.next, Skip: g.skip})
		}
	}
	if len(short) > 1 {
		slices.SortFunc(short, compareLexTransitions)
	}
	next, k := 0, 0
	g := groups[long]
	gNext, gSkip := g.next, g.skip
	for _, r := range g.ranges {
		tr := LexTransition{Lo: r.lo, Hi: r.hi, NextState: gNext, Skip: gSkip}
		for next < len(short) && lexTransLess(short[next], tr) {
			list[k] = short[next]
			k++
			next++
		}
		list[k] = tr
		k++
	}
	copy(list[k:], short[next:])
	return list, short
}

// decodeLexStatesStructuredV3 returns lexer states that share the transition lists that
// the blob stores once.
func decodeLexStatesStructuredV3(data []byte, budget *v3AllocBudget) ([]LexState, error) {
	sr := newV3Reader(data, budget)
	mode := sr.byte()
	if sr.err != nil {
		return nil, sr.err
	}
	switch mode {
	case v3LexModeNil:
		return nil, sr.done("lex_states nil")
	case v3LexModeEmpty:
		return []LexState{}, sr.done("lex_states empty")
	case v3LexModeStructured:
	default:
		return nil, fmt.Errorf("lex_states: unknown mode %d", mode)
	}

	n := sr.uIntBounded(maxSaneLanguageTableCount)
	flagS := sr.subReader()
	tokS := sr.subReader()
	prioS := sr.subReader()
	defS := sr.subReader()
	eofS := sr.subReader()
	listIDS := sr.subReader()
	rsLenS := sr.subReader()
	rsLoS := sr.subReader()
	rsSpanS := sr.subReader()
	ulCntS := sr.subReader()
	ulTgtS := sr.subReader()
	ulSkipS := sr.subReader()
	ulRsIDS := sr.subReader()
	rawUnsorted := sr.subReader()
	if err := sr.done("lex_states outer"); err != nil {
		return nil, err
	}

	nRS := rsLenS.uIntBounded(maxSaneLanguageTableCount)
	if !rsLenS.reserve(nRS, 24) {
		return nil, rsLenS.err
	}
	type v3RangeSpan struct {
		start  int
		length int
	}
	rangeSpans := make([]v3RangeSpan, nRS)
	rsSorted := make([]bool, nRS)
	rangePoolCap := rsSpanS.varints()
	if rangePoolCap > 1<<20 {
		rangePoolCap = 1 << 20
	}
	rangePool := make([]v3RuneRange, 0, rangePoolCap)
	for i := 0; i < nRS; i++ {
		m := rsLenS.uIntBounded(0x110000 + 1)
		if !rsLenS.reserve(m, 8) {
			return nil, rsLenS.err
		}
		start := len(rangePool)
		sorted := true
		var prevHi int64 = -1
		var prevLo int64
		for k := 0; k < m; k++ {
			lo64 := prevHi + 1 + rsLoS.s()
			span64 := rsSpanS.u()
			if rsLoS.err != nil {
				return nil, rsLoS.err
			}
			if rsSpanS.err != nil {
				return nil, rsSpanS.err
			}
			if lo64 < -0x80000000 || lo64 > 0x7FFFFFFF || span64 > 0x7FFFFFFF {
				return nil, fmt.Errorf("lex_states: range out of rune bounds lo=%d span=%d", lo64, span64)
			}
			hi64 := lo64 + int64(span64)
			if hi64 > 0x7FFFFFFF {
				return nil, fmt.Errorf("lex_states: range hi %d overflows int32", hi64)
			}
			if k > 0 && (lo64 < prevLo || (lo64 == prevLo && hi64 < prevHi)) {
				sorted = false
			}
			prevLo = lo64
			prevHi = hi64
			rangePool = append(rangePool, v3RuneRange{lo: rune(lo64), hi: rune(hi64)})
		}
		rangeSpans[i] = v3RangeSpan{start: start, length: m}
		rsSorted[i] = sorted
	}
	if err := rsLenS.done("lex_states rsLen"); err != nil {
		return nil, err
	}
	if err := rsLoS.done("lex_states rsLo"); err != nil {
		return nil, err
	}
	if err := rsSpanS.done("lex_states rsSpan"); err != nil {
		return nil, err
	}
	rangeSets := make([][]v3RuneRange, nRS)
	for i, sp := range rangeSpans {
		rangeSets[i] = rangePool[sp.start : sp.start+sp.length]
	}

	nUL := ulCntS.uIntBounded(maxSaneLanguageTableCount)
	if !ulCntS.reserve(nUL, 24) {
		return nil, ulCntS.err
	}
	uniqueTransitions := make([][]LexTransition, nUL)
	var groups []v3LexGroup
	var short []LexTransition
	for i := 0; i < nUL; i++ {
		gCnt := ulCntS.uIntBounded(maxSaneLanguageTableCount)
		if ulCntS.err != nil {
			return nil, ulCntS.err
		}
		groups = groups[:0]
		total := 0
		var prevNext int64
		for g := 0; g < gCnt; g++ {
			var next64 int64
			if g == 0 {
				next64 = ulTgtS.s()
			} else {
				next64 = prevNext + ulTgtS.s()
			}
			if ulTgtS.err != nil {
				return nil, ulTgtS.err
			}
			if next64 < -0x80000000 || next64 > 0x7FFFFFFF {
				return nil, fmt.Errorf("lex_states: NextState %d out of int32 bounds", next64)
			}
			prevNext = next64
			skip := ulSkipS.byte() != 0
			if ulSkipS.err != nil {
				return nil, ulSkipS.err
			}
			if nRS == 0 {
				return nil, fmt.Errorf("lex_states: empty rangeSet dictionary")
			}
			rsID := ulRsIDS.uIntBounded(nRS - 1)
			if ulRsIDS.err != nil {
				return nil, ulRsIDS.err
			}
			if !ulCntS.reserve(len(rangeSets[rsID]), 24) {
				return nil, ulCntS.err
			}
			groups = append(groups, v3LexGroup{next: int(next64), skip: skip, sorted: rsSorted[rsID], ranges: rangeSets[rsID]})
			total += len(rangeSets[rsID])
		}
		uniqueTransitions[i], short = joinLexGroupsV3(groups, total, short)
	}
	if err := ulCntS.done("lex_states ulCnt"); err != nil {
		return nil, err
	}
	if err := ulTgtS.done("lex_states ulTgt"); err != nil {
		return nil, err
	}
	if err := ulSkipS.done("lex_states ulSkip"); err != nil {
		return nil, err
	}
	if err := ulRsIDS.done("lex_states ulRsID"); err != nil {
		return nil, err
	}

	unsortedExpected := rawUnsorted.uIntBounded(n)
	if rawUnsorted.err != nil {
		return nil, rawUnsorted.err
	}
	if !sr.reserve(n, 48) {
		return nil, sr.err
	}
	states := make([]LexState, n)
	unsortedSeen := 0
	for i := 0; i < n; i++ {
		f := flagS.byte()
		tokU := tokS.u()
		prio64 := prioS.s()
		def64 := int64(i) + defS.s()
		eof64 := int64(i) + eofS.s()
		if flagS.err != nil {
			return nil, flagS.err
		}
		if tokS.err != nil {
			return nil, tokS.err
		}
		if prioS.err != nil {
			return nil, prioS.err
		}
		if defS.err != nil {
			return nil, defS.err
		}
		if eofS.err != nil {
			return nil, eofS.err
		}
		if tokU > 0xFFFF || prio64 < -32768 || prio64 > 32767 || def64 < -0x80000000 || def64 > 0x7FFFFFFF || eof64 < -0x80000000 || eof64 > 0x7FFFFFFF {
			return nil, fmt.Errorf("lex_states: state %d header value out of range", i)
		}
		ls := LexState{
			AcceptToken:    Symbol(tokU),
			AcceptPriority: int16(prio64),
			Skip:           f&1 != 0,
			AcceptEOF:      f&2 != 0,
			Default:        int(def64),
			EOF:            int(eof64),
		}
		isNil := f&4 != 0
		unsorted := f&8 != 0
		if unsorted {
			unsortedSeen++
			tag := rawUnsorted.uIntBounded(maxSaneLanguageTableCount + 1)
			if rawUnsorted.err != nil {
				return nil, rawUnsorted.err
			}
			if tag > 0 {
				m := tag - 1
				if !rawUnsorted.reserve(m, 24) {
					return nil, rawUnsorted.err
				}
				trs := make([]LexTransition, m)
				var prevLo int64
				for k := 0; k < m; k++ {
					prevLo += rawUnsorted.s()
					span := rawUnsorted.s()
					ns := rawUnsorted.s()
					sk := rawUnsorted.byte() != 0
					if rawUnsorted.err != nil {
						return nil, rawUnsorted.err
					}
					if prevLo < -0x80000000 || prevLo > 0x7FFFFFFF || prevLo+span < -0x80000000 || prevLo+span > 0x7FFFFFFF || ns < -0x80000000 || ns > 0x7FFFFFFF {
						return nil, fmt.Errorf("lex_states: unsorted range out of int32 bounds")
					}
					trs[k] = LexTransition{
						Lo:        rune(prevLo),
						Hi:        rune(prevLo + span),
						NextState: int(ns),
						Skip:      sk,
					}
				}
				ls.Transitions = trs
			}
		} else if !isNil {
			if nUL == 0 {
				return nil, fmt.Errorf("lex_states: state %d references empty unique transition list table", i)
			}
			id := listIDS.uIntBounded(nUL - 1)
			if listIDS.err != nil {
				return nil, listIDS.err
			}
			ls.Transitions = uniqueTransitions[id]
		}
		states[i] = ls
	}
	if unsortedSeen != unsortedExpected {
		return nil, fmt.Errorf("lex_states: unsorted state count %d != %d", unsortedSeen, unsortedExpected)
	}
	if err := flagS.done("lex_states flags"); err != nil {
		return nil, err
	}
	if err := tokS.done("lex_states tok"); err != nil {
		return nil, err
	}
	if err := prioS.done("lex_states prio"); err != nil {
		return nil, err
	}
	if err := defS.done("lex_states def"); err != nil {
		return nil, err
	}
	if err := eofS.done("lex_states eof"); err != nil {
		return nil, err
	}
	if err := listIDS.done("lex_states listIDs"); err != nil {
		return nil, err
	}
	if err := rawUnsorted.done("lex_states rawUnsorted"); err != nil {
		return nil, err
	}
	return states, nil
}

// ---------- Top-level LanguageFields V3 Encode / Decode ----------

func encodeLanguageFieldsV3(l *LanguageFields) []byte {
	if l == nil {
		l = &LanguageFields{}
	}

	// 1. Header metadata
	var hdrSB v3Writer
	hdrSB.bytes([]byte(l.LanguageName))
	hdrSB.byte(boolMask(l.GeneratedByGrammargen, l.HasLayoutFallbackLexState))
	hdrSB.u(uint64(l.LanguageVersion))
	hdrSB.u(uint64(l.SymbolCount))
	hdrSB.u(uint64(l.TokenCount))
	hdrSB.u(uint64(l.ExternalTokenCount))
	hdrSB.u(uint64(l.StateCount))
	hdrSB.u(uint64(l.LargeStateCount))
	hdrSB.u(uint64(l.FieldCount))
	hdrSB.u(uint64(l.ProductionIDCount))
	hdrSB.u(uint64(l.KeywordCaptureToken))
	hdrSB.u(uint64(l.LayoutFallbackLexState))
	hdrSB.u(uint64(l.MaxReservedWordSetSize))
	hdrSB.u(uint64(l.InitialState))
	hdrSB.byte(l.Metadata.MajorVersion)
	hdrSB.byte(l.Metadata.MinorVersion)
	hdrSB.byte(l.Metadata.PatchVersion)

	// 2. Strings & SymbolMetadata
	var strSB v3Writer
	storedNames, _ := StoredSymbolNames(l.SymbolNames, nil)
	strSB.bytes(encodeStringsBlockV3(storedNames))
	strSB.bytes(encodeStringsBlockV3(l.FieldNames))
	strSB.u(sliceNilTag(l.SymbolMetadata == nil, len(l.SymbolMetadata)))
	if l.SymbolMetadata != nil {
		var metaFlagS, metaCustomIdxS v3Writer
		var customNames []string
		for i, sm := range l.SymbolMetadata {
			f := boolMask(sm.Visible, sm.Named, sm.Supertype, sm.GeneratedRepeatAux)
			if i < len(l.SymbolNames) && sm.SymbolName == l.SymbolNames[i] {
				f |= 16
			} else {
				metaCustomIdxS.u(uint64(i))
				customNames = append(customNames, storedSymbolName(sm.SymbolName))
			}
			metaFlagS.byte(f)
		}
		strSB.bytes(metaFlagS.finish())
		strSB.bytes(metaCustomIdxS.finish())
		strSB.bytes(encodeStringsBlockV3(customNames))
	}

	// 3. ParseTable (adaptive P1/P2/P3)
	ptEnc := encodeParseTableAdaptiveV3(l.ParseTable)

	// 4. SmallParseTable & SmallParseTableMap
	smallBytes := encodeSmallTablesV3(l.SmallParseTable, l.SmallParseTableMap)

	// 5. ParseActions
	paBytes := encodeParseActionsColV3(l.ParseActions)

	// 6. LargeStateGotos
	var lgSB v3Writer
	lgSB.u(sliceNilTag(l.LargeStateGotos == nil, len(l.LargeStateGotos)))
	if len(l.LargeStateGotos) > 0 {
		keys := make([]uint64, 0, len(l.LargeStateGotos))
		for k := range l.LargeStateGotos {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
		var kDelta, vals v3Writer
		var prevK uint64
		for _, k := range keys {
			kDelta.u(k - prevK)
			prevK = k
			vals.u(uint64(l.LargeStateGotos[k]))
		}
		lgSB.bytes(kDelta.finish())
		lgSB.bytes(vals.finish())
	}

	// 7. LexModes (columnar)
	var lmSB v3Writer
	lmSB.u(sliceNilTag(l.LexModes == nil, len(l.LexModes)))
	if len(l.LexModes) > 0 {
		var c1, c2, c3, c4, c5, c6 v3Writer
		for _, lm := range l.LexModes {
			c1.u(uint64(lm.LexState))
			c2.u(uint64(lm.ExternalLexState))
			c3.u(uint64(lm.ReservedWordSetID))
			c4.u(uint64(lm.AfterWhitespaceLexState))
			c5.u(uint64(lm.LexStateID))
			c6.u(uint64(lm.AfterWhitespaceLexStateID))
		}
		lmSB.bytes(c1.finish())
		lmSB.bytes(c2.finish())
		lmSB.bytes(c3.finish())
		lmSB.bytes(c4.finish())
		lmSB.bytes(c5.finish())
		lmSB.bytes(c6.finish())
	}

	// 8. LexStates & KeywordLexStates
	lexBytes := encodeLexStatesStructuredV3(l.LexStates)
	kwBytes := encodeLexStatesStructuredV3(l.KeywordLexStates)

	// 9. Misc tables
	var miscSB v3Writer
	miscSB.u(sliceNilTag(l.FieldMapSlices == nil, len(l.FieldMapSlices)))
	if len(l.FieldMapSlices) > 0 {
		var offS, lenS v3Writer
		var prevOff uint16
		for _, fs := range l.FieldMapSlices {
			offS.s(int64(fs[0]) - int64(prevOff))
			prevOff = fs[0]
			lenS.u(uint64(fs[1]))
		}
		miscSB.bytes(offS.finish())
		miscSB.bytes(lenS.finish())
	}
	miscSB.u(sliceNilTag(l.FieldMapEntries == nil, len(l.FieldMapEntries)))
	if len(l.FieldMapEntries) > 0 {
		var fidS, chS, inhS v3Writer
		for _, fe := range l.FieldMapEntries {
			fidS.u(uint64(fe.FieldID))
			chS.byte(fe.ChildIndex)
			if fe.Inherited {
				inhS.byte(1)
			} else {
				inhS.byte(0)
			}
		}
		miscSB.bytes(fidS.finish())
		miscSB.bytes(chS.finish())
		miscSB.bytes(inhS.finish())
	}
	encodeSymRows := func(rows [][]Symbol) []byte {
		var sb v3Writer
		sb.u(sliceNilTag(rows == nil, len(rows)))
		for _, row := range rows {
			sb.u(sliceNilTag(row == nil, len(row)))
			for _, s := range row {
				sb.u(uint64(s))
			}
		}
		return sb.finish()
	}
	miscSB.bytes(encodeSymRows(l.AliasSequences))

	miscSB.u(sliceNilTag(l.ProductionSignatures == nil, len(l.ProductionSignatures)))
	if len(l.ProductionSignatures) > 0 {
		var lhsS, pidS, rhsS v3Writer
		for _, ps := range l.ProductionSignatures {
			lhsS.u(uint64(ps.LHS))
			pidS.u(uint64(ps.ProductionID))
			rhsS.u(sliceNilTag(ps.RHS == nil, len(ps.RHS)))
			for _, s := range ps.RHS {
				rhsS.u(uint64(s))
			}
		}
		miscSB.bytes(lhsS.finish())
		miscSB.bytes(pidS.finish())
		miscSB.bytes(rhsS.finish())
	}

	miscSB.u(sliceNilTag(l.PrimaryStateIDs == nil, len(l.PrimaryStateIDs)))
	for i, id := range l.PrimaryStateIDs {
		miscSB.s(int64(id) - int64(i))
	}

	encodeSyms := func(ss []Symbol) []byte {
		var sb v3Writer
		sb.u(sliceNilTag(ss == nil, len(ss)))
		for _, s := range ss {
			sb.u(uint64(s))
		}
		return sb.finish()
	}
	encodeBools := func(bs []bool) []byte {
		var sb v3Writer
		sb.u(sliceNilTag(bs == nil, len(bs)))
		for i := 0; i < len(bs); i += 8 {
			var m byte
			for j := 0; j < 8 && i+j < len(bs); j++ {
				if bs[i+j] {
					m |= 1 << j
				}
			}
			sb.byte(m)
		}
		return sb.finish()
	}

	miscSB.bytes(encodeSyms(l.ReservedWords))
	miscSB.bytes(encodeSyms(l.SupertypeSymbols))
	miscSB.u(sliceNilTag(l.SupertypeMapSlices == nil, len(l.SupertypeMapSlices)))
	for _, ss := range l.SupertypeMapSlices {
		miscSB.u(uint64(ss[0]))
		miscSB.u(uint64(ss[1]))
	}
	miscSB.bytes(encodeSyms(l.SupertypeMapEntries))
	miscSB.bytes(encodeBools(l.HiddenChoicePassthroughSymbols))
	miscSB.bytes(encodeSyms(l.ExternalSymbols))
	miscSB.bytes(encodeBools(l.ImmediateTokens))
	miscSB.bytes(encodeBools(l.ZeroWidthTokens))
	miscSB.u(sliceNilTag(l.ExternalLexStates == nil, len(l.ExternalLexStates)))
	for _, row := range l.ExternalLexStates {
		miscSB.bytes(encodeBools(row))
	}
	miscSB.bytes(encodeSymRows(l.NonTerminalAliasMap))

	var final v3Writer
	final.bytes(hdrSB.finish())
	final.bytes(strSB.finish())
	final.bytes(ptEnc)
	final.bytes(smallBytes)
	final.bytes(paBytes)
	final.bytes(lgSB.finish())
	final.bytes(lmSB.finish())
	final.bytes(lexBytes)
	final.bytes(kwBytes)
	final.bytes(miscSB.finish())
	return final.finish()
}

// DecodeLanguageBlobV3Payload deserializes an uncompressed GTSV3 payload into
// LanguageFields with strict bounds and budget checks against malformed inputs.
func DecodeLanguageBlobV3Payload(raw []byte) (*LanguageFields, error) {
	budget := newV3AllocBudget()
	sr := newV3Reader(raw, budget)
	hdrSR := sr.subReader()
	strSR := sr.subReader()
	ptSlice := sr.slice()
	smallSlice := sr.slice()
	paSlice := sr.slice()
	lgSR := sr.subReader()
	lmSR := sr.subReader()
	lexSlice := sr.slice()
	kwSlice := sr.slice()
	miscSR := sr.subReader()
	if err := sr.done("v3 outer"); err != nil {
		return nil, err
	}

	l := &LanguageFields{}
	l.LanguageName = string(hdrSR.slice())
	flags := hdrSR.byte()
	l.GeneratedByGrammargen = flags&1 != 0
	l.HasLayoutFallbackLexState = flags&2 != 0
	l.LanguageVersion = uint32(hdrSR.u())
	l.SymbolCount = uint32(hdrSR.u())
	l.TokenCount = uint32(hdrSR.u())
	l.ExternalTokenCount = uint32(hdrSR.u())
	l.StateCount = uint32(hdrSR.u())
	l.LargeStateCount = uint32(hdrSR.u())
	l.FieldCount = uint32(hdrSR.u())
	l.ProductionIDCount = uint32(hdrSR.u())
	kwTok := hdrSR.u()
	fbLex := hdrSR.u()
	maxRW := hdrSR.u()
	initState := hdrSR.u()
	if kwTok > 0xFFFF || fbLex > 0xFFFF || maxRW > 0xFFFF || initState > 0xFFFFFFFF {
		return nil, fmt.Errorf("v3 header: integer field overflow")
	}
	l.KeywordCaptureToken = Symbol(kwTok)
	l.LayoutFallbackLexState = uint16(fbLex)
	l.MaxReservedWordSetSize = uint16(maxRW)
	l.InitialState = StateID(initState)
	l.Metadata = LanguageMetadata{
		MajorVersion: hdrSR.byte(),
		MinorVersion: hdrSR.byte(),
		PatchVersion: hdrSR.byte(),
	}
	if err := hdrSR.done("v3 header"); err != nil {
		return nil, err
	}

	var err error
	l.SymbolNames, err = decodeStringsBlockV3(strSR.slice(), budget)
	if err != nil {
		return nil, err
	}
	restoreSymbolNames(l.SymbolNames, nil)
	l.FieldNames, err = decodeStringsBlockV3(strSR.slice(), budget)
	if err != nil {
		return nil, err
	}
	smTag := strSR.uIntBounded(maxSaneLanguageTableCount + 1)
	if strSR.err != nil {
		return nil, strSR.err
	}
	if smTag > 0 {
		n := smTag - 1
		if !strSR.reserve(n, 24) {
			return nil, strSR.err
		}
		metaFlagS := strSR.subReader()
		customIdxS := strSR.subReader()
		customNames, err := decodeStringsBlockV3(strSR.slice(), budget)
		if err != nil {
			return nil, err
		}
		if len(customNames) > 0 && n == 0 {
			return nil, fmt.Errorf("v3 symbol_metadata: custom names present with zero metadata entries")
		}
		customMap := make(map[int]string, len(customNames))
		for k := range customNames {
			idx := customIdxS.uIntBounded(n - 1)
			if customIdxS.err != nil {
				return nil, customIdxS.err
			}
			customMap[idx] = loadedSymbolName(customNames[k])
		}
		if err := customIdxS.done("v3 symbol_metadata customIdx"); err != nil {
			return nil, err
		}
		l.SymbolMetadata = make([]SymbolMetadata, n)
		for i := 0; i < n; i++ {
			f := metaFlagS.byte()
			if metaFlagS.err != nil {
				return nil, metaFlagS.err
			}
			var symName string
			if f&16 != 0 {
				if i >= len(l.SymbolNames) {
					return nil, fmt.Errorf("v3 symbol_metadata: index %d references missing SymbolNames[%d]", i, i)
				}
				symName = l.SymbolNames[i]
			} else {
				symName = customMap[i]
			}
			l.SymbolMetadata[i] = SymbolMetadata{
				SymbolName:         symName,
				Visible:            f&1 != 0,
				Named:              f&2 != 0,
				Supertype:          f&4 != 0,
				GeneratedRepeatAux: f&8 != 0,
			}
		}
		if err := metaFlagS.done("v3 symbol_metadata flags"); err != nil {
			return nil, err
		}
	}
	if err := strSR.done("v3 strings_meta"); err != nil {
		return nil, err
	}

	l.ParseTable, err = decodeParseTableV3(ptSlice, budget)
	if err != nil {
		return nil, err
	}
	l.SmallParseTable, l.SmallParseTableMap, err = decodeSmallTablesV3(smallSlice, budget)
	if err != nil {
		return nil, err
	}
	l.ParseActions, err = decodeParseActionsColV3(paSlice, budget)
	if err != nil {
		return nil, err
	}

	if lgTag := lgSR.uIntBounded(maxSaneLanguageTableCount + 1); lgTag > 0 {
		n := lgTag - 1
		if !lgSR.reserve(n, 24) {
			return nil, lgSR.err
		}
		l.LargeStateGotos = make(map[uint64]StateID, n)
		if n > 0 {
			kd := lgSR.subReader()
			vs := lgSR.subReader()
			var prevK uint64
			for i := 0; i < n; i++ {
				prevK += kd.u()
				v := vs.u()
				if v > 0xFFFFFFFF {
					return nil, fmt.Errorf("v3 large_gotos: target %d overflows uint32", v)
				}
				l.LargeStateGotos[prevK] = StateID(v)
			}
			if err := kd.done("v3 large_gotos keys"); err != nil {
				return nil, err
			}
			if err := vs.done("v3 large_gotos vals"); err != nil {
				return nil, err
			}
		}
	}
	if err := lgSR.done("v3 large_gotos"); err != nil {
		return nil, err
	}

	if lmTag := lmSR.uIntBounded(maxSaneLanguageTableCount + 1); lmTag > 0 {
		n := lmTag - 1
		if !lmSR.reserve(n, 16) {
			return nil, lmSR.err
		}
		l.LexModes = make([]LexMode, n)
		if n > 0 {
			c1 := lmSR.subReader()
			c2 := lmSR.subReader()
			c3 := lmSR.subReader()
			c4 := lmSR.subReader()
			c5 := lmSR.subReader()
			c6 := lmSR.subReader()
			for i := 0; i < n; i++ {
				v1, v2, v3, v4 := c1.u(), c2.u(), c3.u(), c4.u()
				v5, v6 := c5.u(), c6.u()
				if v1 > 0xFFFF || v2 > 0xFFFF || v3 > 0xFFFF || v4 > 0xFFFF || v5 > 0xFFFFFFFF || v6 > 0xFFFFFFFF {
					return nil, fmt.Errorf("v3 lex_modes: field overflow at %d", i)
				}
				l.LexModes[i] = LexMode{
					LexState:                  uint16(v1),
					ExternalLexState:          uint16(v2),
					ReservedWordSetID:         uint16(v3),
					AfterWhitespaceLexState:   uint16(v4),
					LexStateID:                uint32(v5),
					AfterWhitespaceLexStateID: uint32(v6),
				}
			}
			for _, pair := range []struct {
				name string
				r    *v3Reader
			}{
				{"c1", c1}, {"c2", c2}, {"c3", c3}, {"c4", c4}, {"c5", c5}, {"c6", c6},
			} {
				if err := pair.r.done("v3 lex_modes " + pair.name); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := lmSR.done("v3 lex_modes"); err != nil {
		return nil, err
	}

	l.LexStates, err = decodeLexStatesStructuredV3(lexSlice, budget)
	if err != nil {
		return nil, err
	}
	l.KeywordLexStates, err = decodeLexStatesStructuredV3(kwSlice, budget)
	if err != nil {
		return nil, err
	}

	if tag := miscSR.uIntBounded(maxSaneLanguageTableCount + 1); tag > 0 {
		n := tag - 1
		if !miscSR.reserve(n, 4) {
			return nil, miscSR.err
		}
		l.FieldMapSlices = make([][2]uint16, n)
		if n > 0 {
			offS := miscSR.subReader()
			lenS := miscSR.subReader()
			var prevOff int64
			for i := 0; i < n; i++ {
				prevOff += offS.s()
				ln := lenS.u()
				if prevOff < 0 || prevOff > 0xFFFF || ln > 0xFFFF {
					return nil, fmt.Errorf("v3 field_map_slices overflow at %d", i)
				}
				l.FieldMapSlices[i] = [2]uint16{uint16(prevOff), uint16(ln)}
			}
			if err := offS.done("v3 field_map_slices off"); err != nil {
				return nil, err
			}
			if err := lenS.done("v3 field_map_slices len"); err != nil {
				return nil, err
			}
		}
	}
	if tag := miscSR.uIntBounded(maxSaneLanguageTableCount + 1); tag > 0 {
		n := tag - 1
		if !miscSR.reserve(n, 4) {
			return nil, miscSR.err
		}
		l.FieldMapEntries = make([]FieldMapEntry, n)
		if n > 0 {
			fidS := miscSR.subReader()
			chS := miscSR.subReader()
			inhS := miscSR.subReader()
			for i := 0; i < n; i++ {
				fid := fidS.u()
				if fid > 0xFFFF {
					return nil, fmt.Errorf("v3 field_map_entries overflow at %d", i)
				}
				l.FieldMapEntries[i] = FieldMapEntry{
					FieldID:    FieldID(fid),
					ChildIndex: chS.byte(),
					Inherited:  inhS.byte() != 0,
				}
			}
			if err := fidS.done("v3 field_map_entries fid"); err != nil {
				return nil, err
			}
			if err := chS.done("v3 field_map_entries ch"); err != nil {
				return nil, err
			}
			if err := inhS.done("v3 field_map_entries inh"); err != nil {
				return nil, err
			}
		}
	}

	decodeSymRows := func(p []byte, label string) ([][]Symbol, error) {
		r := newV3Reader(p, budget)
		tag := r.uIntBounded(maxSaneLanguageTableCount + 1)
		if r.err != nil {
			return nil, r.err
		}
		if tag == 0 {
			return nil, r.done(label + " nil")
		}
		n := tag - 1
		if !r.reserve(n, 24) {
			return nil, r.err
		}
		out := make([][]Symbol, n)
		for i := 0; i < n; i++ {
			rt := r.uIntBounded(maxOrdinarySymbolCount + 1)
			if r.err != nil {
				return nil, r.err
			}
			if rt == 0 {
				continue
			}
			m := rt - 1
			if !r.reserve(m, 2) {
				return nil, r.err
			}
			row := make([]Symbol, m)
			for j := 0; j < m; j++ {
				sym := r.u()
				if sym > 0xFFFF {
					return nil, fmt.Errorf("%s: symbol %d overflows uint16", label, sym)
				}
				row[j] = Symbol(sym)
			}
			out[i] = row
		}
		return out, r.done(label)
	}
	l.AliasSequences, err = decodeSymRows(miscSR.slice(), "v3 alias_sequences")
	if err != nil {
		return nil, err
	}

	if tag := miscSR.uIntBounded(maxSaneLanguageTableCount + 1); tag > 0 {
		n := tag - 1
		if !miscSR.reserve(n, 32) {
			return nil, miscSR.err
		}
		l.ProductionSignatures = make([]ProductionSignature, n)
		if n > 0 {
			lhsS := miscSR.subReader()
			pidS := miscSR.subReader()
			rhsS := miscSR.subReader()
			for i := 0; i < n; i++ {
				lhs := lhsS.u()
				pid := pidS.u()
				if lhs > 0xFFFF || pid > 0xFFFF {
					return nil, fmt.Errorf("v3 production_signatures overflow at %d", i)
				}
				var rhs []Symbol
				if rt := rhsS.uIntBounded(maxOrdinarySymbolCount + 1); rt > 0 {
					m := rt - 1
					if !rhsS.reserve(m, 2) {
						return nil, rhsS.err
					}
					rhs = make([]Symbol, m)
					for j := 0; j < m; j++ {
						sym := rhsS.u()
						if sym > 0xFFFF {
							return nil, fmt.Errorf("v3 production_signatures rhs symbol %d overflows uint16", sym)
						}
						rhs[j] = Symbol(sym)
					}
				}
				l.ProductionSignatures[i] = ProductionSignature{
					LHS:          Symbol(lhs),
					ProductionID: uint16(pid),
					RHS:          rhs,
				}
			}
			if err := lhsS.done("v3 prod_sigs lhs"); err != nil {
				return nil, err
			}
			if err := pidS.done("v3 prod_sigs pid"); err != nil {
				return nil, err
			}
			if err := rhsS.done("v3 prod_sigs rhs"); err != nil {
				return nil, err
			}
		}
	}

	if tag := miscSR.uIntBounded(maxSaneLanguageTableCount + 1); tag > 0 {
		n := tag - 1
		if !miscSR.reserve(n, 4) {
			return nil, miscSR.err
		}
		l.PrimaryStateIDs = make([]StateID, n)
		for i := 0; i < n; i++ {
			id64 := int64(i) + miscSR.s()
			if miscSR.err != nil {
				return nil, miscSR.err
			}
			if id64 < 0 || id64 > 0xFFFFFFFF {
				return nil, fmt.Errorf("v3 primary_state_ids: id %d out of uint32 range", id64)
			}
			l.PrimaryStateIDs[i] = StateID(id64)
		}
	}

	decodeSyms := func(p []byte, label string) ([]Symbol, error) {
		r := newV3Reader(p, budget)
		tag := r.uIntBounded(maxSaneLanguageTableCount + 1)
		if r.err != nil {
			return nil, r.err
		}
		if tag == 0 {
			return nil, r.done(label + " nil")
		}
		n := tag - 1
		if !r.reserve(n, 2) {
			return nil, r.err
		}
		out := make([]Symbol, n)
		for i := 0; i < n; i++ {
			sym := r.u()
			if sym > 0xFFFF {
				return nil, fmt.Errorf("%s: symbol %d overflows uint16", label, sym)
			}
			out[i] = Symbol(sym)
		}
		return out, r.done(label)
	}

	decodeBools := func(p []byte, label string) ([]bool, error) {
		r := newV3Reader(p, budget)
		tag := r.uIntBounded(maxSaneLanguageTableCount + 1)
		if r.err != nil {
			return nil, r.err
		}
		if tag == 0 {
			return nil, r.done(label + " nil")
		}
		n := tag - 1
		if !r.reserve(n, 1) {
			return nil, r.err
		}
		packed := r.take((n + 7) / 8)
		if r.err != nil {
			return nil, r.err
		}
		out := make([]bool, n)
		for i := 0; i < n; i++ {
			out[i] = packed[i/8]&(1<<(i%8)) != 0
		}
		return out, r.done(label)
	}

	l.ReservedWords, err = decodeSyms(miscSR.slice(), "v3 reserved_words")
	if err != nil {
		return nil, err
	}
	l.SupertypeSymbols, err = decodeSyms(miscSR.slice(), "v3 supertype_symbols")
	if err != nil {
		return nil, err
	}
	if tag := miscSR.uIntBounded(maxSaneLanguageTableCount + 1); tag > 0 {
		n := tag - 1
		if !miscSR.reserve(n, 4) {
			return nil, miscSR.err
		}
		l.SupertypeMapSlices = make([][2]uint16, n)
		for i := 0; i < n; i++ {
			a := miscSR.u()
			b := miscSR.u()
			if a > 0xFFFF || b > 0xFFFF {
				return nil, fmt.Errorf("v3 supertype_map_slices overflow at %d", i)
			}
			l.SupertypeMapSlices[i] = [2]uint16{uint16(a), uint16(b)}
		}
	}
	l.SupertypeMapEntries, err = decodeSyms(miscSR.slice(), "v3 supertype_map_entries")
	if err != nil {
		return nil, err
	}
	l.HiddenChoicePassthroughSymbols, err = decodeBools(miscSR.slice(), "v3 hidden_choice_passthrough")
	if err != nil {
		return nil, err
	}
	l.ExternalSymbols, err = decodeSyms(miscSR.slice(), "v3 external_symbols")
	if err != nil {
		return nil, err
	}
	l.ImmediateTokens, err = decodeBools(miscSR.slice(), "v3 immediate_tokens")
	if err != nil {
		return nil, err
	}
	l.ZeroWidthTokens, err = decodeBools(miscSR.slice(), "v3 zero_width_tokens")
	if err != nil {
		return nil, err
	}
	if tag := miscSR.uIntBounded(maxSaneLanguageTableCount + 1); tag > 0 {
		n := tag - 1
		if !miscSR.reserve(n, 24) {
			return nil, miscSR.err
		}
		l.ExternalLexStates = make([][]bool, n)
		for i := 0; i < n; i++ {
			l.ExternalLexStates[i], err = decodeBools(miscSR.slice(), "v3 external_lex_states row")
			if err != nil {
				return nil, err
			}
		}
	}
	l.NonTerminalAliasMap, err = decodeSymRows(miscSR.slice(), "v3 non_terminal_alias_map")
	if err != nil {
		return nil, err
	}
	if err := miscSR.done("v3 misc_tables"); err != nil {
		return nil, err
	}
	return l, nil
}
