//go:build cgo && treesitter_c_parity

package cgoharness

// Graduation work inventory (item 6): every required fixture contributes a
// fresh row and an edited row, measured on the same pinned edit. A missing
// fixture, edit or row can never be counted as successful evidence.

import (
	"fmt"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind/bindtest"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

type gradWorkFixture struct {
	ID        string
	Digest    string
	Src       []byte
	EditID    string
	Edit      *gotreesitter.InputEdit
	EditedSrc []byte
}

type gradWorkRow struct {
	FixtureID string
	Phase     string // "fresh" or "edit"
	Row       gradCounterRow
}

// gradBuildWorkInventory validates fixture identities and resolves the pinned
// edit for each input. Duplicate identities and missing edits are problems.
func gradBuildWorkInventory(inputs []ccoreInput, resolve func(ccoreInput) (string, *gotreesitter.InputEdit)) ([]gradWorkFixture, string) {
	seen := map[string]bool{}
	var fixtures []gradWorkFixture
	for _, in := range inputs {
		if in.ID == "" {
			return nil, "fixture with empty ID has no identity"
		}
		if seen[in.ID] {
			return nil, fmt.Sprintf("fixture %s duplicate fixture identity", in.ID)
		}
		seen[in.ID] = true
		editID, edit := resolve(in)
		if edit == nil {
			return nil, fmt.Sprintf("fixture %s missing pinned edit", in.ID)
		}
		fixtures = append(fixtures, gradWorkFixture{
			ID: in.ID, Digest: gradSHA(in.Src), Src: append([]byte(nil), in.Src...),
			EditID: editID, Edit: edit,
		})
	}
	return fixtures, ""
}

// gradWorkInventory builds the item 6 inventory from the gate inputs: the
// committed sample, EOF cases and any parity corpus files, each with the
// deterministic first-session edit of gradChain.
func gradWorkInventory(t *testing.T, c *gradCtx) ([]gradWorkFixture, string) {
	t.Helper()
	inputs := gradInputs(t, c.name)
	edited := map[string][]byte{}
	resolve := func(in ccoreInput) (string, *gotreesitter.InputEdit) {
		chain := gradChain(in.Src)
		if len(chain) < 2 || chain[1].edit == nil {
			return "", nil
		}
		edited[in.ID] = chain[1].src
		return chain[1].id, chain[1].edit
	}
	fixtures, problem := gradBuildWorkInventory(inputs, resolve)
	if problem != "" {
		return nil, problem
	}
	for i := range fixtures {
		fixtures[i].EditedSrc = edited[fixtures[i].ID]
	}
	return fixtures, ""
}

// gradWorkRowsVerdict requires exactly one validated fresh and edit row per
// fixture. Failures identify the fixture and phase; an n/a row prevents a
// pass without masking a failure.
func gradWorkRowsVerdict(fixtures []gradWorkFixture, rows []gradWorkRow) (status, first string, completed int) {
	ids := map[string]bool{}
	for _, fx := range fixtures {
		if ids[fx.ID] {
			return "fail", fmt.Sprintf("fixture %s duplicate fixture identity", fx.ID), completed
		}
		ids[fx.ID] = true
	}
	byKey := map[string]gradWorkRow{}
	for _, r := range rows {
		if !ids[r.FixtureID] {
			return "fail", fmt.Sprintf("fixture %s phase %s row for unknown fixture", r.FixtureID, r.Phase), completed
		}
		key := r.FixtureID + "|" + r.Phase
		if _, dup := byKey[key]; dup {
			return "fail", fmt.Sprintf("fixture %s phase %s duplicate row", r.FixtureID, r.Phase), completed
		}
		byKey[key] = r
	}
	naFirst := ""
	for _, fx := range fixtures {
		for _, phase := range []string{"fresh", "edit"} {
			r, ok := byKey[fx.ID+"|"+phase]
			if !ok {
				return "fail", fmt.Sprintf("fixture %s phase %s missing row", fx.ID, phase), completed
			}
			completed++
			st, detail := gradCountersVerdict(r.Row)
			switch st {
			case "fail":
				return "fail", fmt.Sprintf("fixture %s phase %s: %s", fx.ID, phase, detail), completed
			case "na":
				if naFirst == "" {
					naFirst = fmt.Sprintf("fixture %s phase %s: %s", fx.ID, phase, detail)
				}
			}
		}
	}
	if naFirst != "" {
		return "na", naFirst, completed
	}
	return "pass", "", completed
}

// gradMeasureWorkFixture measures one fixture: fresh then edited C and core
// rows on the same pinned edit, releasing every resource before returning.
// A non-empty status is a "na:..." or "fail:..." outcome for the caller.
func gradMeasureWorkFixture(t *testing.T, c *gradCtx, fx gradWorkFixture) ([]gradWorkRow, string, string) {
	t.Helper()
	src := fx.Src
	stSrc := fx.EditedSrc
	if stSrc == nil {
		chain := gradChain(src)
		if len(chain) < 2 {
			return nil, "", fmt.Sprintf("na:fixture %s has no pinned edit", fx.ID)
		}
		stSrc = chain[1].src
	}
	st := fx.Edit
	if st == nil {
		return nil, "", fmt.Sprintf("na:fixture %s has no pinned edit", fx.ID)
	}
	countersOn := sitter.SubtreeCountersEnabled()
	var clog []string
	cp := gradCParser(t, c, &clog)
	defer cp.Close()
	sitter.SubtreeCountersReset()
	ct := cp.Parse(src, nil)
	cFresh := sitter.SubtreeCountersRead()
	fullLex, fullWidth := gradCount(clog, "lexed_lookahead"), gradCMaxWidth(clog)
	clog = nil
	ct.Edit(gradSitterEdit(*st))
	sitter.SubtreeCountersReset()
	cn := cp.Parse(stSrc, ct)
	cEdit := sitter.SubtreeCountersRead()
	editLex, editWidth := gradCount(clog, "lexed_lookahead"), gradCMaxWidth(clog)
	ct.Close()
	defer cn.Close()

	rp := gradRoute(c.lang)
	rt, err := rp.Parse(src)
	if err != nil || rt == nil {
		t.Fatalf("item 6 fixture=%s route parse error=%v", fx.ID, err)
	}
	rt.Edit(*st)
	_, _, v0 := bind.ViewCounters()
	_, _, route0 := bind.RouteCounters()
	rn, rprof, err := rp.ParseIncrementalProfiled(stSrc, rt)
	_, _, route1 := bind.RouteCounters()
	_, _, v1 := bind.ViewCounters()
	if err != nil || rn == nil {
		t.Fatalf("item 6 fixture=%s route edit error=%v", fx.ID, err)
	}
	if rt != rn {
		rt.Release()
	}
	defer rn.Release()
	shortcutDelta := v1["shortcut_reparses"] - v0["shortcut_reparses"]
	editShortcut := shortcutDelta == 1
	runtime := rn.ParseRuntime()

	lp := gradDefault(c.lang)
	lt, err := lp.Parse(src)
	if err != nil || lt == nil {
		t.Fatalf("item 6 fixture=%s default parse error=%v", fx.ID, err)
	}
	lr := lt.ParseRuntime()
	lFull := [3]uint64{lr.TokensConsumed, uint64(lr.NodesAllocated), uint64(lr.MaxStacksSeen)}
	lt.Edit(*st)
	ln, err := lp.ParseIncremental(stSrc, lt)
	if err != nil || ln == nil {
		t.Fatalf("item 6 fixture=%s default edit error=%v", fx.ID, err)
	}
	lr = ln.ParseRuntime()
	lEdit := [3]uint64{lr.TokensConsumed, uint64(lr.NodesAllocated), uint64(lr.MaxStacksSeen)}
	if ln != lt {
		lt.Release()
	}
	ln.Release()

	isLengthEdit := st.OldEndByte != st.NewEndByte
	sameLenEdit := st.OldEndByte == st.NewEndByte && st.OldEndPoint == st.NewEndPoint
	singleLineLenEdit := isLengthEdit && st.StartPoint.Row == st.OldEndPoint.Row && st.StartPoint.Row == st.NewEndPoint.Row
	core := ccoreNew(c.lang)
	core.SetShortcut(editShortcut)
	core.SetLengthShortcut(editShortcut && singleLineLenEdit)
	if stop := core.Parse(src, nil); stop != "" {
		return nil, "", fmt.Sprintf("na:fixture %s core stop=%s", fx.ID, stop)
	}
	type coreRead struct {
		tokens, records, width, selected uint64
		leaves, nodes, copies            int
	}
	read := func() coreRead {
		_, tok, _, _, _ := core.Stats()
		leaves, nodes, copies := core.RecordSources()
		return coreRead{uint64(tok), uint64(leaves + nodes + copies), uint64(core.ProcessedWidth()), uint64(core.SelectCandidates()), leaves, nodes, copies}
	}
	full := read()
	old := core.Tree()
	ce := bindtest.Edit{StartByte: st.StartByte, OldEndByte: st.OldEndByte, NewEndByte: st.NewEndByte, StartRow: st.StartPoint.Row, StartCol: st.StartPoint.Column, OldEndRow: st.OldEndPoint.Row, OldEndCol: st.OldEndPoint.Column, NewEndRow: st.NewEndPoint.Row, NewEndCol: st.NewEndPoint.Column}
	edited := core.Edit(old, ce)
	nt, stop := core.ParseIncremental(stSrc, edited, nil)
	core.Release(edited)
	core.Release(old)
	if stop != "" || !nt.Valid() {
		return nil, "", fmt.Sprintf("na:fixture %s core stop=%s", fx.ID, stop)
	}
	inc := read()
	coreShortcut := core.ShortcutTaken()
	core.Release(nt)

	validSameLen := editShortcut && sameLenEdit && shortcutDelta == 1 && ccoreViewsEnabled() &&
		rprof.ReusedSubtrees == 1 && rprof.ReusedBytes == uint64(len(stSrc))
	rows := []gradWorkRow{
		{FixtureID: fx.ID, Phase: "fresh", Row: gradCounterRow{name: fx.ID, cLex: fullLex, cWidth: fullWidth, cCreated: cFresh.Total(), cCountersOn: countersOn, coreTokens: full.tokens, coreRecords: full.records, coreWidth: full.width, coreSelected: full.selected}},
		{FixtureID: fx.ID, Phase: "edit", Row: gradCounterRow{name: fx.EditID, shortcut: editShortcut, lengthShortcut: editShortcut && isLengthEdit, validSameLenShortcut: validSameLen, cLex: editLex, cWidth: editWidth, cCreated: cEdit.Total(), cCountersOn: countersOn, coreTokens: inc.tokens, coreRecords: inc.records, coreWidth: inc.width, coreSelected: inc.selected}},
	}
	if shortcutDelta < 0 || shortcutDelta > 1 || coreShortcut != editShortcut ||
		(editShortcut && sameLenEdit && (route1-route0 != 1 || !ccoreViewsEnabled() || !validSameLen ||
			runtime.TokensConsumed != inc.tokens || uint64(runtime.MaxStacksSeen) != inc.width)) {
		return rows, "", fmt.Sprintf("fail:fixture %s invalid shortcut delta=%d core_shortcut=%t route_incremental=%d route_tokens=%d route_versions=%d core_tokens=%d core_width=%d", fx.ID, shortcutDelta, coreShortcut, route1-route0, runtime.TokensConsumed, runtime.MaxStacksSeen, inc.tokens, inc.width)
	}
	if editShortcut {
		if divs := compactT3StructuralDivergences(rn.RootNode(), c.lang, cn.RootNode()); len(divs) != 0 {
			return rows, "", fmt.Sprintf("fail:fixture %s shortcut tree differs from C: %s", fx.ID, compactT3FormatDivergence(divs[0]))
		}
	}
	line := func(label string, cr coreRead, cl, cw int, cc sitter.SubtreeCreations, def [3]uint64) string {
		return fmt.Sprintf("%s_%s_core=[tokens=%d records=%d width=%d] %s_%s_core_records=[leaves=%d nodes=%d copies=%d select_candidates=%d] %s_%s_c=[tokens=%d creations=%d width=%d] %s_%s_c_creations=[leaves=%d nodes=%d clones=%d scratch=%d] %s_%s_default=[tokens=%d nodes=%d versions=%d]",
			fx.ID, label, cr.tokens, cr.records, cr.width, fx.ID, label, cr.leaves, cr.nodes, cr.copies, cr.selected,
			fx.ID, label, cl, cc.Total(), cw, fx.ID, label, cc.Leaves, cc.Nodes, cc.Clones, cc.Scratch, fx.ID, label, def[0], def[1], def[2])
	}
	report := fmt.Sprintf("%s %s edit_shortcut=%t counters=%t", line("fresh", full, fullLex, fullWidth, cFresh, lFull), line("edit", inc, editLex, editWidth, cEdit, lEdit), editShortcut, countersOn)
	return rows, report, ""
}
