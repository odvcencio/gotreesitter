package main

import (
	"bytes"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func TestGenerateAllDeterministicAndCleanOnRepo(t *testing.T) {
	root := repoRoot(t)
	first, err := generateAll(root)
	if err != nil {
		t.Fatalf("first generateAll: %v", err)
	}
	second, err := generateAll(root)
	if err != nil {
		t.Fatalf("second generateAll: %v", err)
	}
	if len(first) != len(fileOrder) {
		t.Fatalf("generated %d files, want %d", len(first), len(fileOrder))
	}
	for _, name := range fileOrder {
		if !bytes.Equal(first[name], second[name]) {
			t.Fatalf("%s is non-deterministic across runs", name)
		}
		if !bytes.HasPrefix(first[name], []byte(generatedHeader)) {
			t.Errorf("%s missing generated header", name)
		}
	}
	// The comments of fields and interface methods come along, with the public name of a renamed field.
	for name, want := range map[string]string{
		"language.go":   "\t// Name is the name of the language, such as \"go\".\n\tName string\n",
		"query.go":      "\t// Name is the name in the query, without the @.\n\tName ",
		"parser_api.go": "\t// StopReason is why the parse ended.",
		"external.go":   "\t// Create returns the state of a scanner at the start of a text.",
	} {
		if !bytes.Contains(first[name], []byte(want)) {
			t.Errorf("%s has no %q", name, want)
		}
	}
	if err := run(root, false); err != nil {
		t.Fatalf("repo root facade out of sync with facadegen: %v", err)
	}
}

func TestFacadegenIndependentOfRootAndDetectsDrift(t *testing.T) {
	srcRoot := repoRoot(t)
	tmp := t.TempDir()

	// Copy only go.mod, go.sum, and internal/ (zero root .go files!) to prove
	// facadegen never depends on compiling the root package it generates.
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(srcRoot, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(tmp, name), data, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := os.Symlink(filepath.Join(srcRoot, "internal"), filepath.Join(tmp, "internal")); err != nil {
		t.Fatalf("symlink internal: %v", err)
	}

	// Write fresh root facade files into empty root directory.
	if err := run(tmp, true); err != nil {
		t.Fatalf("facadegen -write on rootless tree failed: %v", err)
	}
	// Check must pass immediately.
	if err := run(tmp, false); err != nil {
		t.Fatalf("facadegen -check after -write failed: %v", err)
	}

	// Verify key contracts in generated output.
	parserCfg, err := os.ReadFile(filepath.Join(tmp, "parser_config.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"GOT_PARSE_MEMORY_BUDGET_MB", "GOT_PARSE_MEMORY_HARD_CEILING_MB", "RegisterMemoryEnvProviders"} {
		if !strings.Contains(string(parserCfg), want) {
			t.Errorf("parser_config.go missing %q", want)
		}
	}
	extGo, err := os.ReadFile(filepath.Join(tmp, "external.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(extGo), "[0]struct{}") || !strings.Contains(string(extGo), "= [unsafe.Offsetof(ExternalLexer{}.raw)]struct{}{}") {
		t.Errorf("external.go missing compile-time zero-offset assertion for ExternalLexer")
	}
	langGo, err := os.ReadFile(filepath.Join(tmp, "language.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(langGo), "var _ [0]struct{} = [unsafe.Offsetof(Language{}.eng)]struct{}{}") {
		t.Errorf("language.go missing compile-time zero-offset assertion for Language.eng")
	}

	// Introduce drift and verify -check fails naming the modified file.
	treePath := filepath.Join(tmp, "tree.go")
	orig, err := os.ReadFile(treePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(treePath, append(orig, []byte("\n// drift\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	err = run(tmp, false)
	if err == nil || !strings.Contains(err.Error(), "tree.go") {
		t.Fatalf("expected drift failure naming tree.go, got: %v", err)
	}
}

func TestFacadegenRejectsNestedHostAdaptedTypes(t *testing.T) {
	root := repoRoot(t)
	exports, err := loadExports(root)
	if err != nil {
		t.Fatalf("loadExports: %v", err)
	}
	fset := token.NewFileSet()
	engPkg, engDocs, err := loadPackage(root, "internal/engine", enginePkgPath, exports, fset)
	if err != nil {
		t.Fatalf("loadPackage(engine): %v", err)
	}
	scanPkg, scanDocs, err := loadPackage(root, "internal/scanner", scannerPkgPath, exports, fset)
	if err != nil {
		t.Fatalf("loadPackage(scanner): %v", err)
	}
	g := &generator{
		engPkg:   engPkg,
		scanPkg:  scanPkg,
		engDocs:  engDocs,
		scanDocs: scanDocs,
	}

	lookup := func(name string) types.Type {
		t.Helper()
		obj := engPkg.Scope().Lookup(name)
		if obj == nil {
			t.Fatalf("engine.%s not found", name)
		}
		return obj.Type()
	}

	langPtr := types.NewPointer(lookup("Language"))
	extScanner := lookup("ExternalScanner")
	tokSrc := lookup("TokenSource")
	logger := lookup("ParserLogger")
	injSpec := lookup("HighlighterInjectionSpec")
	sym := lookup("Symbol")
	rng := lookup("Range")
	nodePtr := types.NewPointer(lookup("Node"))
	parseState := lookup("ParseState")
	errType := types.Universe.Lookup("error").Type()

	langStruct := types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, engPkg, "Lang", langPtr, false),
	}, nil)
	langStructNamed := types.NewNamed(
		types.NewTypeName(token.NoPos, engPkg, "BadLangHolder", nil),
		langStruct,
		nil,
	)

	rejected := []struct {
		name string
		typ  types.Type
	}{
		{"slice_of_lang_ptr", types.NewSlice(langPtr)},
		{"array_of_lang_ptr", types.NewArray(langPtr, 2)},
		{"map_to_lang_ptr", types.NewMap(types.Typ[types.String], langPtr)},
		{"chan_of_lang_ptr", types.NewChan(types.SendRecv, langPtr)},
		{"ptr_to_lang_ptr", types.NewPointer(langPtr)},
		{"slice_of_external_scanner", types.NewSlice(extScanner)},
		{"slice_of_token_source", types.NewSlice(tokSrc)},
		{"slice_of_parser_logger", types.NewSlice(logger)},
		{"slice_of_injection_spec", types.NewSlice(injSpec)},
		{"slice_of_error", types.NewSlice(errType)},
		{"slice_of_engine_map", types.NewSlice(types.NewMap(types.Typ[types.String], sym))},
		{"anon_struct_with_lang_ptr", langStruct},
		{"named_struct_with_lang_ptr", langStructNamed},
		{"ptr_to_named_struct_with_lang_ptr", types.NewPointer(langStructNamed)},
		{"slice_of_named_struct_with_lang_ptr", types.NewSlice(langStructNamed)},
		{"func_taking_lang_ptr", types.NewSignatureType(nil, nil, nil, types.NewTuple(types.NewVar(token.NoPos, engPkg, "l", langPtr)), nil, false)},
		{
			"func_parse_state_returning_lang_ptr",
			types.NewSignatureType(
				nil, nil, nil,
				types.NewTuple(types.NewVar(token.NoPos, engPkg, "st", parseState)),
				types.NewTuple(types.NewVar(token.NoPos, engPkg, "", langPtr)),
				false,
			),
		},
		{
			"func_lang_ptr_returning_token_source",
			types.NewSignatureType(
				nil, nil, nil,
				types.NewTuple(types.NewVar(token.NoPos, engPkg, "l", langPtr)),
				types.NewTuple(types.NewVar(token.NoPos, engPkg, "", tokSrc)),
				false,
			),
		},
	}
	for _, tc := range rejected {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			needUnsafe := false
			if got, err := g.toEngineExprWithUnsafe("x", tc.typ, &needUnsafe); err == nil {
				t.Errorf("toEngineExprWithUnsafe(%s) succeeded with %q; want error", tc.name, got)
			}
			needUnsafe = false
			if got, err := g.fromEngineExprWithUnsafe("x", tc.typ, &needUnsafe); err == nil {
				t.Errorf("fromEngineExprWithUnsafe(%s) succeeded with %q; want error", tc.name, got)
			}
		})
	}

	var buf bytes.Buffer
	if err := g.emitStructType(&buf, "BadLangHolder", langStruct, map[string]bool{}, true); err == nil {
		t.Errorf("emitStructType(layoutAssert=true) accepted struct containing *Language; want error")
	}

	allowed := []struct {
		name string
		typ  types.Type
	}{
		{"slice_of_range", types.NewSlice(rng)},
		{"slice_of_node_ptr", types.NewSlice(nodePtr)},
		{"array_of_uint16", types.NewArray(types.Typ[types.Uint16], 2)},
		{"slice_of_slice_of_symbol", types.NewSlice(types.NewSlice(sym))},
	}
	for _, tc := range allowed {
		t.Run("allow_"+tc.name, func(t *testing.T) {
			needUnsafe := false
			if _, err := g.toEngineExprWithUnsafe("x", tc.typ, &needUnsafe); err != nil {
				t.Errorf("toEngineExprWithUnsafe(%s) unexpected error: %v", tc.name, err)
			}
			needUnsafe = false
			if _, err := g.fromEngineExprWithUnsafe("x", tc.typ, &needUnsafe); err != nil {
				t.Errorf("fromEngineExprWithUnsafe(%s) unexpected error: %v", tc.name, err)
			}
		})
	}

	// Callback signature matching must unwrap Go type aliases cleanly.
	inputAlias := types.NewAlias(
		types.NewTypeName(token.NoPos, engPkg, "InputBytes", nil),
		types.NewSlice(types.Typ[types.Byte]),
	)
	tsAlias := types.NewAlias(
		types.NewTypeName(token.NoPos, engPkg, "TSAlias", nil),
		tokSrc,
	)
	psAlias := types.NewAlias(
		types.NewTypeName(token.NoPos, engPkg, "PSAlias", nil),
		parseState,
	)
	boolAlias := types.NewAlias(
		types.NewTypeName(token.NoPos, engPkg, "BoolAlias", nil),
		types.Typ[types.Bool],
	)
	aliasFactorySig := types.NewSignatureType(
		nil, nil, nil,
		types.NewTuple(types.NewVar(token.NoPos, engPkg, "src", inputAlias)),
		types.NewTuple(types.NewVar(token.NoPos, engPkg, "", tsAlias)),
		false,
	)
	aliasProgressSig := types.NewSignatureType(
		nil, nil, nil,
		types.NewTuple(types.NewVar(token.NoPos, engPkg, "st", psAlias)),
		types.NewTuple(types.NewVar(token.NoPos, engPkg, "", boolAlias)),
		false,
	)
	needUnsafe := false
	if got, err := g.toEngineExprWithUnsafe("cb", aliasFactorySig, &needUnsafe); err != nil || got != "wrapSimpleTokenSourceFactory(cb)" {
		t.Errorf("toEngineExprWithUnsafe(alias factory) = (%q, %v), want (wrapSimpleTokenSourceFactory(cb), nil)", got, err)
	}
	if got, err := g.toEngineExprWithUnsafe("cb", aliasProgressSig, &needUnsafe); err != nil || got != "wrapProgressCallback(cb)" {
		t.Errorf("toEngineExprWithUnsafe(alias progress) = (%q, %v), want (wrapProgressCallback(cb), nil)", got, err)
	}
}

// TestFacadegenPrivatePointerField: the facade cannot name a private type of the engine.
// A private field that points to one is an unsafe.Pointer there, which the garbage
// collector follows as well.
func TestFacadegenPrivatePointerField(t *testing.T) {
	engPkg := types.NewPackage(enginePkgPath, "engine")
	private := types.NewNamed(types.NewTypeName(token.NoPos, engPkg, "hidden", nil), types.NewStruct(nil, nil), nil)
	st := types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, engPkg, "Text", types.Typ[types.String], false),
		types.NewField(token.NoPos, engPkg, "extra", types.NewPointer(private), false),
	}, nil)
	var buf bytes.Buffer
	imports := map[string]bool{}
	if err := (&generator{engPkg: engPkg}).emitStructType(&buf, "Holder", st, imports, false); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "type Holder struct {\n\tText string\n\textra unsafe.Pointer\n}\n\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if !imports["unsafe"] {
		t.Error("the import of unsafe is missing")
	}
}

func TestWriteFileAtomicReplacesExistingAndLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "tree.go")
	if err := os.WriteFile(dst, []byte("old contents\n"), 0o644); err != nil {
		t.Fatalf("seed existing file: %v", err)
	}

	want := []byte("new contents\n")
	if err := writeFileAtomic(dst, want); err != nil {
		t.Fatalf("writeFileAtomic: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read replaced file: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("replaced contents = %q, want %q", got, want)
	}

	temps, err := filepath.Glob(filepath.Join(dir, ".facadegen-*"))
	if err != nil {
		t.Fatalf("glob temp files: %v", err)
	}
	if len(temps) != 0 {
		t.Errorf("leftover temp files after writeFileAtomic: %v", temps)
	}
}
