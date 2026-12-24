package engine

import (
	"slices"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// A loaded Language has transitions with character sets, and the core reads
// them in place: LexTransition and ccore.LexTrans are the same memory. Grammar
// files and languages built in memory have one range in each transition.

var (
	_ [unsafe.Sizeof(LexTransition{})]struct{}             = [unsafe.Sizeof(ccore.LexTrans{})]struct{}{}
	_ [unsafe.Offsetof(LexTransition{}.Lo)]struct{}        = [unsafe.Offsetof(ccore.LexTrans{}.Lo)]struct{}{}
	_ [unsafe.Offsetof(LexTransition{}.Hi)]struct{}        = [unsafe.Offsetof(ccore.LexTrans{}.Hi)]struct{}{}
	_ [unsafe.Offsetof(LexTransition{}.NextState)]struct{} = [unsafe.Offsetof(ccore.LexTrans{}.Next)]struct{}{}
	_ [unsafe.Offsetof(LexTransition{}.Skip)]struct{}      = [unsafe.Offsetof(ccore.LexTrans{}.Skip)]struct{}{}
	_ [unsafe.Offsetof(LexTransition{}.set)]struct{}       = [unsafe.Offsetof(ccore.LexTrans{}.Set)]struct{}{}
)

func coreLexTrans(ts []LexTransition) []ccore.LexTrans {
	return unsafe.Slice((*ccore.LexTrans)(unsafe.Pointer(unsafe.SliceData(ts))), len(ts))
}

func hostLexTrans(ts []ccore.LexTrans) []LexTransition {
	return unsafe.Slice((*LexTransition)(unsafe.Pointer(unsafe.SliceData(ts))), len(ts))
}

// lexListKey identifies a list of transitions by its memory. Lex states share
// the lists that a grammar file stores once.
type lexListKey struct {
	first *LexTransition
	n     int
}

// lexListFolder folds the transition lists of one lexer.
type lexListFolder struct {
	core  ccore.LexFolder
	buf   []ccore.LexTrans
	free  []ccore.LexTrans // memory for the next lists, most of which are short
	lists map[lexListKey][]LexTransition
}

// keep returns a copy of the list in buf.
func (f *lexListFolder) keep() []LexTransition {
	n := len(f.buf)
	if n == 0 {
		return []LexTransition{}
	}
	if n > len(f.free) {
		f.free = make([]ccore.LexTrans, max(n, 128))
	}
	list := f.free[:n:n]
	f.free = f.free[n:]
	copy(list, f.buf)
	return hostLexTrans(list)
}

// fold returns the folded form of a list, which is the list itself when
// nothing in it folds. Lists that were shared stay shared.
func (f *lexListFolder) fold(ts []LexTransition) []LexTransition {
	if len(ts) < 2 {
		return ts
	}
	key := lexListKey{&ts[0], len(ts)}
	if known, ok := f.lists[key]; ok {
		return known
	}
	f.buf = f.core.Fold(f.buf[:0], coreLexTrans(ts))
	if len(f.buf) == len(ts) {
		return ts
	}
	if f.lists == nil {
		f.lists = make(map[lexListKey][]LexTransition)
	}
	folded := f.keep()
	f.lists[key] = folded
	return folded
}

// foldLexStates folds the lists of the states in place.
func foldLexStates(states []LexState) {
	var f lexListFolder
	for i := range states {
		states[i].Transitions = f.fold(states[i].Transitions)
	}
}

// lexRangeCount returns the number of character ranges in a list.
func lexRangeCount(ts []LexTransition) int {
	n := 0
	for i, trans := 0, coreLexTrans(ts); i < len(trans); i++ {
		n += len(trans[i].Ranges())
	}
	return n
}

// PlainTransitions returns the transitions of the state with one character
// range in each, in the order in which the lexer tries them. The result is
// s.Transitions when no transition there has several ranges.
func (s *LexState) PlainTransitions() []LexTransition {
	n := lexRangeCount(s.Transitions)
	if n == len(s.Transitions) {
		return s.Transitions
	}
	plain := make([]LexTransition, 0, n)
	for i := range s.Transitions {
		t := &s.Transitions[i]
		for _, r := range coreLexTrans(s.Transitions)[i].Ranges() {
			plain = append(plain, LexTransition{Lo: r.Lo, Hi: r.Hi, NextState: t.NextState, Skip: t.Skip})
		}
	}
	return plain
}

// plainLexStates returns the states with their PlainTransitions, as a grammar
// file holds them. The argument stays as it is. States that share a list share
// its plain form.
func plainLexStates(states []LexState) []LexState {
	out := slices.Clone(states)
	lists := make(map[lexListKey][]LexTransition)
	for i := range out {
		ts := out[i].Transitions
		if len(ts) == 0 {
			continue
		}
		key := lexListKey{&ts[0], len(ts)}
		plain, ok := lists[key]
		if !ok {
			plain = out[i].PlainTransitions()
			lists[key] = plain
		}
		out[i].Transitions = plain
	}
	return out
}
