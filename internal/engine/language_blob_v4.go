package engine

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/lexrun"
)

// languageBlobV4Magic identifies a structured, compressed GTSV4 grammar blob.
// Its leading bytes intentionally differ from GTSV3, gzip (0x1f 0x8b), and
// GTSBLOB\0 so runtimes without GTSV4 support fail closed cleanly.
var languageBlobV4Magic = [8]byte{'G', 'T', 'S', 'V', '4', 0, 0, 1}

const languageBlobV4FormatVersion uint16 = 1

const (
	v4SmallModeInterned byte = 3
	v4SmallModeRunCopy  byte = 4
	v4LexModeColumnar   byte = 3

	v4SmallRunCopyWindow = 256
	v4SmallRunCopyMaxPos = 16
	v4SmallRunCopyCands  = 12
)

type v4SliceSpan struct {
	start  int
	length int
}

const maxHostInt = int(^uint(0) >> 1)

// WrapLanguageBlobV4 wraps a standard RFC 1952 gzip stream holding a
// GTSV4-encoded Language payload.
func WrapLanguageBlobV4(compressed []byte) ([]byte, error) {
	if !hasGzipHeader(compressed) {
		return nil, fmt.Errorf("wrap language blob v4: payload is not gzip data")
	}
	out := make([]byte, len(languageBlobV4Magic)+len(compressed))
	copy(out, languageBlobV4Magic[:])
	copy(out[len(languageBlobV4Magic):], compressed)
	return out, nil
}

// UnwrapLanguageBlobV4 checks whether data carries a GTSV4 header. If it does
// not match the GTSV4 prefix, it returns (data, false, nil) so callers can fall
// back to GTSV3 or legacy envelope/gob decoding.
func UnwrapLanguageBlobV4(data []byte) (compressed []byte, isV4 bool, err error) {
	if !bytes.HasPrefix(data, languageBlobV4Magic[:6]) {
		return data, false, nil
	}
	if len(data) < len(languageBlobV4Magic) {
		return nil, true, fmt.Errorf("unwrap language blob v4: truncated header: got %d bytes, need %d", len(data), len(languageBlobV4Magic))
	}
	ver := binary.BigEndian.Uint16(data[6:8])
	if ver != languageBlobV4FormatVersion {
		return nil, true, fmt.Errorf("unwrap language blob v4: unsupported format version %d", ver)
	}
	payload := data[len(languageBlobV4Magic):]
	if !hasGzipHeader(payload) {
		return nil, true, fmt.Errorf("unwrap language blob v4: payload is not gzip data")
	}
	return payload, true, nil
}

// EncodeLanguageBlobV4 serializes lang in the structured GTSV4 format using
// standard-library gzip at BestCompression, preserving GTSLEX end states and
// GTSVER1 header metadata.
func EncodeLanguageBlobV4(lang *Language, generatorVersion string) ([]byte, error) {
	return EncodeLanguageBlobV4WithCompressor(lang, generatorVersion, gzipBestCompression)
}

// EncodeLanguageBlobV4WithCompressor serializes lang in GTSV4 format using a
// caller-supplied deterministic RFC 1952 gzip compressor. If compress is nil,
// standard-library gzip BestCompression is used.
func EncodeLanguageBlobV4WithCompressor(lang *Language, generatorVersion string, compress func(raw []byte) ([]byte, error)) ([]byte, error) {
	if lang == nil {
		return nil, fmt.Errorf("encode language blob v4: nil language")
	}
	f := lang.Fields()
	endStates, err := f.lexerEndStateList()
	if err != nil {
		return nil, fmt.Errorf("encode language blob v4: %w", err)
	}
	if compress == nil {
		compress = gzipBestCompression
	}
	compressed, err := compress(encodeLanguageFields(f, true))
	if err != nil {
		return nil, fmt.Errorf("compress language blob v4: %w", err)
	}
	blob, err := WrapLanguageBlobV4(compressed)
	if err != nil {
		return nil, fmt.Errorf("finalize language blob v4: %w", err)
	}
	minVersion := baseBlobRuntimeVersion
	if len(endStates) != 0 {
		blob = lexrun.WrapBuiltinEndStates(blob, endStates)
		minVersion = lexrun.BuiltinEndBlobRuntimeVersion
	}
	blob, err = wrapLanguageBlobVersionHeader(blob, minVersion, generatorVersion)
	if err != nil {
		return nil, fmt.Errorf("finalize language blob v4: %w", err)
	}
	return blob, nil
}

// EncodeLanguageBlobV4Payload serializes lang's table payload into the raw,
// uncompressed GTSV4 byte representation.
func EncodeLanguageBlobV4Payload(lang *Language) ([]byte, error) {
	if lang == nil {
		return encodeLanguageFields(&LanguageFields{}, true), nil
	}
	return encodeLanguageFields(lang.Fields(), true), nil
}

// DecodeLanguageBlobV4Payload deserializes an uncompressed GTSV4 payload into
// LanguageFields with strict bounds and budget checks against malformed inputs.
func DecodeLanguageBlobV4Payload(raw []byte) (*LanguageFields, error) {
	return decodeLanguageBlobPayload(raw, true)
}

// ---------- SmallParseTable V4 (Interned Symbol Rows) ----------

func smallSymRowKey(row []uint16) string {
	if len(row) == 0 {
		return ""
	}
	buf := make([]byte, len(row)*2)
	for i, s := range row {
		binary.LittleEndian.PutUint16(buf[i*2:], s)
	}
	return string(buf)
}

func tryEncodeSmallTablesV4(spt []uint16, sptMap []uint32) ([]byte, bool) {
	if len(spt) == 0 && len(sptMap) == 0 {
		var out v3Writer
		out.byte(v3SmallModeEmptyOrNil)
		out.byte(boolMask(spt == nil, sptMap == nil))
		return out.finish(), true
	}
	secs, offSet, ok := parseSmallTableSectionsV3(spt, sptMap)
	if !ok {
		return nil, false
	}

	rowMap := make(map[string]int)
	var rows [][]uint16
	var rowCounts []int
	secRids := make([][]int, len(secs))
	for si, sec := range secs {
		rids := make([]int, sec.groupCount)
		for g, row := range sec.syms {
			key := smallSymRowKey(row)
			id, exists := rowMap[key]
			if !exists {
				id = len(rows)
				rowMap[key] = id
				rows = append(rows, row)
				rowCounts = append(rowCounts, 0)
			}
			rowCounts[id]++
			rids[g] = id
		}
		secRids[si] = rids
	}

	orderedRows := make([][]uint16, len(rows))
	oldToNew := make([]int, len(rows))
	if len(rows) > 0 {
		perm := make([]int, len(rows))
		for i := range perm {
			perm[i] = i
		}
		sort.Slice(perm, func(i, j int) bool {
			if rowCounts[perm[i]] != rowCounts[perm[j]] {
				return rowCounts[perm[i]] > rowCounts[perm[j]]
			}
			return perm[i] < perm[j]
		})
		for newID, oldID := range perm {
			oldToNew[oldID] = newID
			orderedRows[newID] = rows[oldID]
		}
	}

	secPairs := make([][]uint64, len(secs))
	for si, sec := range secs {
		ps := make([]uint64, sec.groupCount)
		rids := secRids[si]
		for g := 0; g < int(sec.groupCount); g++ {
			rid := oldToNew[rids[g]]
			rids[g] = rid
			ps[g] = uint64(sec.vals[g])<<32 | uint64(uint32(rid))
		}
		secPairs[si] = ps
	}

	var dictLenS, dictSymS v3Writer
	dictLenS.u(uint64(len(orderedRows)))
	for _, row := range orderedRows {
		dictLenS.u(uint64(len(row)))
		var prevSym uint16
		for k, s := range row {
			if k == 0 {
				dictSymS.s(int64(s))
			} else {
				dictSymS.s(int64(s) - int64(prevSym) - 1)
			}
			prevSym = s
		}
	}

	type rcOp struct {
		isCopy bool
		off    int
		ln     int
	}
	type rcCand struct {
		bi   int
		hits int
	}

	var baseS, gcS, opS, copyOffS, valS, ridS, mapS v3Writer
	pairRecent := make(map[uint64][]int)
	prevByRid := make([]uint16, len(orderedRows))
	candHits := make(map[int]int)
	var cands []rcCand

	for si, ps := range secPairs {
		clear(candHits)
		if si > 0 {
			candHits[si-1]++
		}
		for _, pr := range ps {
			list := pairRecent[pr]
			for li := len(list) - 1; li >= 0; li-- {
				bi := list[li]
				if si-bi > v4SmallRunCopyWindow {
					break
				}
				candHits[bi]++
			}
		}
		cands = cands[:0]
		for bi, h := range candHits {
			cands = append(cands, rcCand{bi: bi, hits: h})
		}
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].hits != cands[j].hits {
				return cands[i].hits > cands[j].hits
			}
			return cands[i].bi > cands[j].bi
		})
		if len(cands) > v4SmallRunCopyCands {
			cands = cands[:v4SmallRunCopyCands]
		}

		bestBase, bestKept := 0, 0
		var bestOps []rcOp
		for _, c := range cands {
			baseP := secPairs[c.bi]
			bPos := make(map[uint64][]int, len(baseP))
			for bi, bp := range baseP {
				bPos[bp] = append(bPos[bp], bi)
			}
			var ops []rcOp
			kept, oi, minBi := 0, 0, 0
			for oi < len(ps) {
				list := bPos[ps[oi]]
				bestL, bestOff := 0, 0
				for _, bi := range list {
					// Monotonic copy offsets guarantee O(N) decode with zero backtracking.
					if bi < minBi {
						continue
					}
					l := 1
					for oi+l < len(ps) && bi+l < len(baseP) && ps[oi+l] == baseP[bi+l] {
						l++
					}
					if l > bestL {
						bestL = l
						bestOff = bi
					}
				}
				if bestL >= 1 {
					if len(ops) > 0 && ops[len(ops)-1].isCopy && ops[len(ops)-1].off+ops[len(ops)-1].ln == bestOff {
						ops[len(ops)-1].ln += bestL
					} else {
						ops = append(ops, rcOp{isCopy: true, off: bestOff, ln: bestL})
					}
					kept += bestL
					oi += bestL
					minBi = bestOff + bestL
				} else {
					if len(ops) > 0 && !ops[len(ops)-1].isCopy {
						ops[len(ops)-1].ln++
					} else {
						ops = append(ops, rcOp{isCopy: false, ln: 1})
					}
					oi++
				}
			}
			cost := 2 + len(ops)*2 + (len(ps)-kept)*2
			bestCost := len(ps) * 2
			if bestBase > 0 {
				bestCost = 2 + len(bestOps)*2 + (len(ps)-bestKept)*2
			}
			if kept > 0 && cost < bestCost {
				bestBase = si - c.bi
				bestKept = kept
				bestOps = ops
			}
		}

		for _, pr := range ps {
			list := pairRecent[pr]
			if len(list) == 0 || list[len(list)-1] != si {
				if len(list) >= v4SmallRunCopyMaxPos {
					copy(list, list[1:])
					list[len(list)-1] = si
				} else {
					list = append(list, si)
				}
				pairRecent[pr] = list
			}
		}

		baseS.u(uint64(bestBase))
		rids := secRids[si]
		vals := secs[si].vals
		if bestBase == 0 {
			gcS.u(uint64(len(ps)))
			for g := range ps {
				v := vals[g]
				rid := rids[g]
				valS.s(int64(v) - int64(prevByRid[rid]))
				prevByRid[rid] = v
				ridS.u(uint64(rid))
			}
		} else {
			opS.u(uint64(len(bestOps)))
			prevEnd, oi := 0, 0
			for _, o := range bestOps {
				if o.isCopy {
					opS.u(uint64((o.ln-1)<<1) | 1)
					copyOffS.u(uint64(o.off - prevEnd))
					prevEnd = o.off + o.ln
					oi += o.ln
				} else {
					opS.u(uint64((o.ln - 1) << 1))
					for k := 0; k < o.ln; k++ {
						v := vals[oi+k]
						rid := rids[oi+k]
						valS.s(int64(v) - int64(prevByRid[rid]))
						prevByRid[rid] = v
						ridS.u(uint64(rid))
					}
					oi += o.ln
				}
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
	out.byte(v4SmallModeRunCopy)
	out.u(uint64(len(spt)))
	out.u(uint64(len(secs)))
	out.bytes(dictLenS.finish())
	out.bytes(dictSymS.finish())
	out.bytes(baseS.finish())
	out.bytes(gcS.finish())
	out.bytes(opS.finish())
	out.bytes(copyOffS.finish())
	out.bytes(valS.finish())
	out.bytes(ridS.finish())
	out.bytes(mapS.finish())
	return out.finish(), true
}

func encodeSmallTablesV4(spt []uint16, sptMap []uint32) []byte {
	if b, ok := tryEncodeSmallTablesV4(spt, sptMap); ok {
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

func decodeSmallTablesV4(data []byte, budget *v3AllocBudget) ([]uint16, []uint32, error) {
	if len(data) == 0 {
		return decodeSmallTablesV3(data, budget)
	}
	switch data[0] {
	case v4SmallModeInterned:
		return decodeSmallTablesV4Interned(data[1:], budget)
	case v4SmallModeRunCopy:
		return decodeSmallTablesV4RunCopy(data[1:], budget)
	default:
		return decodeSmallTablesV3(data, budget)
	}
}

func decodeSmallDictV4(dictLenS, dictSymS *v3Reader) ([]v4SliceSpan, []uint16, error) {
	nDict := dictLenS.uIntBounded(maxSaneLanguageTableCount)
	if !dictLenS.reserve(nDict, 16) {
		return nil, nil, dictLenS.err
	}
	dictSpans := make([]v4SliceSpan, nDict)
	totalDictSyms := 0
	for i := 0; i < nDict; i++ {
		rowLen := dictLenS.uIntBounded(0xFFFF)
		if dictLenS.err != nil {
			return nil, nil, dictLenS.err
		}
		if rowLen > maxHostInt-totalDictSyms {
			return nil, nil, fmt.Errorf("small_tables v4: dictionary symbol count overflows int")
		}
		if !dictLenS.reserve(rowLen, 2) {
			return nil, nil, dictLenS.err
		}
		dictSpans[i] = v4SliceSpan{start: totalDictSyms, length: rowLen}
		totalDictSyms += rowLen
	}
	if err := dictLenS.done("small_tables v4 dictLen"); err != nil {
		return nil, nil, err
	}

	dictData := make([]uint16, totalDictSyms)
	for i := 0; i < nDict; i++ {
		sp := dictSpans[i]
		var prevSym uint16
		for k := 0; k < sp.length; k++ {
			var s64 int64
			if k == 0 {
				s64 = dictSymS.s()
			} else {
				s64 = int64(prevSym) + 1 + dictSymS.s()
			}
			if dictSymS.err != nil {
				return nil, nil, dictSymS.err
			}
			if s64 < 0 || s64 > 0xFFFF {
				return nil, nil, fmt.Errorf("small_tables v4: dict symbol %d out of uint16 range", s64)
			}
			s := uint16(s64)
			prevSym = s
			dictData[sp.start+k] = s
		}
	}
	if err := dictSymS.done("small_tables v4 dictSym"); err != nil {
		return nil, nil, err
	}
	return dictSpans, dictData, nil
}

func decodeSmallTablesV4Map(mapS *v3Reader, secStarts []uint32) ([]uint32, error) {
	nSecs := len(secStarts)
	mLen := mapS.uIntBounded(maxSaneLanguageTableCount)
	if !mapS.reserve(mLen, 4) {
		return nil, mapS.err
	}
	sptMap := make([]uint32, mLen)
	prevIdx := 0
	for i := 0; i < mLen; i++ {
		if nSecs == 0 {
			return nil, fmt.Errorf("small_tables v4: empty section table")
		}
		var idx64 int64
		if i == 0 {
			idx64 = mapS.s()
		} else {
			idx64 = int64(prevIdx) + 1 + mapS.s()
		}
		if mapS.err != nil {
			return nil, mapS.err
		}
		if idx64 < 0 || idx64 >= int64(nSecs) {
			return nil, fmt.Errorf("small_tables v4: section index %d out of range [0,%d)", idx64, nSecs)
		}
		prevIdx = int(idx64)
		sptMap[i] = secStarts[prevIdx]
	}
	if err := mapS.done("small_tables v4 map"); err != nil {
		return nil, err
	}
	return sptMap, nil
}

func decodeSmallTablesV4Interned(payload []byte, budget *v3AllocBudget) ([]uint16, []uint32, error) {
	sr := newV3Reader(payload, budget)
	totalSptLen := sr.uIntBounded(maxSaneLanguageTableCount)
	if sr.err != nil {
		return nil, nil, sr.err
	}
	dictLenS := sr.subReader()
	dictSymS := sr.subReader()
	gcS := sr.subReader()
	valS := sr.subReader()
	symIDS := sr.subReader()
	mapS := sr.subReader()
	if err := sr.done("small_tables v4 outer"); err != nil {
		return nil, nil, err
	}
	if !sr.reserve(totalSptLen, 2) {
		return nil, nil, sr.err
	}

	dictSpans, dictData, err := decodeSmallDictV4(dictLenS, dictSymS)
	if err != nil {
		return nil, nil, err
	}
	nDict := len(dictSpans)

	nSecs := gcS.uIntBounded(maxSaneLanguageTableCount)
	if !gcS.reserve(nSecs, 4) {
		return nil, nil, gcS.err
	}
	secStarts := make([]uint32, nSecs)
	spt := make([]uint16, totalSptLen)
	pos := 0
	for si := 0; si < nSecs; si++ {
		if totalSptLen-pos < 1 {
			return nil, nil, fmt.Errorf("small_tables v4: section %d exceeds declared length %d", si, totalSptLen)
		}
		secStarts[si] = uint32(pos)
		gcU := gcS.u()
		if gcS.err != nil {
			return nil, nil, gcS.err
		}
		if gcU > 0xFFFF {
			return nil, nil, fmt.Errorf("small_tables v4: groupCount %d overflows uint16", gcU)
		}
		gc := uint16(gcU)
		spt[pos] = gc
		pos++
		var prevVal uint16
		for g := 0; g < int(gc); g++ {
			var v64 int64
			if g == 0 {
				v64 = valS.s()
			} else {
				v64 = int64(prevVal) + valS.s()
			}
			if valS.err != nil {
				return nil, nil, valS.err
			}
			if v64 < 0 || v64 > 0xFFFF {
				return nil, nil, fmt.Errorf("small_tables v4: action %d out of uint16 range", v64)
			}
			v := uint16(v64)
			prevVal = v
			if nDict == 0 {
				return nil, nil, fmt.Errorf("small_tables v4: empty symbol-row dictionary")
			}
			rid := symIDS.uIntBounded(nDict - 1)
			if symIDS.err != nil {
				return nil, nil, symIDS.err
			}
			sp := dictSpans[rid]
			if sp.length > maxHostInt-2 || 2+sp.length > totalSptLen-pos {
				return nil, nil, fmt.Errorf("small_tables v4: group %d expands past declared length %d", g, totalSptLen)
			}
			spt[pos] = v
			spt[pos+1] = uint16(sp.length)
			copy(spt[pos+2:pos+2+sp.length], dictData[sp.start:sp.start+sp.length])
			pos += 2 + sp.length
		}
	}
	if pos != totalSptLen {
		return nil, nil, fmt.Errorf("small_tables v4: decoded length %d != declared %d", pos, totalSptLen)
	}

	sptMap, err := decodeSmallTablesV4Map(mapS, secStarts)
	if err != nil {
		return nil, nil, err
	}
	if err := gcS.done("small_tables v4 gc"); err != nil {
		return nil, nil, err
	}
	if err := valS.done("small_tables v4 val"); err != nil {
		return nil, nil, err
	}
	if err := symIDS.done("small_tables v4 symID"); err != nil {
		return nil, nil, err
	}
	return spt, sptMap, nil
}

func decodeSmallTablesV4RunCopy(payload []byte, budget *v3AllocBudget) ([]uint16, []uint32, error) {
	sr := newV3Reader(payload, budget)
	totalSptLen := sr.uIntBounded(maxSaneLanguageTableCount)
	nSecs := sr.uIntBounded(maxSaneLanguageTableCount)
	if sr.err != nil {
		return nil, nil, sr.err
	}
	dictLenS := sr.subReader()
	dictSymS := sr.subReader()
	baseS := sr.subReader()
	gcS := sr.subReader()
	opS := sr.subReader()
	copyOffS := sr.subReader()
	valS := sr.subReader()
	ridS := sr.subReader()
	mapS := sr.subReader()
	if err := sr.done("small_tables v4 rc outer"); err != nil {
		return nil, nil, err
	}
	if !sr.reserve(totalSptLen, 2) || !sr.reserve(nSecs, 4) {
		return nil, nil, sr.err
	}

	dictSpans, dictData, err := decodeSmallDictV4(dictLenS, dictSymS)
	if err != nil {
		return nil, nil, err
	}
	nDict := len(dictSpans)
	if !sr.reserve(nDict, 2) {
		return nil, nil, sr.err
	}
	prevByRid := make([]uint16, nDict)
	secStarts := make([]uint32, nSecs)
	spt := make([]uint16, totalSptLen)
	pos := 0

	decodeAdd := func() error {
		if nDict == 0 {
			return fmt.Errorf("small_tables v4 rc: empty symbol-row dictionary")
		}
		d := valS.s()
		if valS.err != nil {
			return valS.err
		}
		rid := ridS.uIntBounded(nDict - 1)
		if ridS.err != nil {
			return ridS.err
		}
		v64 := int64(prevByRid[rid]) + d
		if v64 < 0 || v64 > 0xFFFF {
			return fmt.Errorf("small_tables v4 rc: action %d out of uint16 range", v64)
		}
		v := uint16(v64)
		prevByRid[rid] = v
		sp := dictSpans[rid]
		if sp.length > maxHostInt-2 || 2+sp.length > totalSptLen-pos {
			return fmt.Errorf("small_tables v4 rc: group expands past declared length %d", totalSptLen)
		}
		spt[pos] = v
		spt[pos+1] = uint16(sp.length)
		copy(spt[pos+2:pos+2+sp.length], dictData[sp.start:sp.start+sp.length])
		pos += 2 + sp.length
		return nil
	}

	for si := 0; si < nSecs; si++ {
		if totalSptLen-pos < 1 {
			return nil, nil, fmt.Errorf("small_tables v4 rc: section %d exceeds declared length %d", si, totalSptLen)
		}
		hdrPos := pos
		secStarts[si] = uint32(hdrPos)
		pos++
		b := baseS.uIntBounded(si)
		if baseS.err != nil {
			return nil, nil, baseS.err
		}
		if b == 0 {
			gc := gcS.uIntBounded(0xFFFF)
			if gcS.err != nil {
				return nil, nil, gcS.err
			}
			spt[hdrPos] = uint16(gc)
			for g := 0; g < gc; g++ {
				if err := decodeAdd(); err != nil {
					return nil, nil, err
				}
			}
			continue
		}

		bi := si - b
		baseStart := int(secStarts[bi])
		baseEnd := int(secStarts[bi+1])
		if baseStart >= baseEnd || baseEnd > hdrPos {
			return nil, nil, fmt.Errorf("small_tables v4 rc: invalid base section %d bounds [%d,%d)", bi, baseStart, baseEnd)
		}
		baseGC := int(spt[baseStart])
		srcGrp := 0
		srcPos := baseStart + 1
		outGroups := 0
		nOps := opS.uIntBounded(0xFFFF)
		if opS.err != nil {
			return nil, nil, opS.err
		}
		for oi := 0; oi < nOps; oi++ {
			op := opS.u()
			if opS.err != nil {
				return nil, nil, opS.err
			}
			if op == ^uint64(0) || (op>>1) >= 0xFFFF {
				return nil, nil, fmt.Errorf("small_tables v4 rc: op length overflows uint16")
			}
			isCopy := op&1 != 0
			ln := int((op >> 1) + 1)
			if ln > 0xFFFF-outGroups {
				return nil, nil, fmt.Errorf("small_tables v4 rc: section %d groupCount overflows uint16", si)
			}
			if isCopy {
				skipU := copyOffS.u()
				if copyOffS.err != nil {
					return nil, nil, copyOffS.err
				}
				if skipU > uint64(baseGC-srcGrp) {
					return nil, nil, fmt.Errorf("small_tables v4 rc: copy skip %d exceeds remaining base groups %d", skipU, baseGC-srcGrp)
				}
				targetGrp := srcGrp + int(skipU)
				if ln > baseGC-targetGrp {
					return nil, nil, fmt.Errorf("small_tables v4 rc: copy length %d exceeds base groups %d", ln, baseGC-targetGrp)
				}
				for srcGrp < targetGrp {
					if baseEnd-srcPos < 2 {
						return nil, nil, fmt.Errorf("small_tables v4 rc: corrupt base section %d", bi)
					}
					sc := int(spt[srcPos+1])
					if sc > baseEnd-srcPos-2 {
						return nil, nil, fmt.Errorf("small_tables v4 rc: corrupt base group %d", srcGrp)
					}
					srcPos += 2 + sc
					srcGrp++
				}
				copyStart := srcPos
				for k := 0; k < ln; k++ {
					if baseEnd-srcPos < 2 {
						return nil, nil, fmt.Errorf("small_tables v4 rc: corrupt base section %d", bi)
					}
					sc := int(spt[srcPos+1])
					if sc > baseEnd-srcPos-2 {
						return nil, nil, fmt.Errorf("small_tables v4 rc: corrupt base group %d", srcGrp)
					}
					srcPos += 2 + sc
					srcGrp++
				}
				nWords := srcPos - copyStart
				if nWords > totalSptLen-pos {
					return nil, nil, fmt.Errorf("small_tables v4 rc: copy expands past declared length %d", totalSptLen)
				}
				copy(spt[pos:pos+nWords], spt[copyStart:srcPos])
				pos += nWords
			} else {
				for k := 0; k < ln; k++ {
					if err := decodeAdd(); err != nil {
						return nil, nil, err
					}
				}
			}
			outGroups += ln
		}
		spt[hdrPos] = uint16(outGroups)
	}
	if pos != totalSptLen {
		return nil, nil, fmt.Errorf("small_tables v4 rc: decoded length %d != declared %d", pos, totalSptLen)
	}

	sptMap, err := decodeSmallTablesV4Map(mapS, secStarts)
	if err != nil {
		return nil, nil, err
	}
	if err := baseS.done("small_tables v4 rc base"); err != nil {
		return nil, nil, err
	}
	if err := gcS.done("small_tables v4 rc gc"); err != nil {
		return nil, nil, err
	}
	if err := opS.done("small_tables v4 rc op"); err != nil {
		return nil, nil, err
	}
	if err := copyOffS.done("small_tables v4 rc copyOff"); err != nil {
		return nil, nil, err
	}
	if err := valS.done("small_tables v4 rc val"); err != nil {
		return nil, nil, err
	}
	if err := ridS.done("small_tables v4 rc rid"); err != nil {
		return nil, nil, err
	}
	return spt, sptMap, nil
}

// ---------- LexStates V4 (Columnar Deduplicated Unsorted Transitions) ----------

func unsortedLexListKey(trs []LexTransition) string {
	if len(trs) == 0 {
		return ""
	}
	buf := make([]byte, len(trs)*13)
	for i, tr := range trs {
		off := i * 13
		binary.LittleEndian.PutUint32(buf[off:], uint32(int32(tr.Lo)))
		binary.LittleEndian.PutUint32(buf[off+4:], uint32(int32(tr.Hi)))
		binary.LittleEndian.PutUint32(buf[off+8:], uint32(int32(tr.NextState)))
		if tr.Skip {
			buf[off+12] = 1
		}
	}
	return string(buf)
}

func encodeLexStatesV4(states []LexState) []byte {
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

	states = plainLexStates(states)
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
	var rangeSets [][]ccore.LexRange
	var rangeCounts []int

	internRangeSet := func(rs []ccore.LexRange) int {
		var kb v3Writer
		var prevHi int32 = -1
		for _, r := range rs {
			kb.s(int64(r.Lo) - int64(prevHi) - 1)
			kb.u(uint64(int64(r.Hi) - int64(r.Lo)))
			prevHi = r.Hi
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

	uuMap := make(map[string]int)
	var uuLists [][]LexTransition
	var uuCounts []int
	stateUURawID := make([]int, len(states))
	plans := make([]rawStatePlan, len(states))

	for i, ls := range states {
		if !lexTransitionsSortedCanonicalV3(ls.Transitions) {
			key := unsortedLexListKey(ls.Transitions)
			id, exists := uuMap[key]
			if !exists {
				id = len(uuLists)
				uuMap[key] = id
				uuLists = append(uuLists, ls.Transitions)
				uuCounts = append(uuCounts, 0)
			}
			uuCounts[id]++
			stateUURawID[i] = id
			plans[i] = rawStatePlan{sorted: false}
			continue
		}
		byKey := make(map[groupKey][]ccore.LexRange)
		var keys []groupKey
		for _, tr := range ls.Transitions {
			gk := groupKey{tr.NextState, tr.Skip}
			if _, ok := byKey[gk]; !ok {
				keys = append(keys, gk)
			}
			byKey[gk] = append(byKey[gk], ccore.LexRange{Lo: tr.Lo, Hi: tr.Hi})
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

	orderedRS := make([][]ccore.LexRange, len(rangeSets))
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

	orderedUU := make([][]LexTransition, len(uuLists))
	oldToNewUU := make([]int, len(uuLists))
	if len(uuLists) > 0 {
		perm := make([]int, len(uuLists))
		for i := range perm {
			perm[i] = i
		}
		sort.Slice(perm, func(i, j int) bool {
			if uuCounts[perm[i]] != uuCounts[perm[j]] {
				return uuCounts[perm[i]] > uuCounts[perm[j]]
			}
			return perm[i] < perm[j]
		})
		for newID, oldID := range perm {
			oldToNewUU[oldID] = newID
			orderedUU[newID] = uuLists[oldID]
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

	var flagS, tokS, prioS, defS, eofS, listIDS, uuListIDS v3Writer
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
		if !plans[i].sorted {
			uuListIDS.u(uint64(oldToNewUU[stateUURawID[i]]))
		} else if ls.Transitions != nil {
			listIDS.u(uint64(stateListID[i]))
		}
	}

	var rsLenS, rsLoS, rsSpanS v3Writer
	rsLenS.u(uint64(len(orderedRS)))
	for _, rs := range orderedRS {
		rsLenS.u(uint64(len(rs)))
		var prevHi int32 = -1
		for _, r := range rs {
			rsLoS.s(int64(r.Lo) - int64(prevHi) - 1)
			rsSpanS.u(uint64(int64(r.Hi) - int64(r.Lo)))
			prevHi = r.Hi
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

	var uuCntS, uuLoS, uuSpanS, uuNextS v3Writer
	var uuSkipBits []byte
	skipBitPos := 0
	uuCntS.u(uint64(len(orderedUU)))
	for _, trs := range orderedUU {
		uuCntS.u(uint64(len(trs)))
		var prevLo, prevNext int64
		for k, tr := range trs {
			if k == 0 {
				uuLoS.s(int64(tr.Lo))
				uuNextS.s(int64(tr.NextState))
			} else {
				uuLoS.s(int64(tr.Lo) - prevLo)
				uuNextS.s(int64(tr.NextState) - prevNext)
			}
			prevLo = int64(tr.Lo)
			prevNext = int64(tr.NextState)
			uuSpanS.s(int64(tr.Hi) - int64(tr.Lo))
			if skipBitPos%8 == 0 {
				uuSkipBits = append(uuSkipBits, 0)
			}
			if tr.Skip {
				uuSkipBits[skipBitPos/8] |= 1 << (skipBitPos % 8)
			}
			skipBitPos++
		}
	}

	var out v3Writer
	out.byte(v4LexModeColumnar)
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
	out.bytes(uuListIDS.finish())
	out.bytes(uuCntS.finish())
	out.bytes(uuLoS.finish())
	out.bytes(uuSpanS.finish())
	out.bytes(uuNextS.finish())
	out.bytes(uuSkipBits)
	return out.finish()
}

func decodeLexStatesV4(data []byte, budget *v3AllocBudget) ([]LexState, error) {
	if len(data) == 0 || data[0] != v4LexModeColumnar {
		return decodeLexStatesStructuredV3(data, budget)
	}
	sr := newV3Reader(data[1:], budget)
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
	uuListIDS := sr.subReader()
	uuCntS := sr.subReader()
	uuLoS := sr.subReader()
	uuSpanS := sr.subReader()
	uuNextS := sr.subReader()
	uuSkipBytes := sr.slice()
	if err := sr.done("lex_states v4 outer"); err != nil {
		return nil, err
	}

	nRS := rsLenS.uIntBounded(maxSaneLanguageTableCount)
	if !rsLenS.reserve(nRS, 24) {
		return nil, rsLenS.err
	}
	rangeSpans := make([]v4SliceSpan, nRS)
	rangePoolCap := rsSpanS.varints()
	if rangePoolCap > 1<<20 {
		rangePoolCap = 1 << 20
	}
	rangePool := make([]ccore.LexRange, 0, rangePoolCap)
	for i := 0; i < nRS; i++ {
		m := rsLenS.uIntBounded(0x110000 + 1)
		if !rsLenS.reserve(m, 8) {
			return nil, rsLenS.err
		}
		start := len(rangePool)
		var prevHi int64 = -1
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
				return nil, fmt.Errorf("lex_states v4: range out of rune bounds lo=%d span=%d", lo64, span64)
			}
			hi64 := lo64 + int64(span64)
			if hi64 > 0x7FFFFFFF {
				return nil, fmt.Errorf("lex_states v4: range hi %d overflows int32", hi64)
			}
			prevHi = hi64
			rangePool = append(rangePool, ccore.LexRange{Lo: rune(lo64), Hi: rune(hi64)})
		}
		rangeSpans[i] = v4SliceSpan{start: start, length: m}
	}
	if err := rsLenS.done("lex_states v4 rsLen"); err != nil {
		return nil, err
	}
	if err := rsLoS.done("lex_states v4 rsLo"); err != nil {
		return nil, err
	}
	if err := rsSpanS.done("lex_states v4 rsSpan"); err != nil {
		return nil, err
	}
	rangeSets := make([][]ccore.LexRange, nRS)
	for i, sp := range rangeSpans {
		rangeSets[i] = rangePool[sp.start : sp.start+sp.length]
	}

	nUL := ulCntS.uIntBounded(maxSaneLanguageTableCount)
	if !ulCntS.reserve(nUL, 24) {
		return nil, ulCntS.err
	}
	uniqueTransitions := make([][]LexTransition, nUL)
	var groups []v3LexGroup
	var folder lexListFolder
	for i := 0; i < nUL; i++ {
		gCnt := ulCntS.uIntBounded(maxSaneLanguageTableCount)
		if ulCntS.err != nil {
			return nil, ulCntS.err
		}
		groups = groups[:0]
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
				return nil, fmt.Errorf("lex_states v4: NextState %d out of int32 bounds", next64)
			}
			prevNext = next64
			skip := ulSkipS.byte() != 0
			if ulSkipS.err != nil {
				return nil, ulSkipS.err
			}
			if nRS == 0 {
				return nil, fmt.Errorf("lex_states v4: empty rangeSet dictionary")
			}
			rsID := ulRsIDS.uIntBounded(nRS - 1)
			if ulRsIDS.err != nil {
				return nil, ulRsIDS.err
			}
			if !ulCntS.reserve(len(rangeSets[rsID]), 24) {
				return nil, ulCntS.err
			}
			if len(rangeSets[rsID]) > 0 {
				groups = append(groups, v3LexGroup{next: int(next64), skip: skip, ranges: rangeSets[rsID]})
			}
		}
		folder.buf = joinLexGroupsV3(folder.buf[:0], &folder.core, groups)
		uniqueTransitions[i] = folder.keep()
	}
	if err := ulCntS.done("lex_states v4 ulCnt"); err != nil {
		return nil, err
	}
	if err := ulTgtS.done("lex_states v4 ulTgt"); err != nil {
		return nil, err
	}
	if err := ulSkipS.done("lex_states v4 ulSkip"); err != nil {
		return nil, err
	}
	if err := ulRsIDS.done("lex_states v4 ulRsID"); err != nil {
		return nil, err
	}

	nUU := uuCntS.uIntBounded(maxSaneLanguageTableCount)
	if !uuCntS.reserve(nUU, 16) {
		return nil, uuCntS.err
	}
	uuSpans := make([]v4SliceSpan, nUU)
	totalUUTrs := 0
	for i := 0; i < nUU; i++ {
		m := uuCntS.uIntBounded(maxSaneLanguageTableCount)
		if uuCntS.err != nil {
			return nil, uuCntS.err
		}
		if m > maxHostInt-totalUUTrs {
			return nil, fmt.Errorf("lex_states v4: unsorted transition count overflows int")
		}
		if !uuCntS.reserve(m, 24) {
			return nil, uuCntS.err
		}
		uuSpans[i] = v4SliceSpan{start: totalUUTrs, length: m}
		totalUUTrs += m
	}
	if err := uuCntS.done("lex_states v4 uuCnt"); err != nil {
		return nil, err
	}

	wantSkipBytes := (totalUUTrs + 7) / 8
	if len(uuSkipBytes) != wantSkipBytes {
		return nil, fmt.Errorf("lex_states v4: uuSkip byte length %d != %d", len(uuSkipBytes), wantSkipBytes)
	}

	uuFolded := make([][]LexTransition, nUU)
	var run []ccore.LexRange
	skipBitPos := 0
	for i := 0; i < nUU; i++ {
		sp := uuSpans[i]
		folder.buf, run = folder.buf[:0], run[:0]
		var prevLo, prevNext int64
		var curNext int
		var curSkip bool
		for k := 0; k < sp.length; k++ {
			var lo64, next64 int64
			if k == 0 {
				lo64 = uuLoS.s()
				next64 = uuNextS.s()
			} else {
				lo64 = prevLo + uuLoS.s()
				next64 = prevNext + uuNextS.s()
			}
			span64 := uuSpanS.s()
			if uuLoS.err != nil {
				return nil, uuLoS.err
			}
			if uuSpanS.err != nil {
				return nil, uuSpanS.err
			}
			if uuNextS.err != nil {
				return nil, uuNextS.err
			}
			if lo64 < -0x80000000 || lo64 > 0x7FFFFFFF || next64 < -0x80000000 || next64 > 0x7FFFFFFF {
				return nil, fmt.Errorf("lex_states v4: unsorted transition out of int32 bounds")
			}
			if span64 < -0xFFFFFFFF || span64 > 0xFFFFFFFF {
				return nil, fmt.Errorf("lex_states v4: unsorted range span %d out of int32 delta bounds", span64)
			}
			hi64 := lo64 + span64
			if hi64 < -0x80000000 || hi64 > 0x7FFFFFFF {
				return nil, fmt.Errorf("lex_states v4: unsorted range hi %d out of int32 bounds", hi64)
			}
			prevLo = lo64
			prevNext = next64
			sk := uuSkipBytes[skipBitPos/8]&(1<<(skipBitPos%8)) != 0
			skipBitPos++
			if int(next64) != curNext || sk != curSkip {
				folder.buf = folder.core.Append(folder.buf, run, curNext, curSkip)
				curNext, curSkip, run = int(next64), sk, run[:0]
			}
			run = append(run, ccore.LexRange{Lo: rune(lo64), Hi: rune(hi64)})
		}
		folder.buf = folder.core.Append(folder.buf, run, curNext, curSkip)
		uuFolded[i] = folder.keep()
	}
	if err := uuLoS.done("lex_states v4 uuLo"); err != nil {
		return nil, err
	}
	if err := uuSpanS.done("lex_states v4 uuSpan"); err != nil {
		return nil, err
	}
	if err := uuNextS.done("lex_states v4 uuNext"); err != nil {
		return nil, err
	}

	if !sr.reserve(n, 48) {
		return nil, sr.err
	}
	states := make([]LexState, n)
	stateUUID := make([]int, n)
	for i := range stateUUID {
		stateUUID[i] = -1
	}
	totalStateTrs := 0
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
		if f&^0x0F != 0 {
			return nil, fmt.Errorf("lex_states v4: state %d has unknown flag bits %#x", i, f)
		}
		isNil := f&4 != 0
		unsorted := f&8 != 0
		if isNil && unsorted {
			return nil, fmt.Errorf("lex_states v4: state %d sets conflicting nil and unsorted flags", i)
		}
		if tokU > 0xFFFF || prio64 < -32768 || prio64 > 32767 || def64 < -0x80000000 || def64 > 0x7FFFFFFF || eof64 < -0x80000000 || eof64 > 0x7FFFFFFF {
			return nil, fmt.Errorf("lex_states v4: state %d header value out of range", i)
		}
		ls := LexState{
			AcceptToken:    Symbol(tokU),
			AcceptPriority: int16(prio64),
			Skip:           f&1 != 0,
			AcceptEOF:      f&2 != 0,
			Default:        int(def64),
			EOF:            int(eof64),
		}
		if unsorted {
			if nUU == 0 {
				return nil, fmt.Errorf("lex_states v4: state %d references empty unsorted transition table", i)
			}
			uid := uuListIDS.uIntBounded(nUU - 1)
			if uuListIDS.err != nil {
				return nil, uuListIDS.err
			}
			m := len(uuFolded[uid])
			if m > maxHostInt-totalStateTrs {
				return nil, fmt.Errorf("lex_states v4: assembled unsorted transition count overflows int")
			}
			if !sr.reserve(m, 24) {
				return nil, sr.err
			}
			totalStateTrs += m
			stateUUID[i] = uid
		} else if !isNil {
			if nUL == 0 {
				return nil, fmt.Errorf("lex_states v4: state %d references empty unique transition list table", i)
			}
			id := listIDS.uIntBounded(nUL - 1)
			if listIDS.err != nil {
				return nil, listIDS.err
			}
			ls.Transitions = uniqueTransitions[id]
		}
		states[i] = ls
	}

	if totalStateTrs > 0 {
		flatTrs := make([]LexTransition, totalStateTrs)
		off := 0
		for i, uid := range stateUUID {
			if uid < 0 {
				continue
			}
			src := uuFolded[uid]
			m := len(src)
			copy(flatTrs[off:off+m], src)
			states[i].Transitions = flatTrs[off : off+m : off+m]
			off += m
		}
	}

	if err := flagS.done("lex_states v4 flags"); err != nil {
		return nil, err
	}
	if err := tokS.done("lex_states v4 tok"); err != nil {
		return nil, err
	}
	if err := prioS.done("lex_states v4 prio"); err != nil {
		return nil, err
	}
	if err := defS.done("lex_states v4 def"); err != nil {
		return nil, err
	}
	if err := eofS.done("lex_states v4 eof"); err != nil {
		return nil, err
	}
	if err := listIDS.done("lex_states v4 listIDs"); err != nil {
		return nil, err
	}
	if err := uuListIDS.done("lex_states v4 uuListIDs"); err != nil {
		return nil, err
	}
	return states, nil
}
