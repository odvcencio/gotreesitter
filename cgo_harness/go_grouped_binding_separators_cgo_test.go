//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

const (
	groupedConstInner = 64
	groupedConstFinal = 100
)

type groupedBindingWitness struct {
	name                 string
	source               []byte
	sha, digest          string
	size                 int
	varError, constError bool
}

func groupedBindingWitnesses(t *testing.T) (original, explicit, omitted, missing groupedBindingWitness) {
	t.Helper()
	const source = `package p
var ( a = 1; b, c int; _, d = 2, 3 )
const ( A = iota; B; left, right = 1, 2; _, C = 3, 4 )
var x = 1; var y, z int
const solo = 9; const other = 10
`
	clean := strings.ReplaceAll(source, " )", "; )")
	if clean[groupedConstInner] != ';' || clean[groupedConstFinal] != ';' {
		t.Fatal("grouped const separator positions changed")
	}
	original = groupedBindingWitness{
		name: "original", source: []byte(source), size: 159, varError: true,
		sha:    "76320bca05dd9fbb88d7b6a9e876afb67ebf9e7fa81eee62e1736022d8d9b351",
		digest: "ec9a0d862ca197d02dd1104b4148a5d2793a97e17d526b6bd7baa7e1190d6dbe",
	}
	explicit = groupedBindingWitness{
		name: "explicit_separators", source: []byte(clean), size: 161,
		sha:    "8bcda758c990f30d5cff4c1401a9369aa7e81eed6f22e98754fdcd04d64b3a67",
		digest: "7f91b26958d63ad8ae555ca637c8cbc71677f26ff3db34bb5bbe97e9b74dfbae",
	}
	omitted = groupedBindingWitness{
		name: "omitted_const_final", size: 160,
		source: []byte(clean[:groupedConstFinal] + clean[groupedConstFinal+1:]),
		sha:    "cc0ecfd316388946bfd86af2841e22af8bbc6058e97216394ee51458e1074b42",
		digest: "cbe75e3e57f53f782e7b3f687aaaed3f4ce2d265dc6e1899afda247beb2754e3",
	}
	missing = groupedBindingWitness{
		name: "missing_inner_separator", size: 160, constError: true,
		source: []byte(clean[:groupedConstInner] + clean[groupedConstInner+1:]),
		sha:    "4e6b7cbe7461fa20980dab301d71e6d6077d9c9c2f1d4870fee8369dc3e188ce",
		digest: "6d7633a7e251fa17324b8bab58f15c29e1c6ce2ed520c6ed26a4708e027c825d",
	}
	for _, w := range []groupedBindingWitness{original, explicit, omitted, missing} {
		if len(w.source) != w.size || fmt.Sprintf("%x", sha256.Sum256(w.source)) != w.sha {
			t.Fatalf("%s grouped fixture identity changed", w.name)
		}
	}
	return
}

func TestGoGroupedBindingSeparatorsLockedC(t *testing.T) {
	lang := grammars.GoLanguage()
	cl := loadCanonicalGoCLanguage(t)
	original, explicit, omitted, missing := groupedBindingWitnesses(t)
	for _, tc := range []groupedBindingWitness{original, explicit, omitted, missing} {
		t.Run(tc.name, func(t *testing.T) {
			cp := sitter.NewParser()
			defer cp.Close()
			if err := cp.SetLanguage(cl); err != nil {
				t.Fatal(err)
			}
			ct := cp.Parse(tc.source, nil)
			if ct == nil {
				t.Fatal("no C tree")
			}
			defer ct.Close()
			d, err := COracleDeepDigest(ct)
			if err != nil {
				t.Fatal(err)
			}
			if d != tc.digest || ct.RootNode().HasError() != (tc.varError || tc.constError) {
				t.Fatalf("locked C changed: digest=%s error=%t", d, ct.RootNode().HasError())
			}
			t.Logf("source_bytes=%d sha256=%x C_HasError=%t C_digest=%s", len(tc.source), sha256.Sum256(tc.source), ct.RootNode().HasError(), d)
			for _, route := range []bool{false, true} {
				t.Run(fmt.Sprintf("candidate=%t", route), func(t *testing.T) {
					p := gts.NewParser(lang)
					gt, err := p.Parse(tc.source)
					if err != nil {
						t.Fatal(err)
					}
					if gt == nil {
						t.Fatal("no Go tree")
					}
					defer gt.Release()
					requireGoHiddenMissingAccepted(t, tc.name, gt, tc.source, tc.varError || tc.constError)
					for i, decl := range []struct {
						kind string
						want bool
					}{{"var_declaration", tc.varError}, {"const_declaration", tc.constError}} {
						goDecl := gt.RootNode().NamedChild(i + 1)
						cDecl := ct.RootNode().NamedChild(uint(i + 1))
						if goDecl == nil || cDecl == nil || goDecl.Type(lang) != decl.kind || cDecl.Kind() != decl.kind {
							t.Fatalf("expected %s in both trees", decl.kind)
						}
						if goDecl.HasError() != decl.want || cDecl.HasError() != decl.want {
							t.Fatalf("%s HasError: Go=%t C=%t, want %t", decl.kind, goDecl.HasError(), cDecl.HasError(), decl.want)
						}
					}
					t.Logf("Go_HasError=%t tree=%s", gt.RootNode().HasError(), gt.RootNode().SExpr(lang))
					assertLockedCTreeExactWithErrors(t, "grouped bindings", gt, lang, ct)
				})
			}
		})
	}
}

func TestGoGroupedConstSeparatorEditsMatchLockedC(t *testing.T) {
	_, explicit, omitted, missing := groupedBindingWitnesses(t)
	steps := []struct {
		name string
		site int
		next groupedBindingWitness
	}{
		{"delete-final", groupedConstFinal, omitted},
		{"restore-final", groupedConstFinal, explicit},
		{"delete-inner", groupedConstInner, missing},
		{"restore-inner", groupedConstInner, explicit},
	}
	const constStart = 48
	language := grammars.GoLanguage()
	if language == nil {
		t.Fatal("Go grammar unavailable")
	}
	cLanguage := loadCanonicalGoCLanguage(t)
	for _, route := range []struct {
		name      string
		candidate bool
	}{{"production", false}, {"candidate", true}} {
		t.Run(route.name, func(t *testing.T) {
			for _, profiled := range []bool{false, true} {
				api := "plain"
				if profiled {
					api = "profiled"
				}
				t.Run(api, func(t *testing.T) {
					gp := gts.NewParser(language)
					incremental := func(source []byte, old *gts.Tree) (*gts.Tree, error) {
						if profiled {
							next, _, err := gp.ParseIncrementalProfiled(source, old)
							return next, err
						}
						return gp.ParseIncremental(source, old)
					}
					cp := sitter.NewParser()
					defer cp.Close()
					if err := cp.SetLanguage(cLanguage); err != nil {
						t.Fatal(err)
					}
					source := explicit.source
					current, err := gp.Parse(source)
					if err != nil || current == nil {
						t.Fatalf("initial Go parse: %v", err)
					}
					defer func() {
						if current != nil {
							current.Release()
						}
					}()
					currentC := cp.Parse(source, nil)
					if currentC == nil || currentC.RootNode() == nil {
						t.Fatal("initial C parse returned no tree")
					}
					defer func() {
						if currentC != nil {
							currentC.Close()
						}
					}()
					logGoHiddenMissingRoute(t, "initial", current, 0, 0)
					check := func(label string, want groupedBindingWitness) {
						t.Helper()
						wantError := want.constError
						requireGoHiddenMissingAccepted(t, label+" incremental Go", current, source, wantError)
						freshParser := gts.NewParser(language)
						fresh, err := freshParser.Parse(source)
						if err != nil || fresh == nil {
							t.Fatalf("%s fresh Go: %v", label, err)
						}
						defer fresh.Release()
						logGoHiddenMissingRoute(t, label+" fresh", fresh, 0, 0)
						requireGoHiddenMissingAccepted(t, label+" fresh Go", fresh, source, wantError)
						for _, tree := range []*gts.Tree{current, fresh} {
							decl := findGoNodeByTypeAndStart(tree.RootNode(), language, "const_declaration", constStart)
							if decl == nil || decl.HasError() != wantError {
								t.Fatalf("%s Go const error=%t present=%t want=%t", label, decl != nil && decl.HasError(), decl != nil, wantError)
							}
						}
						freshCParser := sitter.NewParser()
						defer freshCParser.Close()
						if err := freshCParser.SetLanguage(cLanguage); err != nil {
							t.Fatal(err)
						}
						freshC := freshCParser.Parse(source, nil)
						if freshC == nil || freshC.RootNode() == nil {
							t.Fatal("fresh C returned no tree")
						}
						defer freshC.Close()
						for _, tree := range []*sitter.Tree{currentC, freshC} {
							root := tree.RootNode()
							decl := findCNodeByKindAndStart(root, "const_declaration", constStart)
							if root.HasError() != wantError || root.StartByte() != 0 || root.EndByte() != uint(len(source)) || decl == nil || decl.HasError() != wantError {
								t.Fatalf("%s C lost expected root/const coverage or error state", label)
							}
						}
						freshDigest, err := COracleDeepDigest(freshC)
						if err != nil {
							t.Fatal(err)
						}
						incrementalDigest, err := COracleDeepDigest(currentC)
						if err != nil || incrementalDigest != freshDigest {
							t.Fatalf("%s C fresh/incremental digest=%s/%s err=%v", label, freshDigest, incrementalDigest, err)
						}
						if freshDigest != want.digest {
							t.Fatalf("%s locked-C digest=%s, want %s", label, freshDigest, want.digest)
						}
						assertLockedCTreeExactWithErrors(t, label+" fresh Go/fresh C", fresh, language, freshC)
						assertLockedCTreeExactWithErrors(t, label+" fresh Go/incremental C", fresh, language, currentC)
						assertLockedCTreeExactWithErrors(t, label+" incremental Go/fresh C", current, language, freshC)
						assertLockedCTreeExactWithErrors(t, label+" incremental Go/incremental C", current, language, currentC)
						var noEditErr error
						noEditNil := false
						allocations := testing.AllocsPerRun(5, func() {
							same, err := incremental(source, current)
							if err != nil {
								noEditErr = err
								return
							}
							if same == nil {
								noEditNil = true
								return
							}
							same.Release()
						})
						if noEditErr != nil || noEditNil || allocations != 0 {
							t.Fatalf("%s no-edit: allocations=%g nil=%t error=%v", label, allocations, noEditNil, noEditErr)
						}
						requireGoHiddenMissingAccepted(t, label+" after no-edit", current, source, wantError)
						decl := findGoNodeByTypeAndStart(current.RootNode(), language, "const_declaration", constStart)
						if decl == nil || decl.HasError() != wantError {
							t.Fatalf("%s no-edit changed nested const error", label)
						}
						assertLockedCTreeExactWithErrors(t, label+" after no-edit/C", current, language, freshC)
						t.Logf("state=%s bytes=%d source_sha256=%x C_digest=%s const_error=%t no_edit_allocs=%g", label, len(source), sha256.Sum256(source), freshDigest, wantError, allocations)
					}
					check("initial-clean", explicit)
					for cycle := range 2 {
						for _, step := range steps {
							site, after := step.site, step.next.source
							label := fmt.Sprintf("cycle-%d/%s", cycle+1, step.name)
							oldEnd, newEnd := site, site+1
							if len(after) < len(source) {
								oldEnd, newEnd = site+1, site
							}
							edit := gts.InputEdit{
								StartByte: uint32(site), OldEndByte: uint32(oldEnd), NewEndByte: uint32(newEnd),
								StartPoint: pointAtOffset(source, site), OldEndPoint: pointAtOffset(source, oldEnd), NewEndPoint: pointAtOffset(after, newEnd),
							}
							previous := current
							previous.Edit(edit)
							current, err = incremental(after, previous)
							previous.Release()
							if err != nil || current == nil {
								t.Fatalf("%s incremental Go: %v", label, err)
							}
							logGoHiddenMissingRoute(t, label, current, 0, 0)
							previousC := currentC
							cEdit := realCorpusCInputEdit(edit)
							previousC.Edit(&cEdit)
							currentC = cp.Parse(after, previousC)
							previousC.Close()
							if currentC == nil || currentC.RootNode() == nil {
								t.Fatalf("%s incremental C returned no tree", label)
							}
							source = after
							check(label, step.next)
						}
					}
				})
			}
		})
	}
}
