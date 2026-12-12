package grammargen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// strictPairGrammar builds a tiny pair grammar whose two string children
// carry configurable field names, for field-comparison fixtures.
func strictPairGrammar(keyField, valueField string, keyHasField, valueHasField bool) *Grammar {
	g := NewGrammar("strict_pair")
	g.Define("document", Sym("pair"))
	keyNode := Sym("string")
	if keyHasField {
		keyNode = Field(keyField, Sym("string"))
	}
	valueNode := Sym("string")
	if valueHasField {
		valueNode = Field(valueField, Sym("string"))
	}
	g.Define("pair", Seq(keyNode, Str(":"), valueNode))
	g.Define("string", Token(Pat(`"[^"\n]*"`)))
	g.SetExtras(Pat(`\s`))
	return g
}

func parseStrictTestTree(t *testing.T, lang *gotreesitter.Language, src string) (*gotreesitter.Tree, *gotreesitter.Node) {
	t.Helper()
	tree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	if tree == nil || tree.RootNode() == nil {
		t.Fatalf("parse %q returned nil tree/root", src)
	}
	t.Cleanup(tree.Release)
	return tree, tree.RootNode()
}

func hasDivergenceCategory(divs []parityDivergence, category string) bool {
	for _, d := range divs {
		if d.Category == category {
			return true
		}
	}
	return false
}

// TestDeepParityRejectsMissingStructure covers A8-07: the strict comparison
// used for verdicts must reject prefix matches, leaf-vs-populated pairs,
// mismatches below the tolerant comparator's depth cap, and exhausted
// budgets. The score helper must give no credit for any of them.
func TestDeepParityRejectsMissingStructure(t *testing.T) {
	lang, err := GenerateLanguage(JSONGrammar())
	if err != nil {
		t.Fatalf("GenerateLanguage(JSON): %v", err)
	}

	cases := []struct {
		name string
		gen  string
		ref  string
	}{
		{"missing trailing child", `{"a": 1}`, `{"a": 1, "b": 2}`},
		{"inner leaf vs populated", `{}`, `{"a": 1}`},
		{"missing inner child", `{"a": {}}`, `{"a": {"b": 1}}`},
		{"equal prefix then missing", `[1, 2, 3]`, `[1, 2]`},
		{"deep mismatch below 400", strings.Repeat("[", 500) + "1" + strings.Repeat("]", 500),
			strings.Repeat("[", 500) + strings.Repeat("]", 500)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			genTree, genRoot := parseStrictTestTree(t, lang, tc.gen)
			refTree, refRoot := parseStrictTestTree(t, lang, tc.ref)
			res := compareTreesStrict(genRoot, lang, refRoot, lang, "root", 20, 0)
			if res.Incomplete {
				t.Fatalf("strict comparison incomplete for unequal pair: %+v", res)
			}
			if len(res.Divergences) == 0 {
				t.Fatalf("strict comparison accepted unequal pair gen=%q ref=%q", tc.gen, tc.ref)
			}
			score := scoreParityPair(genTree, nil, lang, refTree, nil, lang)
			if score.DeepParity || score.SExprParity {
				t.Fatalf("unequal pair earned parity credit: %+v divs=%v", score, score.Divs)
			}
		})
	}

	// Identical shallow and deep controls must pass.
	controls := []string{
		`{"a": 1}`,
		strings.Repeat("[", 500) + "1" + strings.Repeat("]", 500),
	}
	for _, src := range controls {
		_, genRoot := parseStrictTestTree(t, lang, src)
		_, refRoot := parseStrictTestTree(t, lang, src)
		res := compareTreesStrict(genRoot, lang, refRoot, lang, "root", 20, 0)
		if res.Incomplete || len(res.Divergences) != 0 {
			t.Fatalf("identical control diverged: %+v", res)
		}
	}

	// A deliberately exhausted budget is incomplete, never a success.
	_, genRoot := parseStrictTestTree(t, lang, `{"a": 1}`)
	_, refRoot := parseStrictTestTree(t, lang, `{"a": 1}`)
	res := compareTreesStrict(genRoot, lang, refRoot, lang, "root", 20, 1)
	if !res.Incomplete {
		t.Fatalf("exhausted budget not reported incomplete: %+v", res)
	}
	if !hasDivergenceCategory(res.Divergences, "incomplete") {
		t.Fatalf("exhausted budget divergences = %v, want incomplete category", res.Divergences)
	}

	// The score helper with an exhausted budget earns no deep credit.
	genTree, err := gotreesitter.NewParser(lang).Parse([]byte(`{"a": 1}`))
	if err != nil {
		t.Fatal(err)
	}
	defer genTree.Release()
	refTree, err := gotreesitter.NewParser(lang).Parse([]byte(`{"a": 1}`))
	if err != nil {
		t.Fatal(err)
	}
	defer refTree.Release()
	score := scoreParityPairBudget(genTree, nil, lang, refTree, nil, lang, 1)
	if score.DeepParity || !score.Incomplete {
		t.Fatalf("exhausted-budget score = %+v, want incomplete without deep credit", score)
	}
}

// TestDeepParityRejectsRangeAndFieldDifferences covers A8-08: exact byte
// ranges and child fields, plus collectFields observing both same-type
// pair children independently.
func TestDeepParityRejectsRangeAndFieldDifferences(t *testing.T) {
	langKeyValue, err := GenerateLanguage(strictPairGrammar("key", "value", true, true))
	if err != nil {
		t.Fatalf("GenerateLanguage(key/value): %v", err)
	}
	langSwapped, err := GenerateLanguage(strictPairGrammar("value", "key", true, true))
	if err != nil {
		t.Fatalf("GenerateLanguage(swapped): %v", err)
	}
	langNoKey, err := GenerateLanguage(strictPairGrammar("", "", false, true))
	if err != nil {
		t.Fatalf("GenerateLanguage(no key field): %v", err)
	}

	src := `"key":"value"`
	_, genRoot := parseStrictTestTree(t, langKeyValue, src)
	_, swapRoot := parseStrictTestTree(t, langSwapped, src)
	res := compareTreesStrict(genRoot, langKeyValue, swapRoot, langSwapped, "root", 20, 0)
	if !hasDivergenceCategory(res.Divergences, "field") {
		t.Fatalf("swapped fields not rejected: %+v", res)
	}

	_, noKeyRoot := parseStrictTestTree(t, langNoKey, src)
	res = compareTreesStrict(genRoot, langKeyValue, noKeyRoot, langNoKey, "root", 20, 0)
	if !hasDivergenceCategory(res.Divergences, "field") {
		t.Fatalf("removed field not rejected: %+v", res)
	}

	// One-byte start and end range changes on otherwise equal nodes.
	_, spacedRoot := parseStrictTestTree(t, langKeyValue, `"key": "value"`)
	res = compareTreesStrict(genRoot, langKeyValue, spacedRoot, langKeyValue, "root", 20, 0)
	if !hasDivergenceCategory(res.Divergences, "range") {
		t.Fatalf("one-byte start shift not rejected: %+v", res)
	}
	_, longerRoot := parseStrictTestTree(t, langKeyValue, `"key":"values"`)
	res = compareTreesStrict(genRoot, langKeyValue, longerRoot, langKeyValue, "root", 20, 0)
	if !hasDivergenceCategory(res.Divergences, "range") {
		t.Fatalf("one-byte end shift not rejected: %+v", res)
	}

	// Unchanged control.
	_, sameRoot := parseStrictTestTree(t, langKeyValue, src)
	res = compareTreesStrict(genRoot, langKeyValue, sameRoot, langKeyValue, "root", 20, 0)
	if res.Incomplete || len(res.Divergences) != 0 {
		t.Fatalf("unchanged control diverged: %+v", res)
	}

	// collectFields observes both string children of the pair independently.
	fields := collectFields(genRoot, langKeyValue, "root")
	if len(fields) != 2 {
		t.Fatalf("collectFields = %v, want exactly key and value entries", fields)
	}
	var sawKey, sawValue bool
	for path, field := range fields {
		if !strings.Contains(path, "string") {
			t.Errorf("field path %q does not identify a string child", path)
		}
		switch field {
		case "key":
			sawKey = true
		case "value":
			sawValue = true
		}
	}
	if !sawKey || !sawValue {
		t.Fatalf("collectFields = %v, want both key and value", fields)
	}
	// The two paths must differ (first occurrence unindexed, second [1]).
	keyPaths := map[string]bool{}
	for p := range fields {
		keyPaths[p] = true
	}
	if !keyPaths["root/pair/string"] || !keyPaths["root/pair/string[1]"] {
		t.Fatalf("collectFields paths = %v, want root/pair/string and root/pair/string[1]", fields)
	}
}

// TestParitySiblingPathsLinear covers A8-30: occurrence numbering is linear
// in the number of siblings, measured with a deterministic child-read
// counter rather than elapsed time.
func TestParitySiblingPathsLinear(t *testing.T) {
	lang, err := GenerateLanguage(JSONGrammar())
	if err != nil {
		t.Fatalf("GenerateLanguage(JSON): %v", err)
	}
	arraySrc := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = "0"
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	readsFor := func(n int) int {
		_, genRoot := parseStrictTestTree(t, lang, arraySrc(n))
		_, refRoot := parseStrictTestTree(t, lang, arraySrc(n))
		res := compareTreesStrict(genRoot, lang, refRoot, lang, "root", 5, 0)
		if res.Incomplete || len(res.Divergences) != 0 {
			t.Fatalf("wide equal array n=%d diverged: %+v", n, res)
		}
		return res.Stats.ChildReads
	}
	reads300 := readsFor(300)
	reads600 := readsFor(600)
	if reads300 <= 0 || reads300 > 6*300+100 {
		t.Fatalf("child reads for 300 siblings = %d, want linear bound <= %d", reads300, 6*300+100)
	}
	if reads600 > 2*reads300+100 {
		t.Fatalf("child reads grew superlinearly: 300 -> %d, 600 -> %d", reads300, reads600)
	}

	// Mismatch at the final child carries that child's occurrence path.
	const width = 50
	genSrc := "[" + strings.Repeat("0,", width-1) + "1]"
	refSrc := "[" + strings.Repeat("0,", width-1) + `"x"]`
	_, genRoot := parseStrictTestTree(t, lang, genSrc)
	_, refRoot := parseStrictTestTree(t, lang, refSrc)
	res := compareTreesStrict(genRoot, lang, refRoot, lang, "root", 5, 0)
	wantSuffix := fmt.Sprintf("number[%d]", width-1)
	found := false
	for _, d := range res.Divergences {
		if strings.HasSuffix(d.Path, wantSuffix) {
			found = true
		}
	}
	if !found {
		t.Fatalf("final-child divergence paths = %v, want one ending %s", res.Divergences, wantSuffix)
	}

	// Alternating repeated types get independent occurrence counters.
	_, altRoot := parseStrictTestTree(t, lang, `["a", 1, "b", 2]`)
	var named []*gotreesitter.Node
	var arrayNode *gotreesitter.Node
	for i := 0; i < altRoot.ChildCount(); i++ {
		c := altRoot.Child(i)
		if c != nil && c.IsNamed() {
			if c.Type(lang) == "array" {
				arrayNode = c
			}
		}
	}
	if arrayNode == nil {
		t.Fatal("no array node in alternating fixture")
	}
	for i := 0; i < arrayNode.ChildCount(); i++ {
		c := arrayNode.Child(i)
		if c != nil && c.IsNamed() {
			named = append(named, c)
		}
	}
	paths := namedSiblingPaths("root/array", named, lang)
	want := []string{"root/array/string", "root/array/number", "root/array/string[1]", "root/array/number[1]"}
	if len(paths) != len(want) {
		t.Fatalf("namedSiblingPaths = %v, want %v", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Errorf("path[%d] = %q, want %q (all: %v)", i, paths[i], want[i], paths)
		}
	}
}

// TestParityDiagnosticPathSelectsCorrectOccurrence covers A8-41: diagnostic
// path lookup must honor named occurrence indices, handle anonymous child
// indices, and fail explicitly on malformed indices.
func TestParityDiagnosticPathSelectsCorrectOccurrence(t *testing.T) {
	lang, err := GenerateLanguage(JSONGrammar())
	if err != nil {
		t.Fatalf("GenerateLanguage(JSON): %v", err)
	}
	_, root := parseStrictTestTree(t, lang, `{"a": 1, "b": 22, "c": 333}`)

	// Collect the expected pair nodes in order.
	var pairs []*gotreesitter.Node
	var object *gotreesitter.Node
	for i := 0; i < root.ChildCount(); i++ {
		c := root.Child(i)
		if c != nil && c.Type(lang) == "object" {
			object = c
		}
	}
	if object == nil {
		t.Fatal("no object node")
	}
	for i := 0; i < object.ChildCount(); i++ {
		c := object.Child(i)
		if c != nil && c.IsNamed() && c.Type(lang) == "pair" {
			pairs = append(pairs, c)
		}
	}
	if len(pairs) != 3 {
		t.Fatalf("fixture has %d pairs, want 3", len(pairs))
	}

	cases := []struct {
		path string
		want *gotreesitter.Node
	}{
		{"root/object/pair", pairs[0]},
		{"root/object/pair[1]", pairs[1]},
		{"root/object/pair[2]", pairs[2]},
		{"root/object/[1]", pairs[0]},
		{"root/object/[3]", pairs[1]},
	}
	for _, tc := range cases {
		for _, lookup := range []struct {
			name string
			fn   func(*gotreesitter.Node, *gotreesitter.Language, string) *gotreesitter.Node
		}{
			{"findNodeByPath", findNodeByPath},
			{"walkToPath", walkToPath},
		} {
			got := lookup.fn(root, lang, tc.path)
			if got == nil {
				t.Errorf("%s(%q) = nil, want node [%d:%d]", lookup.name, tc.path, tc.want.StartByte(), tc.want.EndByte())
				continue
			}
			if got.StartByte() != tc.want.StartByte() || got.EndByte() != tc.want.EndByte() || got.Type(lang) != tc.want.Type(lang) {
				t.Errorf("%s(%q) = %s[%d:%d], want %s[%d:%d]",
					lookup.name, tc.path, got.Type(lang), got.StartByte(), got.EndByte(),
					tc.want.Type(lang), tc.want.StartByte(), tc.want.EndByte())
			}
		}
	}

	// Anonymous absolute index selects the "{" token at index 0.
	anon := findNodeByPath(root, lang, "root/object/[0]")
	if anon == nil || anon.Type(lang) != "{" || anon.IsNamed() {
		t.Fatalf("anonymous [0] lookup = %#v, want anonymous { token", anon)
	}

	// Malformed, negative, and out-of-range indices fail explicitly.
	for _, bad := range []string{
		"root/object/pair[x]",
		"root/object/pair[-1]",
		"root/object/pair[99]",
		"root/object/pair[]",
		"root/object/[-1]",
		"root/object/[99]",
		"root/object/pair[1",
		"",
		"root/nope/pair",
	} {
		if got := findNodeByPath(root, lang, bad); got != nil {
			t.Errorf("findNodeByPath(%q) = %s[%d:%d], want nil", bad, got.Type(lang), got.StartByte(), got.EndByte())
		}
		if got := walkToPath(root, lang, bad); got != nil {
			t.Errorf("walkToPath(%q) = %s[%d:%d], want nil", bad, got.Type(lang), got.StartByte(), got.EndByte())
		}
	}

	// The child-count diagnostic helper describes the divergent sibling.
	_, genRoot := parseStrictTestTree(t, lang, `{"a": [1], "b": [2, 3]}`)
	_, refRoot := parseStrictTestTree(t, lang, `{"a": [1], "b": [2]}`)
	res := compareTreesStrict(genRoot, lang, refRoot, lang, "root", 10, 0)
	var div *parityDivergence
	for i := range res.Divergences {
		if res.Divergences[i].Category == "childCount" {
			div = &res.Divergences[i]
			break
		}
	}
	if div == nil {
		t.Fatalf("no childCount divergence in %+v", res.Divergences)
	}
	if !strings.Contains(div.Path, "pair[1]") {
		t.Fatalf("childCount divergence path = %q, want pair[1] sibling", div.Path)
	}
	diagPath, genChildren, refChildren, ok := childCountDiagStrings(*div, genRoot, refRoot, lang, lang)
	if !ok {
		t.Fatalf("childCountDiagStrings(%q) not ok", div.Path)
	}
	if diagPath != div.Path {
		t.Errorf("diag path = %q, want %q", diagPath, div.Path)
	}
	if len(genChildren) <= len(refChildren) {
		t.Fatalf("diag children gen=%v ref=%v, want gen (with extra element) longer", genChildren, refChildren)
	}
	// Indices-based lookup resolves the same node.
	byIndices := findNodeByIndices(genRoot, div.Indices)
	byPath := findNodeByPath(genRoot, lang, div.Path)
	if byIndices == nil || byPath == nil ||
		byIndices.StartByte() != byPath.StartByte() || byIndices.EndByte() != byPath.EndByte() {
		t.Fatalf("indices lookup %#v disagrees with path lookup %#v", byIndices, byPath)
	}
}

// defaultStrictCompareBudget bounds strict node-pair visits when a caller
// passes a non-positive budget. Exhausting it yields an incomplete result.
const defaultStrictCompareBudget = 1000000

type strictCompareStats struct {
	NodePairs  int
	ChildReads int
}

type strictCompareResult struct {
	Divergences []parityDivergence
	Incomplete  bool
	Stats       strictCompareStats
}

type strictPair struct {
	gen     *gotreesitter.Node
	ref     *gotreesitter.Node
	path    string
	indices []int
}

// compareTreesStrict is the verdict comparison (A8-07/A8-08). Unlike the
// tolerant diagnostic comparator, it never accepts a prefix, a leaf versus
// a populated node, a depth-capped subtree, or a budget-exhausted
// traversal as success. It compares types, named/missing/error/extra
// status, exact byte ranges, and per-edge field names for every child.
// Traversal is iterative (C/node.c:86-103 child advancement) with a
// deterministic budget: exhaustion is reported as Incomplete.
func compareTreesStrict(genNode *gotreesitter.Node, genLang *gotreesitter.Language, refNode *gotreesitter.Node, refLang *gotreesitter.Language, path string, maxDivergences int, budget int) strictCompareResult {
	if maxDivergences <= 0 {
		maxDivergences = 10
	}
	if budget <= 0 {
		budget = defaultStrictCompareBudget
	}
	var res strictCompareResult
	addDiv := func(d parityDivergence) {
		if len(res.Divergences) < maxDivergences {
			res.Divergences = append(res.Divergences, d)
		}
	}
	stack := []strictPair{{gen: genNode, ref: refNode, path: path}}
	for len(stack) > 0 {
		if len(res.Divergences) >= maxDivergences {
			break
		}
		item := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		res.Stats.NodePairs++
		if res.Stats.NodePairs > budget {
			res.Incomplete = true
			// Record incomplete even if divergences are capped: this
			// path appends directly so exhaustion is never silent.
			res.Divergences = append(res.Divergences, parityDivergence{
				Path: item.path, Category: "incomplete",
				GenValue: "budget exhausted", RefValue: fmt.Sprintf("%d", budget),
				Indices: item.indices,
			})
			break
		}
		gen, ref := item.gen, item.ref
		if gen == nil && ref == nil {
			continue
		}
		if gen == nil {
			addDiv(parityDivergence{Path: item.path, Category: "missing", GenValue: "<nil>", RefValue: ref.Type(refLang), Indices: item.indices})
			continue
		}
		if ref == nil {
			addDiv(parityDivergence{Path: item.path, Category: "missing", GenValue: gen.Type(genLang), RefValue: "<nil>", Indices: item.indices})
			continue
		}
		genType := unescapeUnicodeInType(gen.Type(genLang))
		refType := unescapeUnicodeInType(ref.Type(refLang))
		if genType != refType {
			addDiv(parityDivergence{Path: item.path, Category: "type", GenValue: genType, RefValue: refType, Indices: item.indices})
			continue
		}
		if gen.IsNamed() != ref.IsNamed() {
			addDiv(parityDivergence{Path: item.path, Category: "named", GenValue: fmt.Sprintf("%v", gen.IsNamed()), RefValue: fmt.Sprintf("%v", ref.IsNamed()), Indices: item.indices})
		}
		if gen.IsMissing() != ref.IsMissing() {
			addDiv(parityDivergence{Path: item.path, Category: "missing", GenValue: fmt.Sprintf("%v", gen.IsMissing()), RefValue: fmt.Sprintf("%v", ref.IsMissing()), Indices: item.indices})
		}
		if gen.IsError() != ref.IsError() {
			addDiv(parityDivergence{Path: item.path, Category: "error", GenValue: fmt.Sprintf("%v", gen.IsError()), RefValue: fmt.Sprintf("%v", ref.IsError()), Indices: item.indices})
		}
		if gen.IsExtra() != ref.IsExtra() {
			addDiv(parityDivergence{Path: item.path, Category: "extra", GenValue: fmt.Sprintf("%v", gen.IsExtra()), RefValue: fmt.Sprintf("%v", ref.IsExtra()), Indices: item.indices})
		}
		if gen.StartByte() != ref.StartByte() || gen.EndByte() != ref.EndByte() {
			addDiv(parityDivergence{
				Path: item.path, Category: "range",
				GenValue: fmt.Sprintf("[%d:%d]", gen.StartByte(), gen.EndByte()),
				RefValue: fmt.Sprintf("[%d:%d]", ref.StartByte(), ref.EndByte()),
				Indices:  item.indices,
			})
		}
		genCC := gen.ChildCount()
		refCC := ref.ChildCount()
		if genCC != refCC {
			addDiv(parityDivergence{
				Path: item.path, Category: "childCount",
				GenValue: fmt.Sprintf("%d", genCC), RefValue: fmt.Sprintf("%d", refCC),
				Indices: item.indices,
			})
		}
		common := genCC
		if refCC < common {
			common = refCC
		}
		// One pass over the common children: read each child once, track
		// named occurrence numbers in a per-parent map (linear, A8-30),
		// compare field names per edge, and push pairs in reverse order.
		pendingChildren := make([]strictPair, 0, common)
		seen := make(map[string]int)
		for i := 0; i < common; i++ {
			res.Stats.ChildReads++
			genChild := gen.Child(i)
			res.Stats.ChildReads++
			refChild := ref.Child(i)
			childPath := ""
			if genChild != nil && genChild.IsNamed() {
				childType := genChild.Type(genLang)
				occ := seen[childType]
				seen[childType]++
				if occ == 0 {
					childPath = item.path + "/" + childType
				} else {
					childPath = fmt.Sprintf("%s/%s[%d]", item.path, childType, occ)
				}
			} else {
				childPath = fmt.Sprintf("%s/[%d]", item.path, i)
			}
			genField := gen.FieldNameForChild(i, genLang)
			refField := ref.FieldNameForChild(i, refLang)
			childIndices := append(append([]int(nil), item.indices...), i)
			if genField != refField {
				addDiv(parityDivergence{
					Path: childPath, Category: "field",
					GenValue: genField, RefValue: refField,
					Indices: childIndices,
				})
			}
			pendingChildren = append(pendingChildren, strictPair{gen: genChild, ref: refChild, path: childPath, indices: childIndices})
		}
		for i := len(pendingChildren) - 1; i >= 0; i-- {
			stack = append(stack, pendingChildren[i])
		}
	}
	return res
}

// findNodeByIndices resolves a structural child-index sequence (absolute
// indices from the root) without relying on printable path segments.
func findNodeByIndices(root *gotreesitter.Node, indices []int) *gotreesitter.Node {
	cur := root
	for _, idx := range indices {
		if cur == nil || idx < 0 || idx >= cur.ChildCount() {
			return nil
		}
		cur = cur.Child(idx)
	}
	return cur
}
