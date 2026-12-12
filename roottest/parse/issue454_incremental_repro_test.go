package parse_test

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func issue454JS() []byte {
	var b strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "function fn%d(a, b) {\n\tvar x%d = a + b;\n\treturn x%d;\n}\n\n", i, i, i)
	}
	return []byte(b.String())
}

func issue454Diff() []byte {
	var b strings.Builder
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&b, "diff --git a/f%d.txt b/f%d.txt\n--- a/f%d.txt\n+++ b/f%d.txt\n@@ -1,2 +1,2 @@\n-old\n+new\n", i, i, i, i)
	}
	return []byte(b.String())
}

func issue454Less() []byte {
	var b strings.Builder
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&b, ".rule%d {\n  padding: 10px;\n  color: red;\n}\n", i)
	}
	return []byte(b.String())
}

func issue454InputEdit(before, after []byte) gts.InputEdit {
	start := 0
	for start < len(before) && start < len(after) && before[start] == after[start] {
		start++
	}
	suffix := 0
	for suffix < len(before)-start && suffix < len(after)-start && before[len(before)-suffix-1] == after[len(after)-suffix-1] {
		suffix++
	}
	endOld, endNew := len(before)-suffix, len(after)-suffix
	return gts.InputEdit{StartByte: uint32(start), OldEndByte: uint32(endOld), NewEndByte: uint32(endNew), StartPoint: pointForOffset(before, start), OldEndPoint: pointForOffset(before, endOld), NewEndPoint: pointForOffset(after, endNew)}
}

// issue454TreeHasError reports whether a tree carries an error anywhere,
// mirroring the ledger's old-error snapshot (root flag or error/missing
// nodes counted by incrGateTreeStats).
func issue454TreeHasError(tree *gts.Tree) bool {
	if tree == nil || tree.RootNode() == nil {
		return false
	}
	e, m := incrGateTreeStats(tree.RootNode())
	return tree.RootNode().HasError() || e > 0 || m > 0
}

// issue454ValidateEditedTree applies the basic invariants to one edited
// tree on its own: a present root, an ERROR root implying HasError(), and
// either full end coverage or a stop reason that explains the gap. There
// is no StartByte()==0 check: C's root starts at its padding
// (C/tree.c:55, ts_tree_root_node), so leading skipped bytes shift it.
func issue454ValidateEditedTree(t *testing.T, label string, tree *gts.Tree, after []byte) {
	t.Helper()
	if tree == nil || tree.RootNode() == nil {
		t.Fatalf("%s edited tree has no root for %d edited bytes", label, len(after))
	}
	root := tree.RootNode()
	if root.IsError() && !root.HasError() {
		t.Errorf("%s edited ERROR root reports HasError false", label)
	}
	if int(root.EndByte()) != len(after) && (tree.ParseStopReason() == gts.ParseStopAccepted || tree.ParseStopReason() == gts.ParseStopNone) {
		t.Errorf("%s edited root covers %d..%d of %d bytes with stop reason %s", label, root.StartByte(), root.EndByte(), len(after), tree.ParseStopReason())
	}
}

// issue454StepFacts captures the independently checked validity facts
// about one edited step plus its structural divergence, so the step
// classification can be exercised synthetically.
type issue454StepFacts struct {
	oldErr                       bool
	freshErr                     bool
	incrHasErrorNode             bool
	incrHasError                 bool
	incrFullSpan                 bool
	incrErrorRootWithoutHasError bool
	errReuse                     bool
	cSplitWitness                bool
	divergence                   string
}

// issue454StepVerdict classifies one edited step for the committed
// issue-454 regression inputs. These inputs keep main's exact
// incremental-equals-fresh requirement on every step: a divergence is a
// failure unless a pinned-C replay records that C's incremental and fresh
// results differ for this input (cSplitWitness) and
// incrGateAllowD8ErrorSplit allows the split. No committed input here has
// such a witness, so callers pass cSplitWitness=false and every divergence
// fails, including error steps whose trees both carry errors.
func issue454StepVerdict(f issue454StepFacts) (invariantOnly bool, problem string) {
	if f.divergence == "" {
		return false, ""
	}
	if f.cSplitWitness && incrGateAllowD8ErrorSplit(f.errReuse, f.oldErr, f.freshErr, f.incrHasErrorNode, f.incrHasError, f.incrFullSpan, f.incrErrorRootWithoutHasError) {
		return true, ""
	}
	return false, f.divergence
}

func issue454Step(t *testing.T, p *gts.Parser, lang *gts.Language, old *gts.Tree, before, after []byte) *gts.Tree {
	t.Helper()
	// Snapshot the old error state before Edit mutates the old tree: it
	// selects which half of D8 applies to this step.
	oldErr := issue454TreeHasError(old)
	edit := issue454InputEdit(before, after)
	old.Edit(edit)
	inc, profile, err := p.ParseIncrementalProfiled(after, old)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := p.Parse(after)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Release()
	issue454ValidateEditedTree(t, "incremental", inc, after)
	issue454ValidateEditedTree(t, "fresh", fresh, after)
	if d := issue454FirstDivergence(lang, fresh.RootNode(), inc.RootNode()); d != nil {
		incRoot, freshRoot := inc.RootNode(), fresh.RootNode()
		ie, im := incrGateTreeStats(incRoot)
		// Full span is judged against the edited length and the fresh
		// root's start (its padding), never StartByte()==0: C's root
		// starts at its padding (C/tree.c:55).
		fullSpan := incRoot != nil && freshRoot != nil && int(incRoot.EndByte()) == len(after) && incRoot.StartByte() == freshRoot.StartByte()
		facts := issue454StepFacts{
			oldErr:                       oldErr,
			freshErr:                     issue454TreeHasError(fresh),
			incrHasErrorNode:             ie > 0 || im > 0,
			incrHasError:                 incRoot != nil && incRoot.HasError(),
			incrFullSpan:                 fullSpan,
			incrErrorRootWithoutHasError: incRoot != nil && (incRoot.IsError() || incRoot.Type(lang) == "ERROR") && !incRoot.HasError(),
			errReuse:                     incrGateErrReuseActive(lang, inc),
			// No pinned-C replay records an incremental/fresh split for
			// these committed inputs, so exact equality is required on
			// every step, error steps included.
			cSplitWitness: false,
			divergence:    fmt.Sprintf("%v", d),
		}
		invariantOnly, problem := issue454StepVerdict(facts)
		if problem != "" {
			t.Errorf("edit at %d: divergence=%s freshError=%v incError=%v reused=%d bytes=%d", edit.StartByte, problem, freshRoot.HasError(), incRoot.HasError(), profile.ReusedSubtrees, profile.ReusedBytes)
			t.Logf("profile: stop=%s reason=%s tokens=%d reused=%d", profile.StopReason, profile.ReuseUnsupportedReason, profile.TokensConsumed, profile.ReusedSubtrees)
		} else if invariantOnly {
			t.Logf("edit at %d: divergence is invariant-only coverage (pinned-C replay recorded a split): %v freshError=%v incError=%v reused=%d bytes=%d", edit.StartByte, d, freshRoot.HasError(), incRoot.HasError(), profile.ReusedSubtrees, profile.ReusedBytes)
		}
	}
	return inc
}

func TestIssue454TransientErrorSequence(t *testing.T) {
	lang := grammars.JavascriptLanguage()
	src := issue454JS()
	at := strings.Index(string(src), "x0")
	quoted := append(append([]byte{}, src[:at]...), append([]byte{'"'}, src[at:]...)...)
	for _, compact := range []bool{false, true} {
		t.Run(fmt.Sprintf("compact=%v", compact), func(t *testing.T) {
			p := gts.NewParser(lang)
			old, err := p.Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			middle := issue454Step(t, p, lang, old, src, quoted)
			if !middle.RootNode().HasError() {
				t.Fatal("quote insertion must create a transient error")
			}
			old.Release()
			last := issue454Step(t, p, lang, middle, quoted, src)
			if last.RootNode().HasError() {
				t.Fatal("quote deletion must repair the transient error")
			}
			middle.Release()
			last.Release()
		})
	}
}

func TestIssue454CompactTrailingWhitespaceReplacement(t *testing.T) {
	lang := grammars.TomlLanguage()
	source := []byte("a = 1\ntitle = \"hello\"\ntags = [\"x\", \"y\"]\n")
	edited := append([]byte(nil), source...)
	edited[len(edited)-1] = ' '
	p := gts.NewParser(lang)
	old, err := p.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	// First repair a transient error so the candidate parser holds a native
	// projection rather than only testing a fresh compact tree.
	at := strings.Index(string(source), "hello") + len("hello")
	broken := append([]byte(nil), source...)
	broken[at] = 'x'
	before := source
	for _, next := range [][]byte{broken, source, edited} {
		current := issue454Step(t, p, lang, old, before, next)
		old.Release()
		old = current
		before = next
	}
	old.Release()
}

func TestIssue454TransientErrorUnprofiled(t *testing.T) {
	lang := grammars.JavascriptLanguage()
	source := issue454JS()
	at := strings.Index(string(source), "x0")
	quoted := append(append([]byte{}, source[:at]...), append([]byte{'"'}, source[at:]...)...)
	for _, compact := range []bool{false, true} {
		t.Run(fmt.Sprintf("compact=%v", compact), func(t *testing.T) {
			parser := gts.NewParser(lang)
			old, err := parser.Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			previous := source
			for _, current := range [][]byte{quoted, source} {
				old.Edit(issue454InputEdit(previous, current))
				incremental, err := parser.ParseIncremental(current, old)
				if err != nil {
					t.Fatal(err)
				}
				fresh, err := parser.Parse(current)
				if err != nil {
					t.Fatal(err)
				}
				if diff := issue454FirstDivergence(lang, fresh.RootNode(), incremental.RootNode()); diff != nil {
					t.Errorf("incremental tree differs from fresh: %v", diff)
				}
				fresh.Release()
				old.Release()
				old = incremental
				previous = current
			}
			old.Release()
		})
	}
}

func TestIssue454DiffQuoteDelete(t *testing.T) {
	lang := grammars.DiffLanguage()
	src := issue454Diff()
	at := strings.Index(string(src), "--- a/f76.txt")
	quoted := append(append([]byte{}, src[:at+2]...), append([]byte{'"'}, src[at+2:]...)...)
	for _, compact := range []bool{false, true} {
		t.Run(fmt.Sprintf("compact=%v", compact), func(t *testing.T) {
			p := gts.NewParser(lang)
			old, err := p.Parse(quoted)
			if err != nil {
				t.Fatal(err)
			}
			if old.RootNode().HasError() {
				t.Fatal("quoted diff must parse without an error")
			}
			next := issue454Step(t, p, lang, old, quoted, src)
			if next.RootNode().HasError() {
				t.Fatal("repaired diff must parse without an error")
			}
			next.Release()
			old.Release()
		})
	}
}

func TestIssue454LargeDiffStateMismatchUsesOneResultTree(t *testing.T) {
	base := issue454Diff()
	var source []byte
	for len(source) < 512<<10 {
		source = append(source, base...)
	}
	at := strings.Index(string(source), "--- a/f76.txt") + 2
	quoted := append(append([]byte{}, source[:at]...), append([]byte{'"'}, source[at:]...)...)
	lang := grammars.DiffLanguage()
	parser := gts.NewParser(lang)
	old, err := parser.Parse(quoted)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Release()
	old.Edit(issue454InputEdit(quoted, source))
	incremental, profile, err := parser.ParseIncrementalProfiled(source, old)
	if err != nil {
		t.Fatal(err)
	}
	defer incremental.Release()
	fresh, err := parser.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Release()
	if diff := issue454FirstDivergence(lang, fresh.RootNode(), incremental.RootNode()); diff != nil {
		t.Fatalf("large diff edit diverged: %v", diff)
	}
	if profile.ReuseUnsupported || profile.ReusedSubtrees == 0 {
		t.Fatalf("large diff edit should reuse verified subtrees on ccore: %+v", profile)
	}
}

func TestIssue454LessSlash(t *testing.T) {
	lang := grammars.LessLanguage()
	src := issue454Less()
	at := strings.Index(string(src), "padding:") + len("padding:")
	slashed := append(append([]byte{}, src[:at]...), append([]byte{'/'}, src[at:]...)...)
	for _, compact := range []bool{false, true} {
		t.Run(fmt.Sprintf("compact=%v", compact), func(t *testing.T) {
			p := gts.NewParser(lang)
			old, err := p.Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			next := issue454Step(t, p, lang, old, src, slashed)
			if !next.RootNode().HasError() {
				t.Fatal("slash insertion must create an error")
			}
			next.Release()
			old.Release()
		})
	}
}

func TestIssue454RandomSingleByteEdits(t *testing.T) {
	for _, tc := range []struct {
		name string
		lang *gts.Language
		src  []byte
	}{
		{"javascript", grammars.JavascriptLanguage(), issue454JS()},
		{"diff", grammars.DiffLanguage(), issue454Diff()},
		{"less", grammars.LessLanguage(), issue454Less()},
		{"toml", grammars.TomlLanguage(), issue454Toml()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, compact := range []bool{false, true} {
				t.Run(fmt.Sprintf("compact=%v", compact), func(t *testing.T) {
					rng := rand.New(rand.NewSource(454))
					p := gts.NewParser(tc.lang)
					old, err := p.Parse(tc.src)
					if err != nil {
						t.Fatal(err)
					}
					defer old.Release()
					src := tc.src
					for i := 0; i < 72; i++ {
						at := rng.Intn(len(src))
						var next []byte
						switch i % 3 {
						case 0:
							next = append(append([]byte{}, src[:at]...), append([]byte{'"'}, src[at:]...)...)
						case 1:
							next = append(append([]byte{}, src[:at]...), src[at+1:]...)
						case 2:
							next = append([]byte{}, src...)
							next[at] = '/'
						}
						t.Run(fmt.Sprintf("step-%d-byte-%d", i, at), func(t *testing.T) {
							newer := issue454Step(t, p, tc.lang, old, src, next)
							old.Release()
							old = newer
						})
						src = next
					}
				})
			}
		})
	}
}

// This 72-step session reconstructs the reported edit classes. The reporter's
// attached TOML script is unavailable in this workspace.
func TestIssue454TomlEditingSession(t *testing.T) {
	for _, compact := range []bool{false, true} {
		t.Run(fmt.Sprintf("compact=%v", compact), func(t *testing.T) {
			lang := grammars.TomlLanguage()
			p := gts.NewParser(lang)
			source := issue454Toml()
			old, err := p.Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { old.Release() }()
			step := 0
			apply := func(after []byte) {
				t.Helper()
				step++
				t.Run(fmt.Sprintf("step-%02d", step), func(t *testing.T) {
					next := issue454Step(t, p, lang, old, source, after)
					old.Release()
					old = next
				})
				source = after
			}
			baseValue := "0"
			var lastBlock string
			for cycle := 0; cycle < 12; cycle++ {
				if cycle%2 == 0 {
					lastBlock = fmt.Sprintf("[session%d]\nvalue = %d\n", cycle, cycle)
					apply(append(append([]byte{}, source...), lastBlock...))
				} else {
					apply([]byte(strings.Replace(string(source), lastBlock, "", 1)))
				}
				clean := append([]byte{}, source...)
				marker := "x0 = " + baseValue
				at := strings.Index(string(source), marker)
				if at < 0 {
					t.Fatal("session marker not found")
				}
				switch cycle % 3 {
				case 0:
					apply(append(append([]byte{}, source[:at]...), append([]byte{'"'}, source[at:]...)...))
				case 1:
					apply(append(append([]byte{}, source[:at]...), append([]byte{'}'}, source[at:]...)...))
				case 2:
					equals := at + len("x0 ")
					apply(append(append([]byte{}, source[:equals]...), source[equals+1:]...))
				}
				apply(clean)
				nextValue := "1"
				if baseValue == "1" {
					nextValue = "0"
				}
				apply([]byte(strings.Replace(string(source), marker, "x0 = "+nextValue, 1)))
				baseValue = nextValue
				apply(append(append([]byte{}, source...), fmt.Sprintf("half%d = ", cycle)...))
				apply(append(append([]byte{}, source...), []byte("\"done\"\n")...))
			}
			if step != 72 {
				t.Fatalf("session steps = %d, want 72", step)
			}
		})
	}
}

func issue454Toml() []byte {
	var b strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "[section%d]\nx0 = %d\nname = \"f%d\"\nenabled = true\n\n", i, i, i)
	}
	return []byte(b.String())
}

// issue454FirstDivergence also checks flags excluded by the clean-only corpus gate.
func issue454FirstDivergence(lang *gts.Language, fresh, inc *gts.Node) *incrGateDivergence {
	if d := incrGateFirstDivergence(lang, fresh, inc, nil); d != nil {
		return d
	}
	var check func(*gts.Node, *gts.Node, string) *incrGateDivergence
	check = func(a, b *gts.Node, path string) *incrGateDivergence {
		if a.HasError() != b.HasError() || a.IsError() != b.IsError() {
			return &incrGateDivergence{kind: "errorFlags", nodeType: a.Type(lang), path: path}
		}
		if a.StartPoint() != b.StartPoint() || a.EndPoint() != b.EndPoint() {
			return &incrGateDivergence{kind: "pointRange", nodeType: a.Type(lang), path: path}
		}
		if a.IsExtra() != b.IsExtra() {
			return &incrGateDivergence{kind: "extraFlag", nodeType: a.Type(lang), path: path,
				detail: fmt.Sprintf("fresh=%t incremental=%t span=%d-%d", a.IsExtra(), b.IsExtra(), a.StartByte(), a.EndByte())}
		}
		for i := 0; i < a.ChildCount(); i++ {
			freshField, incrementalField := a.FieldNameForChild(i, lang), b.FieldNameForChild(i, lang)
			if freshField != incrementalField {
				return &incrGateDivergence{kind: "fieldName", nodeType: a.Type(lang), path: path,
					detail: fmt.Sprintf("child %d: fresh=%q incremental=%q", i, freshField, incrementalField)}
			}
			child := a.Child(i)
			if d := check(child, b.Child(i), fmt.Sprintf("%s/%s[%d]", path, child.Type(lang), i)); d != nil {
				return d
			}
		}
		return nil
	}
	return check(fresh, inc, "/"+fresh.Type(lang))
}
