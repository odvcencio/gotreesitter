// Package diag holds internal diagnostic profilers that observe parser
// behavior without expanding the public gotreesitter root API.
package diag

import (
	"sort"
	"sync"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

var (
	parserHookMu sync.RWMutex
	parserHook   func(parser any, profile *AmbiguityProfile)
)

// RegisterParserHook registers the root package's callback for attaching an
// AmbiguityProfile to a *gotreesitter.Parser. Called once from the root
// package's init function.
func RegisterParserHook(fn func(parser any, profile *AmbiguityProfile)) {
	if fn == nil {
		panic("diag: RegisterParserHook needs a non-nil function")
	}
	parserHookMu.Lock()
	defer parserHookMu.Unlock()
	if parserHook != nil {
		panic("diag: RegisterParserHook called twice")
	}
	parserHook = fn
}

// SetParserAmbiguityProfile attaches profile to a *gotreesitter.Parser (passed
// as any so internal/diag does not import the root package). Passing nil
// detaches any previously installed profile.
func SetParserAmbiguityProfile(parser any, profile *AmbiguityProfile) {
	if parser == nil {
		return
	}
	parserHookMu.RLock()
	fn := parserHook
	parserHookMu.RUnlock()
	if fn == nil {
		panic("diag: no parser hook registered (the root gotreesitter package is not linked)")
	}
	fn(parser, profile)
}

// AmbiguityProfile aggregates parser states/lookaheads that contribute to GLR
// fanout. It is intended for internal diagnostics and benchmark runs.
type AmbiguityProfile struct {
	mu            sync.Mutex
	entries       map[AmbiguityKey]*AmbiguityStat
	reduceEntries map[AmbiguityKey]*AmbiguityStat
	chainEntries  map[AmbiguityKey]*AmbiguityStat
	mergeEntries  map[uint32]*AmbiguityStat
}

// AmbiguityKey identifies one parse-table ambiguity bucket.
type AmbiguityKey struct {
	State                          uint32
	Lookahead                      uint16
	ActionCount                    uint8
	ShiftCount                     uint8
	ReduceCount                    uint8
	ReduceSymbol                   uint16
	ChildCount                     uint8
	ProductionID                   uint16
	ReduceChainTerminalState       uint32
	ReduceChainTerminalActionClass uint8
}

// AmbiguityStat is a snapshot row from AmbiguityProfile.
type AmbiguityStat struct {
	State                          uint32
	Lookahead                      uint16
	ActionCount                    uint8
	ShiftCount                     uint8
	ReduceCount                    uint8
	ReduceSymbol                   uint16
	ChildCount                     uint8
	ProductionID                   uint16
	Actions                        []ccore.Action
	Hits                           uint64
	Forks                          uint64
	MultiStackHits                 uint64
	StackInTotal                   uint64
	StackInMax                     int
	ReduceChainHits                uint64
	ReduceChainSteps               uint64
	ReduceChainMaxLen              int
	ReduceChainNanos               int64
	ReduceChainRuns                uint64
	ReduceChainClassHits           uint64
	ReduceChainStopNoAction        uint64
	ReduceChainStopMulti           uint64
	ReduceChainStopShift           uint64
	ReduceChainStopAccept          uint64
	ReduceChainStopDead            uint64
	ReduceChainStopCycle           uint64
	ReduceChainStopLimit           uint64
	ReduceChainTerminalState       uint32
	ReduceChainTerminalActionClass uint8
	ActionNanos                    int64
	ExtraShiftNanos                int64
	NoActionNanos                  int64
	ConflictChoiceNanos            int64
	ConflictForkNanos              int64
	SingleShiftNanos               int64
	SingleReduceNanos              int64
	SingleAcceptNanos              int64
	SingleRecoverNanos             int64
	SingleOtherNanos               int64
	MergeCalls                     uint64
	MergeStacksIn                  uint64
	MergeStacksOut                 uint64
	MergeStacksInMax               int
	MergeStacksOutMax              int
}

// ActionTimingKind classifies action-dispatch timing buckets recorded on the
// legacy parser path.
type ActionTimingKind uint8

const (
	ActionExtraShift ActionTimingKind = iota + 1
	ActionNoAction
	ActionConflictChoice
	ActionConflictFork
	ActionSingleShift
	ActionSingleReduce
	ActionSingleAccept
	ActionSingleRecover
	ActionSingleOther
)

// ReduceChainStopReason classifies why a deterministic reduce chain stopped.
type ReduceChainStopReason uint8

const (
	ReduceChainStopNoAction ReduceChainStopReason = iota + 1
	ReduceChainStopMulti
	ReduceChainStopShift
	ReduceChainStopAccept
	ReduceChainStopDead
	ReduceChainStopCycle
	ReduceChainStopLimit
)

// NewAmbiguityProfile creates an empty GLR ambiguity profile.
func NewAmbiguityProfile() *AmbiguityProfile {
	return &AmbiguityProfile{
		entries:       make(map[AmbiguityKey]*AmbiguityStat),
		reduceEntries: make(map[AmbiguityKey]*AmbiguityStat),
		chainEntries:  make(map[AmbiguityKey]*AmbiguityStat),
		mergeEntries:  make(map[uint32]*AmbiguityStat),
	}
}

// Observer returns a read-only ccore.AmbiguityObserver wired into p, or nil
// when p is nil.
func (p *AmbiguityProfile) Observer() *ccore.AmbiguityObserver {
	if p == nil {
		return nil
	}
	return &ccore.AmbiguityObserver{
		OnAction: func(state uint16, lookahead ccore.Symbol, actions []ccore.Action, versions int) {
			p.Record(uint32(state), uint16(lookahead), actions, versions)
		},
		OnCondense: func(before bool, states []uint16) {
			if before {
				p.RecordMergeStatesBefore(states)
			} else {
				p.RecordMergeStatesAfter(states)
			}
		},
	}
}

// Reset clears all accumulated ambiguity counters.
func (p *AmbiguityProfile) Reset() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	clear(p.entries)
	clear(p.reduceEntries)
	clear(p.chainEntries)
	clear(p.mergeEntries)
}

// SnapshotTop returns the highest-impact ambiguity buckets ordered by action
// time, stack pressure, then hit count.
func (p *AmbiguityProfile) SnapshotTop(limit int) []AmbiguityStat {
	if p == nil || limit == 0 {
		return nil
	}
	p.mu.Lock()
	out := make([]AmbiguityStat, 0, len(p.entries))
	for _, stat := range p.entries {
		copied := *stat
		if len(stat.Actions) > 0 {
			copied.Actions = append([]ccore.Action(nil), stat.Actions...)
		}
		out = append(out, copied)
	}
	p.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].ActionNanos != out[j].ActionNanos && (out[i].ActionNanos != 0 || out[j].ActionNanos != 0) {
			return out[i].ActionNanos > out[j].ActionNanos
		}
		if out[i].StackInTotal != out[j].StackInTotal {
			return out[i].StackInTotal > out[j].StackInTotal
		}
		if out[i].Hits != out[j].Hits {
			return out[i].Hits > out[j].Hits
		}
		if out[i].StackInMax != out[j].StackInMax {
			return out[i].StackInMax > out[j].StackInMax
		}
		if out[i].State != out[j].State {
			return out[i].State < out[j].State
		}
		return out[i].Lookahead < out[j].Lookahead
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// SnapshotTopReduceChains returns the parser states/lookaheads that spent the
// most time in deterministic reduce-chain fusion.
func (p *AmbiguityProfile) SnapshotTopReduceChains(limit int) []AmbiguityStat {
	if p == nil || limit == 0 {
		return nil
	}
	p.mu.Lock()
	out := make([]AmbiguityStat, 0, len(p.reduceEntries))
	for _, stat := range p.reduceEntries {
		copied := *stat
		if len(stat.Actions) > 0 {
			copied.Actions = append([]ccore.Action(nil), stat.Actions...)
		}
		out = append(out, copied)
	}
	p.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].ReduceChainNanos != out[j].ReduceChainNanos && (out[i].ReduceChainNanos != 0 || out[j].ReduceChainNanos != 0) {
			return out[i].ReduceChainNanos > out[j].ReduceChainNanos
		}
		if out[i].ReduceChainSteps != out[j].ReduceChainSteps {
			return out[i].ReduceChainSteps > out[j].ReduceChainSteps
		}
		if out[i].ReduceChainHits != out[j].ReduceChainHits {
			return out[i].ReduceChainHits > out[j].ReduceChainHits
		}
		if out[i].ReduceChainMaxLen != out[j].ReduceChainMaxLen {
			return out[i].ReduceChainMaxLen > out[j].ReduceChainMaxLen
		}
		if out[i].State != out[j].State {
			return out[i].State < out[j].State
		}
		return out[i].Lookahead < out[j].Lookahead
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// SnapshotTopReduceChainRuns returns the starting states/lookaheads that begin
// the most expensive deterministic reduce chains.
func (p *AmbiguityProfile) SnapshotTopReduceChainRuns(limit int) []AmbiguityStat {
	if p == nil || limit == 0 {
		return nil
	}
	p.mu.Lock()
	out := make([]AmbiguityStat, 0, len(p.chainEntries))
	for _, stat := range p.chainEntries {
		out = append(out, *stat)
	}
	p.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].ReduceChainNanos != out[j].ReduceChainNanos && (out[i].ReduceChainNanos != 0 || out[j].ReduceChainNanos != 0) {
			return out[i].ReduceChainNanos > out[j].ReduceChainNanos
		}
		if out[i].ReduceChainSteps != out[j].ReduceChainSteps {
			return out[i].ReduceChainSteps > out[j].ReduceChainSteps
		}
		if out[i].ReduceChainRuns != out[j].ReduceChainRuns {
			return out[i].ReduceChainRuns > out[j].ReduceChainRuns
		}
		if out[i].ReduceChainMaxLen != out[j].ReduceChainMaxLen {
			return out[i].ReduceChainMaxLen > out[j].ReduceChainMaxLen
		}
		if out[i].State != out[j].State {
			return out[i].State < out[j].State
		}
		return out[i].Lookahead < out[j].Lookahead
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// SnapshotReduceChainTotals returns aggregate deterministic reduce-chain run
// counters across all profiled start states/lookaheads.
func (p *AmbiguityProfile) SnapshotReduceChainTotals() AmbiguityStat {
	if p == nil {
		return AmbiguityStat{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out AmbiguityStat
	for _, stat := range p.chainEntries {
		out.ReduceChainRuns += stat.ReduceChainRuns
		out.ReduceChainSteps += stat.ReduceChainSteps
		out.ReduceChainClassHits += stat.ReduceChainClassHits
		out.ReduceChainNanos += stat.ReduceChainNanos
		if stat.ReduceChainMaxLen > out.ReduceChainMaxLen {
			out.ReduceChainMaxLen = stat.ReduceChainMaxLen
		}
		out.ReduceChainStopNoAction += stat.ReduceChainStopNoAction
		out.ReduceChainStopMulti += stat.ReduceChainStopMulti
		out.ReduceChainStopShift += stat.ReduceChainStopShift
		out.ReduceChainStopAccept += stat.ReduceChainStopAccept
		out.ReduceChainStopDead += stat.ReduceChainStopDead
		out.ReduceChainStopCycle += stat.ReduceChainStopCycle
		out.ReduceChainStopLimit += stat.ReduceChainStopLimit
	}
	return out
}

// SnapshotTopMergeStates returns parser states that most often participate in
// multi-stack merge passes. These rows are keyed by state only, because merge
// happens before the next lookahead dispatch.
func (p *AmbiguityProfile) SnapshotTopMergeStates(limit int) []AmbiguityStat {
	if p == nil || limit == 0 {
		return nil
	}
	p.mu.Lock()
	out := make([]AmbiguityStat, 0, len(p.mergeEntries))
	for _, stat := range p.mergeEntries {
		out = append(out, *stat)
	}
	p.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].MergeStacksIn != out[j].MergeStacksIn {
			return out[i].MergeStacksIn > out[j].MergeStacksIn
		}
		if out[i].MergeCalls != out[j].MergeCalls {
			return out[i].MergeCalls > out[j].MergeCalls
		}
		if out[i].MergeStacksOut != out[j].MergeStacksOut {
			return out[i].MergeStacksOut > out[j].MergeStacksOut
		}
		return out[i].State < out[j].State
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Record logs an ambiguous or multi-stack parse action dispatch.
func (p *AmbiguityProfile) Record(state uint32, lookahead uint16, actions []ccore.Action, stackCount int) {
	if p == nil || (len(actions) <= 1 && stackCount <= 1) {
		return
	}
	var shifts, reduces int
	for _, action := range actions {
		switch action.Type {
		case ccore.ActionShift:
			shifts++
		case ccore.ActionReduce:
			reduces++
		}
	}
	key := AmbiguityKey{
		State:       state,
		Lookahead:   lookahead,
		ActionCount: saturatingUint8(len(actions)),
		ShiftCount:  saturatingUint8(shifts),
		ReduceCount: saturatingUint8(reduces),
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.entries == nil {
		p.entries = make(map[AmbiguityKey]*AmbiguityStat)
	}
	stat := p.entries[key]
	if stat == nil {
		stat = &AmbiguityStat{
			State:       state,
			Lookahead:   lookahead,
			ActionCount: key.ActionCount,
			ShiftCount:  key.ShiftCount,
			ReduceCount: key.ReduceCount,
			Actions:     append([]ccore.Action(nil), actions...),
		}
		p.entries[key] = stat
	}
	stat.Hits++
	if len(actions) > 1 {
		stat.Forks++
	}
	if stackCount > 1 {
		stat.MultiStackHits++
	}
	if stackCount > stat.StackInMax {
		stat.StackInMax = stackCount
	}
	if stackCount > 0 {
		stat.StackInTotal += uint64(stackCount)
	}
}

// RecordActionTiming accumulates action-dispatch nanoseconds for a bucket.
// The bucket is keyed by state, lookahead and the number of actions, shifts
// and reduces; each of those three counts saturates at 255. A call with
// nanos <= 0 is ignored and creates no bucket. When a call creates the bucket,
// it keeps a copy of that call's actions slice; later calls for the same bucket
// do not replace it.
func (p *AmbiguityProfile) RecordActionTiming(state uint32, lookahead uint16, actions []ccore.Action, kind ActionTimingKind, nanos int64) {
	if p == nil || nanos <= 0 {
		return
	}
	var shifts, reduces int
	for _, action := range actions {
		switch action.Type {
		case ccore.ActionShift:
			shifts++
		case ccore.ActionReduce:
			reduces++
		}
	}
	key := AmbiguityKey{
		State:       state,
		Lookahead:   lookahead,
		ActionCount: saturatingUint8(len(actions)),
		ShiftCount:  saturatingUint8(shifts),
		ReduceCount: saturatingUint8(reduces),
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.entries == nil {
		p.entries = make(map[AmbiguityKey]*AmbiguityStat)
	}
	stat := p.entries[key]
	if stat == nil {
		stat = &AmbiguityStat{
			State:       state,
			Lookahead:   lookahead,
			ActionCount: key.ActionCount,
			ShiftCount:  key.ShiftCount,
			ReduceCount: key.ReduceCount,
			Actions:     append([]ccore.Action(nil), actions...),
		}
		p.entries[key] = stat
	}
	if len(actions) == 1 && actions[0].Type == ccore.ActionReduce {
		stat.ReduceSymbol = uint16(actions[0].Symbol)
		stat.ChildCount = actions[0].ChildCount
		stat.ProductionID = actions[0].ProductionID
	}
	stat.ActionNanos += nanos
	switch kind {
	case ActionExtraShift:
		stat.ExtraShiftNanos += nanos
	case ActionNoAction:
		stat.NoActionNanos += nanos
	case ActionConflictChoice:
		stat.ConflictChoiceNanos += nanos
	case ActionConflictFork:
		stat.ConflictForkNanos += nanos
	case ActionSingleShift:
		stat.SingleShiftNanos += nanos
	case ActionSingleReduce:
		stat.SingleReduceNanos += nanos
	case ActionSingleAccept:
		stat.SingleAcceptNanos += nanos
	case ActionSingleRecover:
		stat.SingleRecoverNanos += nanos
	case ActionSingleOther:
		stat.SingleOtherNanos += nanos
	}
}

// RecordReduceChainStep records one deterministic reduce-chain step.
func (p *AmbiguityProfile) RecordReduceChainStep(state uint32, lookahead uint16, act ccore.Action, chainLen int, nanos int64) {
	if p == nil {
		return
	}
	key := AmbiguityKey{
		State:        state,
		Lookahead:    lookahead,
		ActionCount:  1,
		ReduceCount:  1,
		ReduceSymbol: uint16(act.Symbol),
		ChildCount:   act.ChildCount,
		ProductionID: act.ProductionID,
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reduceEntries == nil {
		p.reduceEntries = make(map[AmbiguityKey]*AmbiguityStat)
	}
	stat := p.reduceEntries[key]
	if stat == nil {
		stat = &AmbiguityStat{
			State:        state,
			Lookahead:    lookahead,
			ActionCount:  key.ActionCount,
			ReduceCount:  key.ReduceCount,
			ReduceSymbol: uint16(act.Symbol),
			ChildCount:   act.ChildCount,
			ProductionID: act.ProductionID,
			Actions:      []ccore.Action{act},
		}
		p.reduceEntries[key] = stat
	}
	stat.ReduceChainHits++
	stat.ReduceChainSteps++
	if nanos > 0 {
		stat.ReduceChainNanos += nanos
	}
	if chainLen > stat.ReduceChainMaxLen {
		stat.ReduceChainMaxLen = chainLen
	}
}

// RecordReduceChainRun records a completed deterministic reduce-chain run.
func (p *AmbiguityProfile) RecordReduceChainRun(state uint32, lookahead uint16, terminalState uint32, terminalClass uint8, steps, maxLen, classHits int, nanos int64, stop ReduceChainStopReason) {
	if p == nil {
		return
	}
	key := AmbiguityKey{
		State:                          state,
		Lookahead:                      lookahead,
		ActionCount:                    1,
		ReduceCount:                    1,
		ReduceChainTerminalState:       terminalState,
		ReduceChainTerminalActionClass: terminalClass,
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.chainEntries == nil {
		p.chainEntries = make(map[AmbiguityKey]*AmbiguityStat)
	}
	stat := p.chainEntries[key]
	if stat == nil {
		stat = &AmbiguityStat{
			State:                          state,
			Lookahead:                      lookahead,
			ActionCount:                    key.ActionCount,
			ReduceCount:                    key.ReduceCount,
			ReduceChainTerminalState:       terminalState,
			ReduceChainTerminalActionClass: terminalClass,
		}
		p.chainEntries[key] = stat
	}
	stat.ReduceChainRuns++
	stat.ReduceChainSteps += uint64(max(steps, 0))
	stat.ReduceChainClassHits += uint64(max(classHits, 0))
	if nanos > 0 {
		stat.ReduceChainNanos += nanos
	}
	if maxLen > stat.ReduceChainMaxLen {
		stat.ReduceChainMaxLen = maxLen
	}
	switch stop {
	case ReduceChainStopNoAction:
		stat.ReduceChainStopNoAction++
	case ReduceChainStopMulti:
		stat.ReduceChainStopMulti++
	case ReduceChainStopShift:
		stat.ReduceChainStopShift++
	case ReduceChainStopAccept:
		stat.ReduceChainStopAccept++
	case ReduceChainStopDead:
		stat.ReduceChainStopDead++
	case ReduceChainStopCycle:
		stat.ReduceChainStopCycle++
	case ReduceChainStopLimit:
		stat.ReduceChainStopLimit++
	}
}

// RecordMergeStatesBefore records pre-merge stack state counts from ccore.
func (p *AmbiguityProfile) RecordMergeStatesBefore(states []uint16) {
	if p == nil || len(states) <= 1 {
		return
	}
	counts := map[uint32]int{}
	for _, st := range states {
		counts[uint32(st)]++
	}
	p.RecordMergeStateCountsBefore(counts)
}

// RecordMergeStatesAfter records post-merge stack state counts from ccore.
func (p *AmbiguityProfile) RecordMergeStatesAfter(states []uint16) {
	if p == nil || len(states) == 0 {
		return
	}
	counts := map[uint32]int{}
	for _, st := range states {
		counts[uint32(st)]++
	}
	p.RecordMergeStateCountsAfter(counts)
}

// RecordMergeStateCountsBefore records pre-merge per-state stack counts.
func (p *AmbiguityProfile) RecordMergeStateCountsBefore(counts map[uint32]int) {
	if p == nil || len(counts) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mergeEntries == nil {
		p.mergeEntries = make(map[uint32]*AmbiguityStat)
	}
	for state, count := range counts {
		stat := p.mergeEntries[state]
		if stat == nil {
			stat = &AmbiguityStat{State: state}
			p.mergeEntries[state] = stat
		}
		stat.MergeCalls++
		stat.MergeStacksIn += uint64(count)
		if count > stat.MergeStacksInMax {
			stat.MergeStacksInMax = count
		}
	}
}

// RecordMergeStateCountsAfter records post-merge per-state stack counts.
func (p *AmbiguityProfile) RecordMergeStateCountsAfter(counts map[uint32]int) {
	if p == nil || len(counts) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mergeEntries == nil {
		p.mergeEntries = make(map[uint32]*AmbiguityStat)
	}
	for state, count := range counts {
		stat := p.mergeEntries[state]
		if stat == nil {
			stat = &AmbiguityStat{State: state}
			p.mergeEntries[state] = stat
		}
		stat.MergeStacksOut += uint64(count)
		if count > stat.MergeStacksOutMax {
			stat.MergeStacksOutMax = count
		}
	}
}

func saturatingUint8(n int) uint8 {
	if n <= 0 {
		return 0
	}
	if n > 255 {
		return 255
	}
	return uint8(n)
}
