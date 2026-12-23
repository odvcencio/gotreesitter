//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestParityEditSession edits the sample of each selected language, takes the edit back, and
// goes on with the tree that it has, 52 edits in all. After each edit the reparsed tree, a
// fresh tree, and the ranges that changed must be those of pinned C with the same history.
// Without an error, the reparsed tree must also equal the fresh one (rule D8 of
// docs/v1-design.md). With an error the two can differ, as they do in C.
//
// The first session goes through the whole text at each edit, as C does. The second one is what
// the parser ships. It tries a local reparse first, which can give the fresh tree where the
// reparse of C does not. That is right for text without an error, and for no other.
func TestParityEditSession(t *testing.T) {
	selected, completed := 0, 0
	for _, tc := range parityCases {
		if parityLanguageExcluded(tc.name) || !parityIncludeStructuralLanguage(tc.name) {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			selected++
			source := normalizedSource(tc.name, tc.source)
			for _, wholeText := range []bool{true, false} {
				runEditSession(t, tc.name, source, wholeText)
			}
			completed++
		})
	}
	if failure := parityCompletionFailure("TestParityEditSession", selected, completed); failure != "" {
		t.Error(failure)
	}
}

func runEditSession(t *testing.T, name string, source []byte, wholeText bool) {
	defer bind.ShortcutOff(bind.ShortcutOff(wholeText))
	s := newEditSession(t, name, source)
	s.wholeText = wholeText
	for _, at := range []int{min(1, len(source)), len(source) / 3, len(source) / 2, len(source)} {
		for _, typed := range []string{" ", "/", `"`} {
			s.replace(at, at, typed)
			s.replace(at, at+1, "")
		}
	}
	for _, at := range []int{min(1, len(source)-1), len(source) / 3, len(source) / 2, len(source) - 1} {
		for _, typed := range []string{"x", " ", `"`} {
			s.replace(at, at+1, typed)
			s.replace(at, at+1, string(source[at:at+1]))
		}
	}
	for _, at := range []int{len(source) - 1, 0} { // without the last byte, and without text
		s.replace(at, len(source), "")
		s.replace(at, at, string(source[at:]))
	}
}

type editSession struct {
	t       *testing.T
	lang    *gotreesitter.Language
	parser  *gotreesitter.Parser
	cParser *sitter.Parser
	source  []byte
	tree    *gotreesitter.Tree
	cTree   *sitter.Tree
	edits   int

	wholeText bool // no local reparses
}

func newEditSession(t *testing.T, name string, source []byte) *editSession {
	cLang, err := ParityCLanguage(name)
	if err != nil {
		t.Fatal(err)
	}
	s := &editSession{t: t, lang: parityEntriesByName[name].Language(), cParser: sitter.NewParser(), source: source}
	t.Cleanup(func() {
		s.tree.Release()
		s.cTree.Close()
		s.cParser.Close()
	})
	if err := s.cParser.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	s.parser = gotreesitter.NewParser(s.lang)
	if s.tree, err = s.parser.Parse(source); err != nil {
		t.Fatal(err)
	}
	s.cTree = s.cParser.Parse(source, nil)
	return s
}

// replace puts text in the place of the bytes from start to end, and compares the results.
func (s *editSession) replace(start, end int, text string) {
	next := slices.Concat(s.source[:start], []byte(text), s.source[end:])
	edit := canonicalGoInputEdit(s.source, next, start, end, start+len(text))
	cEdit := realCorpusCInputEdit(edit)
	s.tree.Edit(edit)
	s.cTree.Edit(&cEdit)
	reparsed, err := s.parser.ParseIncremental(next, s.tree)
	if err != nil {
		s.t.Fatal(err)
	}
	fresh, err := s.parser.Parse(next)
	if err != nil {
		s.t.Fatal(err)
	}
	defer fresh.Release()
	cReparsed, cFresh := s.cParser.Parse(next, s.cTree), s.cParser.Parse(next, nil)
	s.edits++
	name := fmt.Sprintf("edit %d, %q for bytes %d to %d", s.edits, text, start, end)
	if !s.wholeText {
		name += ", as shipped"
	}
	freshDigest := s.compare(name+", fresh", fresh, cFresh)
	noError := !s.tree.RootNode().HasError() && !reparsed.RootNode().HasError()
	if !s.wholeText && noError && s.digest(reparsed) == freshDigest && s.cDigest(cReparsed) != freshDigest {
		// C's reparse is not its fresh parse here. Its session goes on with the tree that ours has.
		cReparsed, cFresh = cFresh, cReparsed
	}
	defer cFresh.Close()
	if s.compare(name+", reparsed", reparsed, cReparsed) != freshDigest && noError {
		s.t.Errorf("%s: no error, and the reparsed tree is not the fresh one", name)
	}
	s.tree.Release()
	s.cTree.Close()
	s.source, s.tree, s.cTree = next, reparsed, cReparsed
}

// compare reports how a new tree, and its difference to the old one, differ from C's. It
// returns the digest of the tree.
func (s *editSession) compare(name string, tree *gotreesitter.Tree, cTree *sitter.Tree) string {
	got := s.digest(tree)
	if got != s.cDigest(cTree) {
		s.t.Errorf("%s: the tree is not C's: %+v", name, FirstDivergenceDumpV1(tree.RootNode(), s.lang, cTree.RootNode()))
	}
	var cRanges []gotreesitter.Range
	for _, r := range s.cTree.ChangedRanges(cTree) {
		cRanges = append(cRanges, gotreesitter.Range{
			StartByte: uint32(r.StartByte), EndByte: uint32(r.EndByte),
			StartPoint: gotreesitter.Point{Row: uint32(r.StartPoint.Row), Column: uint32(r.StartPoint.Column)},
			EndPoint:   gotreesitter.Point{Row: uint32(r.EndPoint.Row), Column: uint32(r.EndPoint.Column)},
		})
	}
	if ranges := gotreesitter.DiffChangedRanges(s.tree, tree); !slices.Equal(ranges, cRanges) {
		s.t.Errorf("%s: changed ranges %v, C %v", name, ranges, cRanges)
	}
	return got
}

func (s *editSession) digest(tree *gotreesitter.Tree) string {
	got, err := benchfixtures.InspectGoTree(tree.RootNode(), s.lang)
	if err != nil {
		s.t.Fatal(err)
	}
	return got.SHA256
}

func (s *editSession) cDigest(tree *sitter.Tree) string {
	digest, err := COracleDeepDigest(tree)
	if err != nil {
		s.t.Fatal(err)
	}
	return digest
}
