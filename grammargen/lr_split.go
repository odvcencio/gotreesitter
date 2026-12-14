package grammargen

import (
	"fmt"
	"sort"
	"strings"
)

func (ctx *lrContext) splitKernelLookaheadsForTransition(predState, transSym int, inherited bitset) bitset {
	if !inherited.empty() {
		return inherited.clone()
	}
	if ctx == nil || transSym < ctx.tokenCount || len(ctx.lalrFollowByTransition) == 0 {
		return inherited.clone()
	}
	if follow, ok := ctx.lalrFollowByTransition[[2]int{predState, transSym}]; ok && !follow.empty() {
		return follow.clone()
	}
	return inherited.clone()
}

// perPredecessorReduceLookaheads returns a map from prodIdx of reduce items in
// state `reduceState` to a bitset of lookaheads contributed by lookbacks whose
// trace passed through `predState` as the immediate predecessor of `reduceState`.
//
// Used by the LR(1) splitter to recover per-predecessor reduce lookaheads from
// the retained DeRemer/Pennello data without rerunning the full digraph.
// Returns nil if lookback data is not available.
func (ctx *lrContext) perPredecessorReduceLookaheads(reduceState, predState int) map[int]bitset {
	if ctx == nil || len(ctx.lalrLookbacks) == 0 || len(ctx.lalrFollowSets) == 0 {
		return nil
	}
	ng := ctx.ng
	result := make(map[int]bitset)
	for _, lb := range ctx.lalrLookbacks {
		if int(lb.stateIdx) != reduceState {
			continue
		}
		if int(lb.lastPredState) != predState {
			continue
		}
		// Look up prodIdx via the stored coreIdx — the materialized item set
		// preserves the LR(0) core ordering, so the same index applies.
		if int(lb.stateIdx) >= len(ctx.itemSets) {
			continue
		}
		set := &ctx.itemSets[lb.stateIdx]
		if int(lb.coreIdx) >= len(set.cores) {
			continue
		}
		ce := &set.cores[lb.coreIdx]
		prod := &ng.Productions[int(ce.prodIdx)]
		if int(ce.dot) < len(prod.RHS) {
			continue
		}
		prodIdx := int(ce.prodIdx)
		if existing, ok := result[prodIdx]; ok {
			existing.unionWith(&ctx.lalrFollowSets[lb.ntIdx])
			result[prodIdx] = existing
		} else {
			result[prodIdx] = ctx.cloneLookaheadBitset(&ctx.lalrFollowSets[lb.ntIdx])
		}
	}
	return result
}

func splitActionSignature(actions []lrAction) string {
	if len(actions) == 0 {
		return ""
	}
	var b strings.Builder
	for i, act := range actions {
		if i > 0 {
			b.WriteByte('|')
		}
		fmt.Fprintf(&b, "%d/%d/%d/%d/%d/%t/%t/", act.kind, act.state, act.prodIdx, act.prec, act.assoc, act.isExtra, act.repeat)
		for _, lhs := range act.lhsSyms {
			fmt.Fprintf(&b, "%d,", lhs)
		}
	}
	return b.String()
}

// localLR1Rebuild splits nominated LALR states into canonical LR(1) states
// by rebuilding a bounded neighborhood around each split candidate.
//
// Algorithm:
//  1. For each candidate state S, find all predecessor states (states with
//     transitions into S) using ctx.transitions.
//  2. For each predecessor P, extract the kernel items that would form S
//     from P's perspective alone, then compute LR(1) closure to get the
//     exact action table for this split.
//  3. If the resulting states have different action tables (the conflict
//     disappears when lookaheads are separated), create new states and
//     rewrite transitions.
//  4. Cap the total new states at maxNewStates to prevent explosion.
//
// Returns the number of states that were successfully split.
func localLR1Rebuild(
	tables *LRTables,
	ng *NormalizedGrammar,
	ctx *lrContext,
	candidates []splitCandidate,
	maxNewStates int,
) (int, error) {
	n, _, err := localLR1RebuildDetailed(tables, ng, ctx, candidates, maxNewStates)
	return n, err
}

// localLR1RebuildDetailed is localLR1Rebuild plus the list of candidates
// that were successfully split and kept (not rolled back inside the
// rebuild), so callers can tell which candidate reasons actually rebuilt.
// The error result is always nil: every path in this function either
// commits a split, skips the candidate, or rolls it back in place, and
// returns a nil error. Callers therefore cannot observe a failure here;
// the kept/skipped outcome is reported only through the counts and the
// succeeded list.
func localLR1RebuildDetailed(
	tables *LRTables,
	ng *NormalizedGrammar,
	ctx *lrContext,
	candidates []splitCandidate,
	maxNewStates int,
) (int, []splitCandidate, error) {
	if len(candidates) == 0 {
		return 0, nil, nil
	}

	tokenCount := ng.TokenCount()
	totalSplit := 0
	// States at or above this index are created by this pass. They are
	// absent from ctx.transitions (which this pass never updates), so the
	// predecessor list built from ctx.transitions below cannot see them.
	passStartStateCount := tables.StateCount
	var succeeded []splitCandidate

	for _, cand := range candidates {
		if totalSplit >= maxNewStates {
			break
		}

		stateIdx := cand.stateIdx
		if stateIdx >= passStartStateCount {
			// The candidate itself was created earlier in this pass; it
			// has no ctx.transitions/itemSets entry to split from.
			continue
		}
		if stateIdx >= len(ctx.itemSets) {
			continue
		}

		// Skip a candidate that a state created earlier in this pass
		// shifts or gotos into. Such a predecessor is not in
		// ctx.transitions, so it would not be listed below: splitting
		// this candidate would overwrite its row with the first
		// partition and rewrite only the listed predecessors, stranding
		// the created predecessor on the wrong partition and losing its
		// lookaheads for this successor. (Created states copy their
		// shift targets and gotos from the state they were split from.)
		hasCreatedPredecessor := false
		for created := passStartStateCount; created < tables.StateCount && !hasCreatedPredecessor; created++ {
			for _, acts := range tables.ActionTable[created] {
				for _, act := range acts {
					if act.kind == lrShift && act.state == stateIdx {
						hasCreatedPredecessor = true
						break
					}
				}
				if hasCreatedPredecessor {
					break
				}
			}
			if hasCreatedPredecessor {
				break
			}
			for _, target := range tables.GotoTable[created] {
				if target == stateIdx {
					hasCreatedPredecessor = true
					break
				}
			}
		}
		if hasCreatedPredecessor {
			continue
		}

		// Reverse order of the case above: a successor of this
		// candidate was split earlier in this pass, so this
		// candidate's own row was rewritten to shift or goto into
		// a created state. Splitting this candidate would rebuild
		// its row from ctx.transitions, which still names the
		// original successor, dropping that rewrite and stranding
		// the created successor on a partition without this
		// candidate's lookaheads. Skip it, leaving its rewritten
		// row intact.
		hasCreatedSuccessor := false
		for _, acts := range tables.ActionTable[stateIdx] {
			for _, act := range acts {
				if act.kind == lrShift && act.state >= passStartStateCount {
					hasCreatedSuccessor = true
					break
				}
			}
			if hasCreatedSuccessor {
				break
			}
		}
		if !hasCreatedSuccessor {
			for _, target := range tables.GotoTable[stateIdx] {
				if target >= passStartStateCount {
					hasCreatedSuccessor = true
					break
				}
			}
		}
		if hasCreatedSuccessor {
			continue
		}

		// Find all predecessor states with transitions into this state.
		trans := ctx.transitions
		type predInfo struct {
			predState int
			transSym  int
		}
		var preds []predInfo
		// Collect predecessors in deterministic order. Map iteration order
		// in Go is non-deterministic, so without sorting, the set of
		// predecessors varies across runs.
		for srcState, syms := range trans {
			for _, edge := range syms {
				if int(edge.target) == stateIdx {
					preds = append(preds, predInfo{srcState, int(edge.sym)})
				}
			}
		}
		// Sort by (srcState, sym) ascending for determinism.
		sort.Slice(preds, func(i, j int) bool {
			if preds[i].predState != preds[j].predState {
				return preds[i].predState < preds[j].predState
			}
			return preds[i].transSym < preds[j].transSym
		})

		if len(preds) < 2 {
			continue
		}

		// Skip a candidate that is its own predecessor (a self-loop).
		// Its row is overwritten with the first partition before the
		// predecessor rewrites run, and every partition copies the
		// self-loop shift back into this index, so states reached by
		// repeating the loop symbol land on the first partition and
		// lose the other predecessors' lookaheads.
		selfLoop := false
		for _, p := range preds {
			if p.predState == stateIdx {
				selfLoop = true
				break
			}
		}
		if selfLoop {
			continue
		}

		// Cap predecessors per candidate to avoid state explosion.
		// With N predecessors we create N-1 new states; for states with
		// hundreds of predecessors this would bloat the table pointlessly.
		// Skip such candidates entirely instead of truncating: the first
		// partition overwrites this state below, so truncated predecessors
		// would keep pointing at it and lose their lookaheads.
		const maxPredsPerCandidate = 10
		if len(preds) > maxPredsPerCandidate {
			// Reject the whole candidate rather than splitting only some
			// predecessors: uncovered predecessors would keep targeting the
			// rewritten first-partition row and lose valid reductions.
			continue
		}

		// predTransitionPointsToCandidate reports whether the predecessor's
		// current terminal shift or nonterminal goto still points to the
		// candidate state, accounting for rewrites by earlier candidates.
		predTransitionPointsToCandidate := func(pred predInfo) bool {
			if pred.transSym < tokenCount {
				for _, act := range tables.ActionTable[pred.predState][pred.transSym] {
					if act.kind == lrShift && act.state == stateIdx {
						return true
					}
				}
				return false
			}
			return tables.GotoTable[pred.predState][pred.transSym] == stateIdx
		}

		// For each predecessor, extract the kernel items that would form
		// this state from that predecessor's perspective alone.
		type predPartition struct {
			pred             predInfo
			kernel           []coreEntry
			actions          map[int][]lrAction // lookahead → actions
			resolvedConflict []lrAction
			conflictSig      string
		}

		var partitions []predPartition
		incompleteCandidate := false
		seenPreds := make(map[predInfo]bool, len(preds))

		for _, pred := range preds {
			if seenPreds[pred] {
				incompleteCandidate = true
				break
			}
			seenPreds[pred] = true
			if pred.predState < 0 || pred.predState >= len(ctx.itemSets) {
				incompleteCandidate = true
				break
			}
			if !predTransitionPointsToCandidate(pred) {
				incompleteCandidate = true
				break
			}
			predItemSet := &ctx.itemSets[pred.predState]

			// Find items in predecessor where dot is before the transition symbol.
			var kernel []coreEntry
			for _, ce := range predItemSet.cores {
				prod := &ng.Productions[int(ce.prodIdx)]
				if int(ce.dot) < len(prod.RHS) && prod.RHS[ce.dot] == pred.transSym {
					// Advance dot past the transition symbol.
					lookaheads := ctx.splitKernelLookaheadsForTransition(pred.predState, pred.transSym, ce.lookaheads)
					kernel = append(kernel, coreEntry{
						prodIdx:    ce.prodIdx,
						dot:        ce.dot + 1,
						lookaheads: lookaheads,
					})
				}
			}

			if len(kernel) == 0 {
				incompleteCandidate = true
				break
			}

			// Close the kernel with full LR(1) closure.
			closedSet := ctx.closureToSet(kernel)

			// Recover per-predecessor reduce-item lookaheads from retained
			// DeRemer/Pennello lookback data. The LR(1) closure of a kernel
			// derived from LALR-merged item lookaheads can still produce the
			// merged superset on reduce items. perPredLA gives us the subset
			// contributed by lookbacks whose trace passed through this
			// predecessor — closer to the LR(1) truth.
			perPredLA := ctx.perPredecessorReduceLookaheads(stateIdx, pred.predState)

			// Build action table from the closed set.
			actions := make(map[int][]lrAction)
			for _, ce := range closedSet.cores {
				prod := &ng.Productions[int(ce.prodIdx)]
				if int(ce.dot) >= len(prod.RHS) {
					// Reduce item.
					if int(ce.prodIdx) == ng.AugmentProdID {
						actions[0] = append(actions[0], lrAction{kind: lrAccept})
					} else {
						// Prefer per-predecessor lookback-derived lookaheads
						// when available; fall back to LR(1) closure result.
						reduceLA := ce.lookaheads
						if perPredLA != nil {
							if filtered, ok := perPredLA[int(ce.prodIdx)]; ok {
								reduceLA = filtered
							}
						}
						reduceLA.forEach(func(la int) {
							actions[la] = append(actions[la], lrAction{
								kind:    lrReduce,
								prodIdx: int(ce.prodIdx),
								lhsSym:  prod.LHS,
								isExtra: prod.IsExtra,
							})
						})
					}
				} else {
					// Shift item — look up target from original transitions.
					nextSym := prod.RHS[ce.dot]
					if nextSym < tokenCount {
						if target, ok := ctx.transitionTarget(stateIdx, nextSym); ok {
							actions[nextSym] = append(actions[nextSym], lrAction{
								kind:        lrShift,
								state:       target,
								prec:        prod.Prec,
								hasPrec:     prod.HasExplicitPrec,
								precIsNamed: prod.PrecIsNamed,
								assoc:       prod.Assoc,
								lhsSym:      prod.LHS,
								isExtra:     prod.IsExtra,
							})
						}
					}
				}
			}

			partitions = append(partitions, predPartition{
				pred:    pred,
				kernel:  kernel,
				actions: actions,
			})
		}

		// A predecessor that produced no partition (no kernel item) would
		// likewise keep pointing at this state and lose its lookaheads
		// when the first partition overwrites it, so skip the candidate
		// before mutating any table unless every predecessor has one.
		if incompleteCandidate || len(partitions) != len(preds) {
			continue
		}

		requiredNewStates := len(partitions) - 1
		if totalSplit+requiredNewStates > maxNewStates {
			continue
		}

		conflictSym := cand.lookaheadSym
		origSig := splitActionSignature(tables.ActionTable[stateIdx][conflictSym])
		distinctResolved := make(map[string]struct{})
		allMatchOrig := true
		canHelp := true
		for i := range partitions {
			resolved, err := resolveActionConflict(conflictSym, partitions[i].actions[conflictSym], ng)
			if err != nil {
				canHelp = false
				break
			}
			partitions[i].resolvedConflict = resolved
			partitions[i].conflictSig = splitActionSignature(resolved)
			distinctResolved[partitions[i].conflictSig] = struct{}{}
			if partitions[i].conflictSig != origSig {
				allMatchOrig = false
			}
		}
		if !canHelp {
			continue
		}
		if len(distinctResolved) < 2 || allMatchOrig {
			continue
		}

		// Re-validate every non-first partition's incoming transition
		// against the live tables immediately before committing, so a
		// prior candidate's rewrites cannot leave a dangling partition.
		rewritable := true
		for i := 1; i < len(partitions); i++ {
			if !predTransitionPointsToCandidate(partitions[i].pred) {
				rewritable = false
				break
			}
		}
		if !rewritable {
			continue
		}

		// Snapshot original state for rollback.
		origActions := tables.ActionTable[stateIdx]
		origGoto := tables.GotoTable[stateIdx]
		origStateCount := tables.StateCount

		// Create new states. First partition keeps the original state index.
		// Subsequent partitions get new state indices.
		// Overwrite original state's actions with first partition's.
		tables.ActionTable[stateIdx] = make(map[int][]lrAction)
		for sym, acts := range partitions[0].actions {
			tables.ActionTable[stateIdx][sym] = acts
		}

		splitStates := []int{stateIdx} // track all states for rollback
		var rewrites []struct {
			predState int
			transSym  int
			oldTarget int
			newTarget int
		}

		for i := 1; i < len(partitions); i++ {
			p := partitions[i]
			newStateIdx := tables.StateCount
			tables.StateCount++

			splitStates = append(splitStates, newStateIdx)

			// Set up action table for new state.
			tables.ActionTable[newStateIdx] = make(map[int][]lrAction)
			for sym, acts := range p.actions {
				tables.ActionTable[newStateIdx][sym] = acts
			}

			// Copy goto table from original state.
			tables.GotoTable[newStateIdx] = make(map[int]int)
			for sym, target := range origGoto {
				tables.GotoTable[newStateIdx][sym] = target
			}

			// Rewrite predecessor's transition to point to new state.
			if p.pred.transSym < tokenCount {
				predActs := tables.ActionTable[p.pred.predState][p.pred.transSym]
				for j := range predActs {
					if predActs[j].kind == lrShift && predActs[j].state == stateIdx {
						rewrites = append(rewrites, struct {
							predState int
							transSym  int
							oldTarget int
							newTarget int
						}{p.pred.predState, p.pred.transSym, stateIdx, newStateIdx})
						predActs[j].state = newStateIdx
						break
					}
				}
			} else {
				if tables.GotoTable[p.pred.predState] != nil &&
					tables.GotoTable[p.pred.predState][p.pred.transSym] == stateIdx {
					rewrites = append(rewrites, struct {
						predState int
						transSym  int
						oldTarget int
						newTarget int
					}{p.pred.predState, p.pred.transSym, stateIdx, newStateIdx})
					tables.GotoTable[p.pred.predState][p.pred.transSym] = newStateIdx
				}
			}
		}

		// Verify the split didn't introduce more unresolvable (GLR) conflicts
		// than we had before. We must try conflict resolution, not just count
		// raw multi-action entries, because some multi-action entries resolve
		// via precedence/associativity and don't become GLR entries.
		countGLR := func(actionTable map[int][]lrAction) int {
			glr := 0
			for sym, acts := range actionTable {
				if len(acts) > 1 {
					resolved, err := resolveActionConflict(sym, acts, ng)
					if err == nil && len(resolved) > 1 {
						glr++
					}
				}
			}
			return glr
		}

		newTotalConflicts := 0
		for _, si := range splitStates {
			newTotalConflicts += countGLR(tables.ActionTable[si])
		}
		origTotalConflicts := countGLR(origActions)

		if newTotalConflicts > origTotalConflicts {
			// Rollback: splitting made things worse.
			tables.ActionTable[stateIdx] = origActions
			tables.GotoTable[stateIdx] = origGoto
			for _, si := range splitStates[1:] {
				delete(tables.ActionTable, si)
				delete(tables.GotoTable, si)
			}
			for _, rw := range rewrites {
				if rw.transSym < tokenCount {
					predActs := tables.ActionTable[rw.predState][rw.transSym]
					for j := range predActs {
						if predActs[j].kind == lrShift && predActs[j].state == rw.newTarget {
							predActs[j].state = rw.oldTarget
							break
						}
					}
				} else if tables.GotoTable[rw.predState] != nil {
					tables.GotoTable[rw.predState][rw.transSym] = rw.oldTarget
				}
			}
			tables.StateCount = origStateCount
			continue
		}

		totalSplit += len(splitStates) - 1
		succeeded = append(succeeded, cand)
	}

	return totalSplit, succeeded, nil
}

// splitReport describes the result of a local LR(1) rebuild pass.
type splitReport struct {
	CandidatesFound int
	StatesSplit     int
	NewStatesAdded  int
	ConflictsBefore int
	ConflictsAfter  int
	GLRBefore       int
	GLRAfter        int
	Error           error
}

// String returns the counts of the report on one line, as key=value fields,
// with before→after pairs for conflicts and GLR entries. It appends the error
// when Error is set.
func (r *splitReport) String() string {
	s := fmt.Sprintf("candidates=%d split=%d new_states=%d conflicts=%d→%d glr=%d→%d",
		r.CandidatesFound, r.StatesSplit, r.NewStatesAdded,
		r.ConflictsBefore, r.ConflictsAfter, r.GLRBefore, r.GLRAfter)
	if r.Error != nil {
		s += fmt.Sprintf(" error=%v", r.Error)
	}
	return s
}

// splitImprovementKeepsSplit reports whether a split attempt earns keeping
// the rebuilt tables. Both GLR counts use the same resolved-row metric:
// the count of conflicts still held as GLR after deterministic resolution.
// A split that rebuilt nothing, or that only appeared to improve the raw
// total because the first resolver pass consumed deterministic rows, does
// not keep. The external-token exception applies only when a candidate
// carrying that reason was itself successfully rebuilt.
func splitImprovementKeepsSplit(splitCount, glrBefore, glrAfter int, extTokenSplitSucceeded bool) bool {
	if splitCount <= 0 {
		return false
	}
	return glrAfter < glrBefore || extTokenSplitSucceeded
}

type conflictDiagKey struct {
	state int
	sym   int
}

// conflictRowSignatures snapshots the signature of every state row that
// carries a diagnostic, for comparing rows before and after a split.
func conflictRowSignatures(tables *LRTables, diags []ConflictDiag) map[int]string {
	if tables == nil {
		return nil
	}
	out := make(map[int]string)
	for _, d := range diags {
		if _, ok := out[d.State]; ok {
			continue
		}
		out[d.State] = splitRowSignature(tables.ActionTable[d.State])
	}
	return out
}

func splitRowSignature(row map[int][]lrAction) string {
	if len(row) == 0 {
		return ""
	}
	syms := make([]int, 0, len(row))
	for sym := range row {
		syms = append(syms, sym)
	}
	sort.Ints(syms)
	var b strings.Builder
	for _, sym := range syms {
		fmt.Fprintf(&b, "%d=%s;", sym, splitActionSignature(row[sym]))
	}
	return b.String()
}

// mergeSplitDiagnostics merges post-split diagnostics with pre-split
// deterministic diagnostics whose row is unchanged by the split. The
// second resolver pass never re-diagnoses rows the first pass already
// resolved to a single action, so without this preservation those
// unchanged deterministic conflicts would silently vanish from the report
// whenever a split is kept.
func mergeSplitDiagnostics(before, after []ConflictDiag, beforeRowSigs map[int]string, tables *LRTables) []ConflictDiag {
	afterByKey := make(map[conflictDiagKey]ConflictDiag, len(after))
	for _, d := range after {
		afterByKey[conflictDiagKey{d.State, d.LookaheadSym}] = d
	}
	beforeKeys := make(map[conflictDiagKey]bool, len(before))
	for _, d := range before {
		beforeKeys[conflictDiagKey{d.State, d.LookaheadSym}] = true
	}
	result := make([]ConflictDiag, 0, len(before)+len(after))
	for _, d := range before {
		key := conflictDiagKey{d.State, d.LookaheadSym}
		if ad, ok := afterByKey[key]; ok {
			result = append(result, ad)
			continue
		}
		if d.Resolution == "GLR (multiple actions kept)" {
			continue
		}
		if tables != nil && splitRowSignature(tables.ActionTable[d.State]) == beforeRowSigs[d.State] {
			result = append(result, d)
		}
	}
	for _, d := range after {
		if !beforeKeys[conflictDiagKey{d.State, d.LookaheadSym}] {
			result = append(result, d)
		}
	}
	return result
}
