package ccore

import "unsafe"

// LexTrans maps a character set to a next state. The set is the range from Lo
// to Hi or, when it has gaps, Set; Lo and Hi are then its first and its last
// character. Next is an int and the fields have this order because the root's
// LexTransition is the same memory (internal/engine/lex_fold.go).
type LexTrans struct {
	Lo, Hi rune
	Next   int
	Skip   bool    // C SKIP(state): consume the character and reset the token start
	Set    *LexSet `json:",omitempty"`
}

// LexSet is a character set of two or more ranges in ascending order. The
// transitions of a grammar that have equal sets share one.
type LexSet struct{ Ranges []LexRange }

// LexRange is a range of characters (inclusive).
type LexRange struct{ Lo, Hi rune }

// Ranges returns the ranges of the character set in ascending order.
func (t *LexTrans) Ranges() []LexRange {
	if t.Set != nil {
		return t.Set.Ranges
	}
	return unsafe.Slice((*LexRange)(unsafe.Pointer(t)), 1) // Lo and Hi
}

// Has reports whether ch is in the character set.
func (t *LexTrans) Has(ch rune) bool {
	return ch >= t.Lo && ch <= t.Hi && (t.Set == nil || t.Set.has(ch))
}

// asciiRanges returns the ranges that can hold an ASCII character: none when
// the set lies outside ASCII.
func (t *LexTrans) asciiRanges() []LexRange {
	if t.Hi < 0 || t.Lo >= 0x80 {
		return nil
	}
	return t.Ranges()
}

func (s *LexSet) has(ch rune) bool {
	lo, hi := 0, len(s.Ranges)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if s.Ranges[mid].Hi < ch {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo < len(s.Ranges) && s.Ranges[lo].Lo <= ch
}

// LexFolder joins transitions with one range each into transitions with sets.
// The letters of an identifier are several hundred ranges, and a grammar has
// them in most of its lex states. The zero value is ready for use.
type LexFolder struct {
	sets map[string]*LexSet // by the memory of their ranges
	run  []LexRange
}

// Fold appends the transitions of ts to dst, with neighbours joined that lead
// to the same state (see Append).
func (f *LexFolder) Fold(dst, ts []LexTrans) []LexTrans {
	for len(ts) > 0 {
		t := ts[0]
		if t.Set != nil {
			dst, ts = append(dst, t), ts[1:]
			continue
		}
		f.run = f.run[:0]
		for len(ts) > 0 && ts[0].Set == nil && ts[0].Next == t.Next && ts[0].Skip == t.Skip {
			f.run, ts = append(f.run, LexRange{ts[0].Lo, ts[0].Hi}), ts[1:]
		}
		dst = f.Append(dst, f.run, t.Next, t.Skip)
	}
	return dst
}

// Append appends transitions to dst that lead from each range of rs to next.
// Neighbours that one set can hold become one transition. The order of the
// ranges stays, so the first transition of a list that has a character is the
// same with sets and without. A range that starts outside ASCII begins another
// set, because the letters outside ASCII are the same in many states with
// different ASCII letters.
func (f *LexFolder) Append(dst []LexTrans, rs []LexRange, next int, skip bool) []LexTrans {
	for len(rs) > 0 {
		n := 1
		for n < len(rs) && lexRangesJoin(rs[n-1], rs[n]) {
			n++
		}
		t := LexTrans{Lo: rs[0].Lo, Hi: rs[n-1].Hi, Next: next, Skip: skip}
		if n > 1 {
			t.Set = f.set(rs[:n])
		}
		dst, rs = append(dst, t), rs[n:]
	}
	return dst
}

// lexRangesJoin reports whether one set can hold a and b, the range after a.
func lexRangesJoin(a, b LexRange) bool {
	return a.Lo <= a.Hi && a.Hi < b.Lo && b.Lo <= b.Hi && (a.Lo < 0x80) == (b.Lo < 0x80)
}

func (f *LexFolder) set(rs []LexRange) *LexSet {
	if s := f.sets[lexRangeBytes(rs)]; s != nil {
		return s
	}
	s := &LexSet{Ranges: append(make([]LexRange, 0, len(rs)), rs...)}
	if f.sets == nil {
		f.sets = make(map[string]*LexSet)
	}
	f.sets[lexRangeBytes(s.Ranges)] = s
	return s
}

func lexRangeBytes(rs []LexRange) string {
	return unsafe.String((*byte)(unsafe.Pointer(&rs[0])), len(rs)*int(unsafe.Sizeof(rs[0])))
}
