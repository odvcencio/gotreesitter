package grammargen

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func tablebuildEmitCTestGrammar() *Grammar {
	g := NewGrammar("emitc_tablebuild_full")
	g.TableBuilder = TableBuilderTreeSitter
	g.TableBuilderExactEOF = true
	g.SetWord("identifier")
	g.SetExtras(Pat(`\s`))
	g.SetSupertypes("expression")

	g.Define("source_file", Repeat(Sym("statement")))
	g.Define("statement", Seq(
		Str("let"),
		Field("zeta", Alias(Sym("identifier"), "target_ident", true)),
		Str("="),
		Field("alpha", Sym("expression")),
		Str(";"),
	))
	g.Define("expression", Choice(
		Sym("number"),
		Sym("identifier"),
		Sym("ternary"),
	))
	g.Define("ternary", PrecRight(1, Seq(
		Field("cond", Sym("identifier")),
		Str("?"),
		Field("then", Sym("expression")),
		Str(":"),
		Field("else", Sym("expression")),
	)))
	g.Define("identifier", Pat(`[a-z_]+`))
	g.Define("number", Pat(`[0-9]+`))
	return g
}

func TestEmitCTableBuilderSupertypesAliasesAndQueriesOnCRuntime(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler is unavailable")
	}

	g := tablebuildEmitCTestGrammar()
	lang, err := GenerateLanguageForC(g)
	if err != nil {
		t.Fatalf("GenerateLanguageForC: %v", err)
	}
	if len(lang.PrimaryStateIDs) != int(lang.StateCount) {
		t.Fatalf("GenerateLanguageForC(TableBuilderTreeSitter) len(PrimaryStateIDs) = %d, want %d", len(lang.PrimaryStateIDs), lang.StateCount)
	}
	if len(lang.SymbolNames) <= int(lang.SymbolCount) {
		t.Fatalf("fixture must have unique aliases: len(SymbolNames)=%d SymbolCount=%d", len(lang.SymbolNames), lang.SymbolCount)
	}

	code, err := EmitC(g.Name, lang)
	if err != nil {
		t.Fatalf("EmitC: %v", err)
	}
	wantAliasCount := len(lang.SymbolNames) - int(lang.SymbolCount)
	if got := headerDefineInt(t, code, "ALIAS_COUNT"); got != wantAliasCount {
		t.Fatalf("ALIAS_COUNT = %d, want %d", got, wantAliasCount)
	}
	if strings.Contains(code, `"\\?"`) {
		t.Fatalf("EmitC double-escaped question-mark token as \\\\?")
	}

	const input = "let a = 1; let b = flag ? a : 2;\n"
	const querySrc = `(statement zeta: (target_ident) @lhs alpha: (expression/number) @num)
(ternary cond: (identifier) @cond "?" @qmark then: (expression) @then else: (expression) @else)
`

	runtimeDir := lockedTreeSitterRuntimeDir(t)
	tmp, parserPath := writeLockedRuntimeProbeFiles(t, runtimeDir, code)
	mainPath := filepath.Join(tmp, "main.c")
	inputPath := filepath.Join(tmp, "input")
	queryPath := filepath.Join(tmp, "query.scm")
	mainC := strings.ReplaceAll(emitcQueryMainC, "tree_sitter_emitc_query_tables", "tree_sitter_"+g.Name)
	mustWrite(t, mainPath, []byte(mainC))
	mustWrite(t, inputPath, []byte(input))
	mustWrite(t, queryPath, []byte(querySrc))

	artifact := filepath.Join(tmp, "tb-query-probe")
	args := []string{
		"-std=c11", "-O0", "-D_DEFAULT_SOURCE",
		"-I" + filepath.Join(tmp, "include"),
		"-I" + filepath.Join(runtimeDir, "include"),
		"-I" + filepath.Join(runtimeDir, "src"),
		parserPath, filepath.Join(runtimeDir, "src", "lib.c"), mainPath,
		"-pthread", "-o", artifact,
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile tablebuild C probe: %v\n%s", err, out)
	}
	out, err := exec.Command(artifact, inputPath, queryPath).CombinedOutput()
	if err != nil {
		t.Fatalf("run tablebuild C probe: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")

	tree, err := gotreesitter.NewParser(lang).Parse([]byte(input))
	if err != nil {
		t.Fatalf("Go parse: %v", err)
	}
	defer tree.Release()
	if tree.RootNode().HasError() {
		t.Fatalf("Go parse error: %s", tree.RootNode().SExpr(lang))
	}
	if got, want := lines[0], tree.RootNode().SExpr(lang); got != want {
		t.Fatalf("C tree differs from Go\n C: %s\nGo: %s", got, want)
	}

	q, err := gotreesitter.NewQuery(querySrc, lang)
	if err != nil {
		t.Fatalf("Go NewQuery: %v", err)
	}
	var want []string
	for _, m := range q.Execute(tree) {
		for _, c := range m.Captures {
			s, e := c.ByteRange()
			want = append(want, fmt.Sprintf("%d %s %d %d", m.PatternIndex, c.Name, s, e))
		}
	}
	got := append([]string(nil), lines[1:]...)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("C and Go captures differ\n C:\n%s\nGo:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(want) != 6 {
		t.Fatalf("want 6 captures (lhs, num, cond, qmark, then, else), got %d:\n%s", len(want), strings.Join(want, "\n"))
	}
}

func TestEmitCLegacyUnsortedFieldIDsMatchCRuntime(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler is unavailable")
	}

	g := NewGrammar("emitc_unsorted_fields")
	g.SetExtras(Pat(`\s`))
	// First-appearance order is zeta (ID 1) then alpha (ID 2), opposite of C's
	// alphabetical order (alpha=1, zeta=2).
	g.Define("source_file", Repeat(Sym("pair")))
	g.Define("pair", Seq(
		Field("zeta", Sym("identifier")),
		Str("="),
		Field("alpha", Sym("number")),
		Str(";"),
	))
	g.Define("identifier", Pat(`[a-z]+`))
	g.Define("number", Pat(`[0-9]+`))

	lang, err := GenerateLanguageForC(g)
	if err != nil {
		t.Fatalf("GenerateLanguageForC: %v", err)
	}
	code, err := EmitC(g.Name, lang)
	if err != nil {
		t.Fatalf("EmitC: %v", err)
	}
	// Verify the emitted C field map slice has remapped field_id=1 (alpha)
	// before field_id=2 (zeta), rather than preserving Go's unsorted order.
	alphaPos := strings.Index(code, "{.field_id = 1, .child_index = 2")
	zetaPos := strings.Index(code, "{.field_id = 2, .child_index = 0")
	if alphaPos < 0 || zetaPos < 0 || alphaPos > zetaPos {
		t.Fatalf("emitted ts_field_map_entries not sorted by remapped C field_id (alphaPos=%d zetaPos=%d)", alphaPos, zetaPos)
	}

	const input = "x = 1; y = 2;\n"
	const querySrc = `(pair zeta: (identifier) @z alpha: (number) @a)`

	runtimeDir := lockedTreeSitterRuntimeDir(t)
	tmp, parserPath := writeLockedRuntimeProbeFiles(t, runtimeDir, code)
	mainPath := filepath.Join(tmp, "main.c")
	inputPath := filepath.Join(tmp, "input")
	queryPath := filepath.Join(tmp, "query.scm")
	mainC := strings.ReplaceAll(emitcQueryMainC, "tree_sitter_emitc_query_tables", "tree_sitter_"+g.Name)
	mustWrite(t, mainPath, []byte(mainC))
	mustWrite(t, inputPath, []byte(input))
	mustWrite(t, queryPath, []byte(querySrc))

	artifact := filepath.Join(tmp, "unsorted-fields-probe")
	args := []string{
		"-std=c11", "-O0", "-D_DEFAULT_SOURCE",
		"-I" + filepath.Join(tmp, "include"),
		"-I" + filepath.Join(runtimeDir, "include"),
		"-I" + filepath.Join(runtimeDir, "src"),
		parserPath, filepath.Join(runtimeDir, "src", "lib.c"), mainPath,
		"-pthread", "-o", artifact,
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile probe: %v\n%s", err, out)
	}
	out, err := exec.Command(artifact, inputPath, queryPath).CombinedOutput()
	if err != nil {
		t.Fatalf("run probe: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")

	tree, err := gotreesitter.NewParser(lang).Parse([]byte(input))
	if err != nil {
		t.Fatalf("Go parse: %v", err)
	}
	defer tree.Release()
	q, err := gotreesitter.NewQuery(querySrc, lang)
	if err != nil {
		t.Fatalf("Go NewQuery: %v", err)
	}
	var want []string
	for _, m := range q.Execute(tree) {
		for _, c := range m.Captures {
			s, e := c.ByteRange()
			want = append(want, fmt.Sprintf("%d %s %d %d", m.PatternIndex, c.Name, s, e))
		}
	}
	got := append([]string(nil), lines[1:]...)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("C and Go captures differ\n C:\n%s\nGo:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(want) != 4 {
		t.Fatalf("want 4 captures, got %d:\n%s", len(want), strings.Join(want, "\n"))
	}
}

func TestExtendGrammarPreservesTableBuilderExactEOF(t *testing.T) {
	base := NewGrammar("base")
	base.TableBuilder = TableBuilderTreeSitter
	base.TableBuilderExactEOF = true
	base.Define("root", Str("a"))

	ext := ExtendGrammar("ext", base, func(g *Grammar) {})
	if !ext.TableBuilderExactEOF {
		t.Fatal("ExtendGrammar dropped TableBuilderExactEOF")
	}
}
