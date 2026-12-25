// Command v1layout enforces the L0 root, API, and test-move guardrails.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
)

const rootBudget = 12

// retiredRootTests lists root-level test functions that were intentionally
// retired because the subsystem they tested was removed or moved out of this
// repository. Keys are "<file>:<TestFunc>" and values record the reason / PR.
var retiredRootTests = map[string]string{
	"parser_test.go:TestFactWalkLinearArenaPeakCap":               "syntax-fact extraction moved to m31labs.dev/canopy/pkg/facts (#2109)",
	"parser_test.go:TestLanguageExportedMapFieldAndBlobRoundTrip": "it is TestLanguageBlobRoundTrip since Language has no exported map field",
}

// adapterFiles is the named exception to "root files may only shrink" (owner
// decision 6 of the ccore route design). Exactly these root file names may be
// added to the root, in addition to the files of the base allowlist. They are
// the adapters between the root package and internal/ccore; each has no build
// tag and no exported identifier. The API snapshots catch an exported
// identifier; the tag-atom check rejects only build-tag atoms it does not
// know, so TestAdapterFilesBudgetAndTags checks that the files of this list
// that exist carry no //go:build line. The first two arrive with the adapters and equality
// tests; the others arrive with the route and public tree. The budget above
// counts only the files that exist: 445 before the exception plus the two
// files that have landed.
var adapterFiles = []string{
	"ccore_bind.go",
	"ccore_scanner.go",
	"ccore_route.go",
	"ccore_tree.go",
	"ccore_incremental.go",
	"ccore_views.go",
	"ccore_cursor.go",
	"ccore_query_reader.go",
	"ccore_certified_gen.go",
}

// The root has one build-tag atom (race). Snapshot the default build and each
// atom separately so a tag-only exported declaration cannot disappear.
var apiTags = []string{
	"default",
	"race",
}

func main() {
	write := flag.Bool("write", false, "refresh checked-in root and API snapshots")
	base := flag.String("base", "", "git base for move inventory check")
	flag.Parse()
	if err := run(*write, *base); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(write bool, base string) error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(root, "*.go"))
	if err != nil {
		return err
	}
	for i := range files {
		files[i] = filepath.Base(files[i])
	}
	sort.Strings(files)
	if err := checkTagAtoms(root, files); err != nil {
		return err
	}
	if len(files) > rootBudget {
		return fmt.Errorf("root has %d Go files; L0 budget is %d", len(files), rootBudget)
	}
	if err := snapshot(filepath.Join(root, "cmd/v1layout/root_files.txt"), files, write); err != nil {
		return fmt.Errorf("root file allowlist: %w", err)
	}
	if base != "" && !write {
		if err := checkRootAllowlistGrowth(root, base, files); err != nil {
			return err
		}
	}
	defaultAPI, err := apiSurface(root, "default")
	if err != nil {
		return fmt.Errorf("API tag set default: %w", err)
	}
	if err := snapshot(filepath.Join(root, "cmd/v1layout/api/default.txt"), defaultAPI, write); err != nil {
		return fmt.Errorf("API tag set default: %w", err)
	}
	for _, tag := range apiTags[1:] {
		api, err := apiSurface(root, tag)
		if err != nil {
			return fmt.Errorf("API tag set %s: %w", tag, err)
		}
		added, removed := difference(defaultAPI, api)
		var delta []string
		for _, line := range added {
			delta = append(delta, "+ "+line)
		}
		for _, line := range removed {
			delta = append(delta, "- "+line)
		}
		sort.Strings(delta)
		if err := snapshot(filepath.Join(root, "cmd/v1layout/api", tag+".txt"), delta, write); err != nil {
			return fmt.Errorf("API tag set %s: %w", tag, err)
		}
	}
	moves := 0
	if base != "" && !write {
		moves, err = checkMoveInventory(root, base)
		if err != nil {
			return err
		}
	}
	fmt.Printf("L0 guardrails: %d/%d root Go files, %d API tag sets, %d test-file moves checked\n", len(files), rootBudget, len(apiTags), moves)
	return nil
}

func checkTagAtoms(root string, files []string) error {
	found := map[string]bool{}
	var collect func(constraint.Expr)
	collect = func(expr constraint.Expr) {
		switch x := expr.(type) {
		case *constraint.TagExpr:
			found[x.Tag] = true
		case *constraint.NotExpr:
			collect(x.X)
		case *constraint.AndExpr:
			collect(x.X)
			collect(x.Y)
		case *constraint.OrExpr:
			collect(x.X)
			collect(x.Y)
		}
	}
	for _, name := range files {
		file, err := os.Open(filepath.Join(root, name))
		if err != nil {
			return err
		}
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if strings.HasPrefix(line, "package ") {
				break
			}
			if strings.HasPrefix(line, "//go:build ") {
				expr, err := constraint.Parse(line)
				if err != nil {
					file.Close()
					return fmt.Errorf("%s: %w", name, err)
				}
				collect(expr)
			}
		}
		err = scanner.Err()
		file.Close()
		if err != nil {
			return err
		}
	}
	known := map[string]bool{}
	for _, tag := range apiTags[1:] {
		known[tag] = true
	}
	for tag := range found {
		if !known[tag] {
			return fmt.Errorf("root build-tag atom %q has no API snapshot", tag)
		}
	}
	for tag := range known {
		if !found[tag] {
			return fmt.Errorf("API snapshot tag %q has no root build constraint", tag)
		}
	}
	return nil
}

func checkRootAllowlistGrowth(root, base string, files []string) error {
	if base == "" {
		return fmt.Errorf("invalid base %q: empty base", base)
	}
	verify := exec.Command("git", "rev-parse", "--verify", base+"^{commit}")
	verify.Dir = root
	if out, err := verify.CombinedOutput(); err != nil {
		return fmt.Errorf("invalid base %q: %w: %s", base, err, strings.TrimSpace(string(out)))
	}
	existsCmd := exec.Command("git", "cat-file", "-e", base+":cmd/v1layout/root_files.txt")
	existsCmd.Dir = root
	if err := existsCmd.Run(); err != nil {
		// L0 introduces the first baseline: a valid commit that predates
		// root_files.txt has no allowlist yet, so growth is not checked.
		return nil
	}
	cmd := exec.Command("git", "show", base+":cmd/v1layout/root_files.txt")
	cmd.Dir = root
	output, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git show %s:cmd/v1layout/root_files.txt: %w", base, err)
	}
	allowed := map[string]bool{}
	for _, name := range strings.Fields(string(output)) {
		allowed[name] = true
	}
	named := map[string]bool{}
	for _, name := range adapterFiles {
		named[name] = true
	}
	for _, name := range files {
		if !allowed[name] && !named[name] {
			return fmt.Errorf("root file %q was not present in the base allowlist and is not a named adapter file; root files may only shrink", name)
		}
	}
	return nil
}

func snapshot(path string, actual []string, write bool) error {
	data := []byte(strings.Join(actual, "\n") + "\n")
	if write {
		return os.WriteFile(path, data, 0644)
	}
	want, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(want, data) {
		old := strings.Split(strings.TrimSpace(string(want)), "\n")
		added, removed := difference(old, actual)
		return fmt.Errorf("%s differs from checked-in snapshot; added %v, removed %v (refresh with go run ./cmd/v1layout -write after an intentional change)", path, first(added, 5), first(removed, 5))
	}
	return nil
}

func difference(old, now []string) ([]string, []string) {
	a, b := map[string]bool{}, map[string]bool{}
	for _, s := range old {
		a[s] = true
	}
	for _, s := range now {
		b[s] = true
	}
	var added, removed []string
	for s := range b {
		if !a[s] {
			added = append(added, s)
		}
	}
	for s := range a {
		if !b[s] {
			removed = append(removed, s)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}

func first(items []string, n int) []string {
	if len(items) > n {
		return items[:n]
	}
	return items
}

func printNode(fset *token.FileSet, node any) (string, error) {
	var out bytes.Buffer
	if err := format.Node(&out, fset, node); err != nil {
		return "", err
	}
	return strings.Join(strings.Fields(out.String()), " "), nil
}

func apiSurface(root, tag string) ([]string, error) {
	args := []string{"list", "-json"}
	if tag != "default" {
		args = append(args, "-tags="+tag)
	}
	args = append(args, ".")
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, output)
	}
	var listed struct{ GoFiles, CgoFiles []string }
	if err := json.Unmarshal(output, &listed); err != nil {
		return nil, err
	}
	var surface []string
	fset := token.NewFileSet()
	for _, name := range append(listed.GoFiles, listed.CgoFiles...) {
		file, err := parser.ParseFile(fset, filepath.Join(root, name), nil, 0)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				receiver := ""
				if d.Recv != nil && len(d.Recv.List) > 0 {
					recv, err := printNode(fset, d.Recv.List[0].Type)
					if err != nil {
						return nil, err
					}
					receiver = recv + "."
				}
				funcType, err := printNode(fset, d.Type)
				if err != nil {
					return nil, err
				}
				surface = append(surface, "func "+receiver+d.Name.Name+strings.TrimPrefix(funcType, "func"))
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if s.Name.IsExported() {
							assignment := " "
							if s.Assign.IsValid() {
								assignment = " = "
							}
							typeStr, err := printNode(fset, s.Type)
							if err != nil {
								return nil, err
							}
							surface = append(surface, "type "+s.Name.Name+assignment+typeStr)
						}
					case *ast.ValueSpec:
						for i, name := range s.Names {
							if !name.IsExported() {
								continue
							}
							line := d.Tok.String() + " " + name.Name
							if s.Type != nil {
								typeStr, err := printNode(fset, s.Type)
								if err != nil {
									return nil, err
								}
								line += " " + typeStr
							}
							if i < len(s.Values) {
								valueStr, err := printNode(fset, s.Values[i])
								if err != nil {
									return nil, err
								}
								line += " = " + valueStr
							}
							surface = append(surface, line)
						}
					}
				}
			}
		}
	}
	sort.Strings(surface)
	return surface, nil
}

var testDecl = regexp.MustCompile(`^(Test|Benchmark|Fuzz|Example)[A-Za-z0-9_]*$`)

func testNames(data []byte) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "test.go", data, 0)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && testDecl.MatchString(fn.Name.Name) {
			names = append(names, fn.Name.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func checkMoveInventory(root, base string) (int, error) {
	cmd := exec.Command("git", "diff", "--name-status", "-M", base, "HEAD", "--", "*.go")
	cmd.Dir = root
	output, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("git move inventory: %w", err)
	}

	type diffEntry struct {
		status string
		old    string
		newer  string
	}
	var entries []diffEntry
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		switch {
		case len(fields) == 3 && strings.HasPrefix(fields[0], "R"):
			entries = append(entries, diffEntry{status: fields[0], old: fields[1], newer: fields[2]})
		case len(fields) == 2:
			entries = append(entries, diffEntry{status: fields[0], old: fields[1], newer: fields[1]})
		}
	}

	gitFile := func(path string) ([]byte, error) {
		c := exec.Command("git", "show", base+":"+path)
		c.Dir = root
		return c.Output()
	}

	// Build the inventory of test/benchmark/fuzz/example functions added to
	// destination *_test.go files (A, M, or R) so split, low-similarity moved,
	// or renamed-to-non-test *_test.go files cannot silently drop tests.
	addedDests := map[string][]string{}
	indexed := false
	ensureAddedIndex := func() error {
		if indexed {
			return nil
		}
		indexed = true
		for _, e := range entries {
			if !strings.HasSuffix(e.newer, "_test.go") {
				continue
			}
			if e.status != "A" && e.status != "M" && !strings.HasPrefix(e.status, "R") {
				continue
			}
			newerBytes, err := os.ReadFile(filepath.Join(root, e.newer))
			if err != nil {
				return err
			}
			after, err := testNames(newerBytes)
			if err != nil {
				return fmt.Errorf("%s: %w", e.newer, err)
			}
			var before []string
			if e.status == "M" || (strings.HasPrefix(e.status, "R") && strings.HasSuffix(e.old, "_test.go")) {
				oldBytes, err := gitFile(e.old)
				if err != nil {
					return err
				}
				before, err = testNames(oldBytes)
				if err != nil {
					return fmt.Errorf("%s:%s: %w", base, e.old, err)
				}
			}
			added, _ := difference(before, after)
			for _, name := range added {
				addedDests[name] = append(addedDests[name], e.newer)
			}
		}
		return nil
	}

	verifyRelocated := func(srcPath string, dropped []string, exclude ...string) error {
		if len(dropped) == 0 {
			return nil
		}
		if err := ensureAddedIndex(); err != nil {
			return err
		}
		excluded := make(map[string]bool, len(exclude))
		for _, p := range exclude {
			excluded[p] = true
		}
		var missing []string
		for _, name := range dropped {
			if _, retired := retiredRootTests[srcPath+":"+name]; retired {
				continue
			}
			remaining := addedDests[name]
			var eligible []int
			for idx, d := range remaining {
				if !excluded[d] {
					eligible = append(eligible, idx)
				}
			}
			if len(eligible) == 0 {
				missing = append(missing, name)
				continue
			}
			chosen := eligible[0]
			if strings.HasPrefix(name, "Fuzz") {
				wantSeeds := gitSeedNames(root, base, filepath.Join(filepath.Dir(srcPath), "testdata", "fuzz", name))
				if len(wantSeeds) > 0 {
					foundSeeds := false
					var destNames []string
					for _, idx := range eligible {
						d := remaining[idx]
						destNames = append(destNames, d)
						gotSeeds := dirSeedNames(root, filepath.Join(filepath.Dir(d), "testdata", "fuzz", name))
						if reflect.DeepEqual(wantSeeds, gotSeeds) {
							chosen = idx
							foundSeeds = true
							break
						}
					}
					if !foundSeeds {
						return fmt.Errorf("%s seed corpus testdata/fuzz/%s must move to destination %v", name, name, destNames)
					}
				}
			}
			// Consume one destination slot 1-to-1 so two distinct source files
			// dropping the same test name cannot both claim a single added copy.
			addedDests[name] = append(remaining[:chosen], remaining[chosen+1:]...)
		}
		if len(missing) > 0 {
			return fmt.Errorf("missing relocated test(s): %v", missing)
		}
		return nil
	}

	moves := 0
	for _, e := range entries {
		if strings.HasPrefix(e.status, "R") {
			if !strings.HasSuffix(e.old, "_test.go") {
				continue
			}
			old, err := gitFile(e.old)
			if err != nil {
				return moves, err
			}
			before, err := testNames(old)
			if err != nil {
				return moves, err
			}
			if !strings.HasSuffix(e.newer, "_test.go") {
				// Renaming *_test.go to a non-test .go file stops Go from running
				// any tests inside it; fail closed unless every test was relocated
				// to a destination *_test.go file.
				if len(before) == 0 {
					continue
				}
				if err := verifyRelocated(e.old, before, e.old, e.newer); err != nil {
					return moves, fmt.Errorf("test file %s renamed to non-test file %s without relocating tests: %w", e.old, e.newer, err)
				}
				moves++
				continue
			}
			newer, err := os.ReadFile(filepath.Join(root, e.newer))
			if err != nil {
				return moves, err
			}
			after, err := testNames(newer)
			if err != nil {
				return moves, err
			}
			_, dropped := difference(before, after)
			if err := verifyRelocated(e.old, dropped, e.old, e.newer); err != nil {
				return moves, fmt.Errorf("test inventory changed in move %s -> %s: before %v, after %v (%w)", e.old, e.newer, before, after, err)
			}
			if err := checkFuzzSeeds(newer,
				func(name string) []string {
					return gitSeedNames(root, base, filepath.Join(filepath.Dir(e.old), "testdata", "fuzz", name))
				},
				func(name string) []string {
					return dirSeedNames(root, filepath.Join(filepath.Dir(e.newer), "testdata", "fuzz", name))
				},
			); err != nil {
				return moves, fmt.Errorf("move %s -> %s: %w", e.old, e.newer, err)
			}
			moves++
			continue
		}

		// Audit modified or deleted root *_test.go files so splitting a root test
		// file into internal/ or deleting a root test file cannot silently drop
		// tests without relocating them.
		if (e.status != "M" && e.status != "D") || strings.Contains(e.old, "/") || !strings.HasSuffix(e.old, "_test.go") {
			continue
		}
		old, err := gitFile(e.old)
		if err != nil {
			return moves, err
		}
		before, err := testNames(old)
		if err != nil {
			return moves, err
		}
		var after []string
		if e.status == "M" {
			newer, err := os.ReadFile(filepath.Join(root, e.newer))
			if err != nil {
				return moves, err
			}
			after, err = testNames(newer)
			if err != nil {
				return moves, err
			}
		}
		_, dropped := difference(before, after)
		if len(dropped) == 0 {
			continue
		}
		if err := verifyRelocated(e.old, dropped, e.old); err != nil {
			return moves, fmt.Errorf("root test inventory dropped from %s without relocation: %w", e.old, err)
		}
		moves++
	}
	return moves, nil
}

var fuzzFuncPattern = regexp.MustCompile(`(?m)^func (Fuzz\w+)\(`)

// checkFuzzSeeds requires every Fuzz function in a moved file to keep its seed
// corpus: when the base has seed files for it beside the old file, the head
// must have the same file names beside the new file. Go reads seeds only from
// the test's own package directory, so a corpus left behind stops running.
func checkFuzzSeeds(src []byte, baseSeeds, headSeeds func(name string) []string) error {
	for _, m := range fuzzFuncPattern.FindAllSubmatch(src, -1) {
		name := string(m[1])
		want := baseSeeds(name)
		if len(want) == 0 {
			continue
		}
		if got := headSeeds(name); !reflect.DeepEqual(want, got) {
			return fmt.Errorf("%s seed corpus testdata/fuzz/%s must move with it: base has %v, head has %v", name, name, want, got)
		}
	}
	return nil
}

func gitSeedNames(root, base, dir string) []string {
	cmd := exec.Command("git", "ls-tree", "--name-only", base, filepath.ToSlash(dir)+"/")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var names []string
	for _, line := range strings.Fields(string(out)) {
		names = append(names, filepath.Base(line))
	}
	sort.Strings(names)
	return names
}

func dirSeedNames(root, dir string) []string {
	entries, _ := os.ReadDir(filepath.Join(root, dir))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}
