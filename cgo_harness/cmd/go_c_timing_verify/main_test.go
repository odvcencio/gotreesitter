package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func TestDecodeStrictRejectsDuplicateKeysAtEveryDepth(t *testing.T) {
	for _, raw := range []string{
		`{"schema":"one","schema":"two"}`,
		`{"outer":{"value":1,"value":2}}`,
		`[{"value":1,"value":2}]`,
	} {
		var target any
		if err := decodeStrict([]byte(raw), &target); err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Fatalf("decodeStrict(%s) error = %v, want duplicate-key rejection", raw, err)
		}
	}
}

func TestParseSampleRejectsIterationCapOverflow(t *testing.T) {
	raw := strings.Join([]string{
		"schema=" + sampleSchema, "status=ok", "implementation=c",
		"lane=public_validated", "fixture=rewrite",
		"source_sha256=74c0705f8729670559492fb5460a01b2a1a2a109928e1aeb52736e485e8ff097",
		"source_bytes=5116", "clock=clock-monotonic", "warmups=1",
		"iterations=1000000001", "elapsed_ns=750000000", "visited_nodes=0",
		"traversal_checksum=0000000000000000", "",
	}, "\n")
	if _, err := parseSample([]byte(raw)); err == nil || !strings.Contains(err.Error(), "1e9") {
		t.Fatalf("parseSample error = %v, want iteration-cap rejection", err)
	}
}

func TestExpandCommandTemplateBindsLaneFixtureAndFD(t *testing.T) {
	template := []string{"go_timing_oracle_c", "--bench", "--lane", "{lane}", "--fixture", "{fixture}", "--source-fd", "{source_fd}"}
	want := []string{"go_timing_oracle_c", "--bench", "--lane", "selected_consumer", "--fixture", "language", "--source-fd", "9"}
	if got := expandCommandTemplate(template, "selected_consumer", "language", 9); !equalStrings(got, want) {
		t.Fatalf("expanded argv = %v, want %v", got, want)
	}
}

func TestVerifySignedPayloadAuthenticatesExactRawPayload(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	payload := json.RawMessage(`{"schema":"test/v1","value":"bound"}`)
	envelope := signedEnvelope{
		Schema: "gts-signed-receipt/v1", Payload: payload,
		PublicKey: base64.StdEncoding.EncodeToString(publicKey),
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, payload)),
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "receipt.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Schema string `json:"schema"`
		Value  string `json:"value"`
	}
	_, err = verifySignedPayload(dir, fileBinding{Path: "receipt.json", SHA256: hashBytes(raw)}, envelope.PublicKey, &decoded)
	if err != nil || decoded.Schema != "test/v1" || decoded.Value != "bound" {
		t.Fatalf("verifySignedPayload = %#v, %v", decoded, err)
	}
}

func TestReadNoFollowRejectsFinalSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.WriteFile(target, []byte("sealed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readNoFollow(link); err == nil {
		t.Fatal("readNoFollow accepted a final-component symlink")
	}
}

func TestFrozenRecipeParsesAndPassesStaticPolicy(t *testing.T) {
	raw, err := os.ReadFile("../../go_c_timing/static_build_recipe_v3.json")
	if err != nil {
		t.Fatal(err)
	}
	var recipe staticBuildRecipe
	if err := decodeStrict(raw, &recipe); err != nil {
		t.Fatalf("decode recipe: %v", err)
	}
	if err := verifyRecipe(&recipe); err != nil {
		t.Fatalf("verify recipe: %v", err)
	}
	if err := verifyDriverSourceClosure(filepath.Join("..", "..", ".."), recipe.Driver); err != nil {
		t.Fatalf("verify recipe source closure: %v", err)
	}
	driver, err := os.ReadFile("../../pure_c/go_timing_oracle.c")
	if err != nil {
		t.Fatal(err)
	}
	if got := hashBytes(driver); got != recipe.Driver.SHA256 {
		t.Fatalf("recipe driver hash = %s, source hash = %s", recipe.Driver.SHA256, got)
	}
}

func TestTimingOracleTenSecondWrapperSharesCanonicalImplementation(t *testing.T) {
	canonical, err := os.ReadFile("../../pure_c/go_timing_oracle.c")
	if err != nil {
		t.Fatal(err)
	}
	tenSecond, err := os.ReadFile("../../pure_c/go_timing_oracle_10s.c")
	if err != nil {
		t.Fatal(err)
	}
	canonicalText := string(canonical)
	tenSecondText := string(tenSecond)
	const durationMacro = "GTS_TIMING_ORACLE_MIN_ELAPSED_NS"
	if !strings.Contains(canonicalText, "#define "+durationMacro+" UINT64_C(750000000)") {
		t.Fatal("canonical timing oracle lost its 750-millisecond default")
	}
	if !strings.Contains(canonicalText, "k_min_elapsed_ns = "+durationMacro) {
		t.Fatal("canonical timing oracle does not use the configurable duration")
	}
	if !strings.Contains(tenSecondText, "#define "+durationMacro+" UINT64_C(10000000000)") {
		t.Fatal("ten-second timing oracle lost its ten-second duration")
	}
	if !strings.Contains(tenSecondText, "#include \"go_timing_oracle.c\"") {
		t.Fatal("ten-second timing oracle does not include the canonical implementation")
	}
	for _, marker := range []string{"static const fixture_t k_fixtures[]", "int main("} {
		if strings.Contains(tenSecondText, marker) {
			t.Fatalf("ten-second timing oracle contains duplicated implementation marker %q", marker)
		}
	}

	raw, err := os.ReadFile("../../go_c_timing/static_build_recipe_v3_enclave_10s.json")
	if err != nil {
		t.Fatal(err)
	}
	var recipe staticBuildRecipe
	if err := decodeStrict(raw, &recipe); err != nil {
		t.Fatalf("decode ten-second recipe: %v", err)
	}
	if err := verifyRecipe(&recipe); err != nil {
		t.Fatalf("verify ten-second recipe: %v", err)
	}
	if err := verifyDriverSourceClosure(filepath.Join("..", "..", ".."), recipe.Driver); err != nil {
		t.Fatalf("verify ten-second source closure: %v", err)
	}
	if recipe.Driver.Path != "cgo_harness/pure_c/go_timing_oracle_10s.c" {
		t.Fatalf("ten-second recipe driver path = %q", recipe.Driver.Path)
	}
	if got := hashBytes(tenSecond); got != recipe.Driver.SHA256 {
		t.Fatalf("ten-second recipe driver hash = %s, source hash = %s", recipe.Driver.SHA256, got)
	}
}

func TestTimingOracleSourceClosureRejectsIncludedSourceMutation(t *testing.T) {
	raw, err := os.ReadFile("../../go_c_timing/static_build_recipe_v3_enclave_10s.json")
	if err != nil {
		t.Fatal(err)
	}
	var recipe staticBuildRecipe
	if err := decodeStrict(raw, &recipe); err != nil {
		t.Fatalf("decode ten-second recipe: %v", err)
	}
	sourceBase := t.TempDir()
	repoRoot := filepath.Join("..", "..", "..")
	for _, binding := range recipe.Driver.SourceClosure {
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(binding.Path)))
		if err != nil {
			t.Fatalf("read %s: %v", binding.Path, err)
		}
		path := filepath.Join(sourceBase, filepath.FromSlash(binding.Path))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	canonicalPath := filepath.Join(sourceBase, filepath.FromSlash("cgo_harness/pure_c/go_timing_oracle.c"))
	canonical, err := os.ReadFile(canonicalPath)
	if err != nil {
		t.Fatal(err)
	}
	canonical = append(canonical, '\n')
	if err := os.WriteFile(canonicalPath, canonical, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyDriverSourceClosure(sourceBase, recipe.Driver); err == nil {
		t.Fatal("source closure accepted a mutation to the included canonical source")
	}
}

func TestTimingOracleSourceClosureRejectsClosureHashMutation(t *testing.T) {
	raw, err := os.ReadFile("../../go_c_timing/static_build_recipe_v3_enclave_10s.json")
	if err != nil {
		t.Fatal(err)
	}
	var recipe staticBuildRecipe
	if err := decodeStrict(raw, &recipe); err != nil {
		t.Fatalf("decode ten-second recipe: %v", err)
	}
	recipe.Driver.SourceClosureSHA256 = strings.Repeat("a", 64)
	if err := verifyRecipe(&recipe); err == nil {
		t.Fatal("recipe accepted a mutated source closure hash")
	}
}

func TestArtifactSourceClosureRejectsClosureHashMutation(t *testing.T) {
	raw, err := os.ReadFile("../../go_c_timing/static_build_recipe_v3_enclave_10s.json")
	if err != nil {
		t.Fatal(err)
	}
	var recipe staticBuildRecipe
	if err := decodeStrict(raw, &recipe); err != nil {
		t.Fatalf("decode ten-second recipe: %v", err)
	}
	inputs := buildInputs{
		SourceClosure:       recipe.Driver.SourceClosure,
		SourceClosureSHA256: recipe.Driver.SourceClosureSHA256,
	}
	inputs.SourceClosureSHA256 = strings.Repeat("b", 64)
	if err := verifyBuildSourceClosure(inputs, recipe.Driver); err == nil {
		t.Fatal("artifact inputs accepted a mutated source closure hash")
	}
}

func TestRecipeRejectsMissingSourceClosure(t *testing.T) {
	raw, err := os.ReadFile("../../go_c_timing/static_build_recipe_v3.json")
	if err != nil {
		t.Fatal(err)
	}
	var recipe staticBuildRecipe
	if err := decodeStrict(raw, &recipe); err != nil {
		t.Fatalf("decode recipe: %v", err)
	}
	recipe.Driver.SourceClosure = nil
	recipe.Driver.SourceClosureSHA256 = ""
	if err := verifyRecipe(&recipe); err == nil {
		t.Fatal("recipe accepted missing source closure binding")
	}
}

func TestRecipeRejectsDriverOptionOperandsAndExtraSources(t *testing.T) {
	tests := []struct {
		name        string
		option      string
		keepSource  bool
		extraSource bool
	}{
		{name: "imacros driver with another source", option: "-imacros"},
		{name: "include driver with another source", option: "-include"},
		{name: "include driver with expected source", option: "-include", keepSource: true},
		{name: "extra C source", extraSource: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recipe := loadStaticBuildRecipe(t)
			command := append([]string(nil), recipe.Commands[2]...)
			compileIndex := commandArgumentIndex(command, "-c")
			sourceIndex := commandArgumentIndex(command, recipe.Driver.Path)
			outputIndex := commandArgumentIndex(command, "-o")
			if compileIndex < 0 || sourceIndex < 0 || outputIndex < 0 {
				t.Fatalf("unexpected driver command: %v", command)
			}
			if test.extraSource {
				command = insertCommandArguments(command, outputIndex, "extra.c")
			} else {
				if !test.keepSource {
					command[sourceIndex] = "unbound.c"
				}
				command = insertCommandArguments(command, compileIndex, test.option, recipe.Driver.Path)
			}
			recipe.Commands[2] = command
			if err := verifyRecipe(&recipe); err == nil {
				t.Fatalf("recipe accepted %s: %v", test.name, command)
			}
		})
	}
}

func TestRecipeRejectsAlternativeTranslationUnitForEveryCompileCommand(t *testing.T) {
	tests := []struct {
		name   string
		index  int
		source string
	}{
		{name: "runtime", index: 0, source: "<runtime>/lib/src/lib.c"},
		{name: "grammar", index: 1, source: "<grammar>/src/parser.c"},
		{name: "driver", index: 2, source: "cgo_harness/pure_c/go_timing_oracle.c"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recipe := loadStaticBuildRecipe(t)
			command := append([]string(nil), recipe.Commands[test.index]...)
			sourceIndex := commandArgumentIndex(command, test.source)
			if sourceIndex < 0 {
				t.Fatalf("source %q is absent from command %v", test.source, command)
			}
			command[sourceIndex] = "unbound.c"
			recipe.Commands[test.index] = command
			if err := verifyRecipe(&recipe); err == nil {
				t.Fatalf("recipe accepted an alternative %s translation unit: %v", test.name, command)
			}
		})
	}
}

func TestRecipeRejectsUnexpectedOutputForEveryCompileCommand(t *testing.T) {
	tests := []struct {
		name  string
		index int
	}{
		{name: "runtime", index: 0},
		{name: "grammar", index: 1},
		{name: "driver", index: 2},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recipe := loadStaticBuildRecipe(t)
			command := append([]string(nil), recipe.Commands[test.index]...)
			outputIndex := commandArgumentIndex(command, "-o")
			if outputIndex < 0 || outputIndex+1 >= len(command) {
				t.Fatalf("output operand is absent from command %v", command)
			}
			command[outputIndex+1] = "unexpected.o"
			recipe.Commands[test.index] = command
			if err := verifyRecipe(&recipe); err == nil {
				t.Fatalf("recipe accepted an unexpected %s compile output: %v", test.name, command)
			}
		})
	}
}

func loadStaticBuildRecipe(t *testing.T) staticBuildRecipe {
	t.Helper()
	raw, err := os.ReadFile("../../go_c_timing/static_build_recipe_v3.json")
	if err != nil {
		t.Fatal(err)
	}
	var recipe staticBuildRecipe
	if err := decodeStrict(raw, &recipe); err != nil {
		t.Fatalf("decode recipe: %v", err)
	}
	return recipe
}

func commandArgumentIndex(command []string, want string) int {
	for index, argument := range command {
		if argument == want {
			return index
		}
	}
	return -1
}

func insertCommandArguments(command []string, index int, arguments ...string) []string {
	result := make([]string, 0, len(command)+len(arguments))
	result = append(result, command[:index]...)
	result = append(result, arguments...)
	result = append(result, command[index:]...)
	return result
}

type syntheticBoard struct {
	dir        string
	manifest   boardManifest
	records    []ledgerRecord
	privateKey ed25519.PrivateKey
	publicKey  ed25519.PublicKey
}

func syntheticStat(t *testing.T, path string) (uint64, uint64, uint64) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("stat %s has no syscall identity", path)
	}
	return uint64(stat.Dev), stat.Ino, uint64(info.Size())
}

func syntheticSample(implementation, lane, fixture string, binding fixtureBinding) []byte {
	clock := "go-time-monotonic"
	if implementation == "c" {
		clock = "clock-monotonic"
	}
	visited := uint64(0)
	checksum := "0000000000000000"
	if lane == "selected_consumer" {
		visited = binding.VisitedNodes
		checksum = binding.Checksum
	}
	lines := []string{
		"schema=" + sampleSchema,
		"status=ok",
		"implementation=" + implementation,
		"lane=" + lane,
		"fixture=" + fixture,
		"source_sha256=" + binding.SHA256,
		fmt.Sprintf("source_bytes=%d", binding.Bytes),
		"clock=" + clock,
		"warmups=1",
		"iterations=1000",
		"elapsed_ns=750000000",
		fmt.Sprintf("visited_nodes=%d", visited),
		"traversal_checksum=" + checksum,
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func buildSyntheticBoard(t *testing.T, mode string) *syntheticBoard {
	t.Helper()
	dir := t.TempDir()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := []string{"oracle", "--bench", "--lane", "{lane}", "--fixture", "{fixture}", "--source-fd", "{source_fd}"}
	environmentHash := strings.Repeat("a", 64)
	artifacts := make(map[string]artifactBinding)
	for _, implementation := range []string{"go", "c"} {
		name := "artifact-" + implementation
		content := []byte("sealed " + implementation + " artifact\n")
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		device, inode, size := syntheticStat(t, path)
		artifacts[implementation] = artifactBinding{
			Implementation: implementation, Path: name, SHA256: hashBytes(content),
			Device: device, Inode: inode, Size: size,
			CommandTemplate: template, Tags: []string{"sealed"}, EnvironmentSHA256: environmentHash,
		}
	}
	fixtureBindings := make([]fixtureBinding, 0, len(fixtures))
	fixturesByName := make(map[string]fixtureBinding)
	for _, name := range fixtures {
		content := []byte("fixture source " + name + "\n")
		fileName := "fixture-" + name
		path := filepath.Join(dir, fileName)
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		device, inode, _ := syntheticStat(t, path)
		binding := fixtureBinding{
			Name: name, Path: fileName, SHA256: hashBytes(content), Bytes: uint64(len(content)),
			DeepSHA256: strings.Repeat("b", 64), DeepBytes: uint64(len(content)),
			VisitedNodes: 4242, Checksum: "0123456789abcdef", Device: device, Inode: inode,
		}
		fixtureBindings = append(fixtureBindings, binding)
		fixturesByName[name] = binding
	}
	rules := positionsAA
	if mode == modeProduction {
		rules = positionsProduction
	}
	board := &syntheticBoard{dir: dir, privateKey: privateKey, publicKey: publicKey}
	board.manifest = boardManifest{
		Schema: boardSchema, BoardID: "board-synthetic", Mode: mode,
		Authority: authorityBinding{
			AuthorityID: "auth-1", SubjectID: "subject-1",
			PublicKey: base64.StdEncoding.EncodeToString(publicKey),
			Status:    "restricted", BootID: "boot-1",
		},
		Collector:  collectorBinding{Path: "collector", SHA256: strings.Repeat("c", 64)},
		Artifacts:  artifacts,
		Fixtures:   fixtureBindings,
		Ledger:     fileBinding{Path: "ledger.jsonl", SHA256: strings.Repeat("d", 64)},
		LedgerSeal: fileBinding{Path: "ledger_seal.json"},
		Schedule: scheduleBinding{
			Lanes: lanes, Fixtures: fixtures, Cycles: []int{1, 2, 3, 4, 5},
			Samples: 4, ScheduledAttemptsPerWindow: 3, DeferredAttemptsPerWindow: 2,
			MinimumRetrySpacingNS: 1000000,
		},
	}
	for window := 1; window <= 60; window++ {
		_, lane, fixture, cycle, ok := windowIdentity(window)
		if !ok {
			t.Fatalf("windowIdentity(%d) rejected", window)
		}
		fixtureBinding := fixturesByName[fixture]
		base := uint64(10_000_000_000) + uint64(window-1)*20_000_000_000
		record := ledgerRecord{
			Window: window, Lane: lane, Fixture: fixture, Cycle: cycle,
			Attempt: 1, Phase: "scheduled",
			StartMonotonicNS: base, EndMonotonicNS: base + 9_000_000_000,
			ExitCode: 0, ExitClass: "accepted",
		}
		for position := 1; position <= 4; position++ {
			rule := rules[position-1]
			artifact := artifacts[rule.Implementation]
			sample := syntheticSample(rule.Implementation, lane, fixture, fixtureBinding)
			sampleRel := fmt.Sprintf("sample-w%02d-p%d.txt", window, position)
			if err := os.WriteFile(filepath.Join(dir, sampleRel), sample, 0o600); err != nil {
				t.Fatal(err)
			}
			executionStart := base + uint64(position-1)*2_000_000_000
			executionEnd := executionStart + 1_000_000_000
			artifactIdentity := identityEvidence{
				CanonicalPath: canonical(resolve(dir, artifact.Path)), Device: artifact.Device,
				Inode: artifact.Inode, Size: artifact.Size, SHA256: artifact.SHA256,
			}
			fixtureIdentity := identityEvidence{
				CanonicalPath: canonical(resolve(dir, fixtureBinding.Path)), Device: fixtureBinding.Device,
				Inode: fixtureBinding.Inode, Size: fixtureBinding.Bytes, SHA256: fixtureBinding.SHA256,
			}
			artifactOpened := descriptorEvidence{FD: 3, OpenFlags: openFlagsLiteral, Identity: artifactIdentity}
			artifactReopened := descriptorEvidence{FD: 4, OpenFlags: openFlagsLiteral, Identity: artifactIdentity}
			fixtureOpened := descriptorEvidence{FD: 5, OpenFlags: openFlagsLiteral, Identity: fixtureIdentity}
			fixtureReopened := descriptorEvidence{FD: 6, OpenFlags: openFlagsLiteral, Identity: fixtureIdentity}
			invocation := fmt.Sprintf("inv-%04d-%d", window, position)
			evidence := positionEvidence{
				Position: position, Label: rule.Label, Implementation: rule.Implementation,
				BoardID: "board-synthetic", Mode: mode, Window: window, Cycle: cycle, Attempt: 1,
				InvocationID:              invocation,
				ExecutionStartMonotonicNS: executionStart, ExecutionEndMonotonicNS: executionEnd,
				Sample:         fileBinding{Path: sampleRel, SHA256: hashBytes(sample)},
				MaxRSSBytes:    1048576,
				ArtifactOpened: artifactOpened, ArtifactRetainedPost: artifactOpened, ArtifactReopenedPost: artifactReopened,
				FixtureOpened: fixtureOpened, FixtureRetainedPost: fixtureOpened, FixtureReopenedPost: fixtureReopened,
				ExecutionMethod: executionMethod, SourceTransport: sourceTransport, InheritedSourceFD: 6,
				StdoutFrame:       stdoutFrameEvidence{CompleteEOF: true, AtomicWrite: true, Bytes: uint64(len(sample)), SHA256: hashBytes(sample)},
				Argv:              expandCommandTemplate(template, lane, fixture, 6),
				Tags:              []string{"sealed"},
				EnvironmentSHA256: environmentHash,
			}
			receipt := collectorPositionReceipt{
				Schema:  "gts-collector-position/v4",
				BoardID: "board-synthetic", Mode: mode, Window: window, Cycle: cycle, Attempt: 1,
				Position: position, Label: rule.Label, Implementation: rule.Implementation,
				InvocationID:              invocation,
				ExecutionStartMonotonicNS: executionStart,
				ExecutionEndMonotonicNS:   executionEnd,
				ExecutionMethod:           executionMethod,
				SourceTransport:           sourceTransport,
				InheritedSourceFD:         6,
				Argv:                      evidence.Argv,
				ArtifactOpened:            artifactOpened,
				ArtifactRetainedPost:      artifactOpened,
				ArtifactReopenedPost:      artifactReopened,
				FixtureOpened:             fixtureOpened,
				FixtureRetainedPost:       fixtureOpened,
				FixtureReopenedPost:       fixtureReopened,
				StdoutCompleteEOF:         true,
				StdoutAtomicPacket:        true,
				StdoutBytes:               uint64(len(sample)),
				StdoutSHA256:              hashBytes(sample),
				ExitCode:                  0,
				EnvironmentSHA256:         environmentHash,
			}
			receiptRaw, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			receiptRaw = append(receiptRaw, '\n')
			receiptRel := fmt.Sprintf("receipt-w%02d-p%d.json", window, position)
			if err := os.WriteFile(filepath.Join(dir, receiptRel), receiptRaw, 0o600); err != nil {
				t.Fatal(err)
			}
			evidence.CollectorReceipt = fileBinding{Path: receiptRel, SHA256: hashBytes(receiptRaw)}
			record.Positions = append(record.Positions, evidence)
		}
		board.records = append(board.records, record)
	}
	return board
}

func (board *syntheticBoard) evidence(window, position int) *positionEvidence {
	for index := range board.records {
		record := &board.records[index]
		if record.Window == window && len(record.Positions) >= position {
			return &record.Positions[position-1]
		}
	}
	return nil
}

func (board *syntheticBoard) rewriteCollectorReceipt(t *testing.T, window, position int, mutate func(*collectorPositionReceipt)) {
	t.Helper()
	evidence := board.evidence(window, position)
	if evidence == nil {
		t.Fatalf("no synthetic evidence for window %d position %d", window, position)
	}
	raw, err := os.ReadFile(filepath.Join(board.dir, evidence.CollectorReceipt.Path))
	if err != nil {
		t.Fatal(err)
	}
	var receipt collectorPositionReceipt
	if err := decodeStrict(raw, &receipt); err != nil {
		t.Fatal(err)
	}
	mutate(&receipt)
	encoded, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(filepath.Join(board.dir, evidence.CollectorReceipt.Path), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	evidence.CollectorReceipt.SHA256 = hashBytes(encoded)
}

func (board *syntheticBoard) setPositionInterval(t *testing.T, window, position int, start, end uint64) {
	t.Helper()
	evidence := board.evidence(window, position)
	if evidence == nil {
		t.Fatalf("no synthetic evidence for window %d position %d", window, position)
	}
	evidence.ExecutionStartMonotonicNS = start
	evidence.ExecutionEndMonotonicNS = end
	board.rewriteCollectorReceipt(t, window, position, func(receipt *collectorPositionReceipt) {
		receipt.ExecutionStartMonotonicNS = start
		receipt.ExecutionEndMonotonicNS = end
	})
}

func (board *syntheticBoard) reuseInvocation(t *testing.T, sourceWindow, sourcePosition, targetWindow, targetPosition int) {
	t.Helper()
	source := board.evidence(sourceWindow, sourcePosition)
	if source == nil {
		t.Fatalf("no synthetic source evidence window %d position %d", sourceWindow, sourcePosition)
	}
	invocation := source.InvocationID
	target := board.evidence(targetWindow, targetPosition)
	if target == nil {
		t.Fatalf("no synthetic target evidence window %d position %d", targetWindow, targetPosition)
	}
	target.InvocationID = invocation
	board.rewriteCollectorReceipt(t, targetWindow, targetPosition, func(receipt *collectorPositionReceipt) {
		receipt.InvocationID = invocation
	})
}

func (board *syntheticBoard) writeSignedPayload(t *testing.T, relative string, payload any) fileBinding {
	t.Helper()
	payloadRaw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	envelope := signedEnvelope{
		Schema: "gts-signed-receipt/v1", Payload: payloadRaw,
		PublicKey: base64.StdEncoding.EncodeToString(board.publicKey),
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(board.privateKey, payloadRaw)),
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(board.dir, relative), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return fileBinding{Path: relative, SHA256: hashBytes(raw)}
}

func (board *syntheticBoard) setWindowAttempt(t *testing.T, window, attempt int) {
	t.Helper()
	for index := range board.records {
		record := &board.records[index]
		if record.Window == window && record.ExitClass == "accepted" {
			record.Attempt = attempt
		}
	}
	for position := 1; position <= 4; position++ {
		board.evidence(window, position).Attempt = attempt
		board.rewriteCollectorReceipt(t, window, position, func(receipt *collectorPositionReceipt) {
			receipt.Attempt = attempt
		})
	}
}

func (board *syntheticBoard) insertRetryRejection(t *testing.T, window int) {
	t.Helper()
	acceptedIndex := -1
	for index := range board.records {
		if board.records[index].Window == window && board.records[index].ExitClass == "accepted" {
			acceptedIndex = index
			break
		}
	}
	if acceptedIndex < 0 {
		t.Fatalf("no accepted synthetic record for window %d", window)
	}
	accepted := board.records[acceptedIndex]
	binding := board.writeSignedPayload(t, fmt.Sprintf("rejection-w%02d.json", window), rejectionPayload{
		Schema: "gts-timing-blind-environment-rejection/v3", BoardID: board.manifest.BoardID,
		AuthorityID: board.manifest.Authority.AuthorityID, BootID: board.manifest.Authority.BootID,
		CollectorSHA256: board.manifest.Collector.SHA256, Ordinal: uint64(acceptedIndex + 1),
		Window: window, Attempt: 1, Reason: "cpu_offline", TimingObserved: false,
	})
	rejection := ledgerRecord{
		Window: window, Lane: accepted.Lane, Fixture: accepted.Fixture, Cycle: accepted.Cycle,
		Attempt: 1, Phase: "scheduled",
		StartMonotonicNS: accepted.StartMonotonicNS - 10_000_000_000,
		EndMonotonicNS:   accepted.StartMonotonicNS - 9_000_000_000,
		ExitCode:         75, ExitClass: "retryable_environment", RejectionReceipt: &binding,
	}
	records := make([]ledgerRecord, 0, len(board.records)+1)
	records = append(records, board.records[:acceptedIndex]...)
	records = append(records, rejection)
	records = append(records, board.records[acceptedIndex:]...)
	board.records = records
	board.setWindowAttempt(t, window, 2)
}

// exhaustScheduledWindows replaces the accepted scheduled record for each
// window with three signed retryable rejections (attempts 1-3, each 1s at
// firstStarts[window]+0s/2s/4s) and returns the original position evidence.
// Windows must be in increasing order so rejection ordinals computed from
// the insertion index remain fixed when later windows are inserted after them.
func (board *syntheticBoard) exhaustScheduledWindows(t *testing.T, windows []int, firstStarts map[int]uint64) map[int][]positionEvidence {
	t.Helper()
	originals := make(map[int][]positionEvidence, len(windows))
	for _, window := range windows {
		acceptedIndex := -1
		for index := range board.records {
			if board.records[index].Window == window && board.records[index].ExitClass == "accepted" {
				acceptedIndex = index
				break
			}
		}
		if acceptedIndex < 0 {
			t.Fatalf("no accepted synthetic record for window %d", window)
		}
		accepted := board.records[acceptedIndex]
		originals[window] = append([]positionEvidence(nil), accepted.Positions...)
		firstStart := firstStarts[window]
		if firstStart == 0 {
			t.Fatalf("no rejection start for window %d", window)
		}
		rejections := make([]ledgerRecord, 0, 3)
		for attempt := 1; attempt <= 3; attempt++ {
			binding := board.writeSignedPayload(t, fmt.Sprintf("rejection-w%02d-a%d.json", window, attempt), rejectionPayload{
				Schema: "gts-timing-blind-environment-rejection/v3", BoardID: board.manifest.BoardID,
				AuthorityID: board.manifest.Authority.AuthorityID, BootID: board.manifest.Authority.BootID,
				CollectorSHA256: board.manifest.Collector.SHA256, Ordinal: uint64(acceptedIndex + attempt),
				Window: window, Attempt: attempt, Reason: "cpu_offline", TimingObserved: false,
			})
			start := firstStart + uint64(attempt-1)*2_000_000_000
			rejections = append(rejections, ledgerRecord{
				Window: window, Lane: accepted.Lane, Fixture: accepted.Fixture, Cycle: accepted.Cycle,
				Attempt: attempt, Phase: "scheduled",
				StartMonotonicNS: start, EndMonotonicNS: start + 1_000_000_000,
				ExitCode: 75, ExitClass: "retryable_environment", RejectionReceipt: &binding,
			})
		}
		records := make([]ledgerRecord, 0, len(board.records)+2)
		records = append(records, board.records[:acceptedIndex]...)
		records = append(records, rejections...)
		records = append(records, board.records[acceptedIndex+1:]...)
		board.records = records
	}
	return originals
}

func (board *syntheticBoard) ledgerBytes(t *testing.T) []byte {
	t.Helper()
	previous := zeroHash
	lines := make([]string, len(board.records))
	for index := range board.records {
		board.records[index].Ordinal = uint64(index + 1)
		board.records[index].PredecessorSHA256 = previous
		raw, err := json.Marshal(board.records[index])
		if err != nil {
			t.Fatal(err)
		}
		lines[index] = string(raw)
		previous = hashBytes(raw)
	}
	data := []byte(strings.Join(lines, "\n") + "\n")
	board.manifest.LedgerSeal = board.writeSignedPayload(t, "ledger_seal.json", ledgerSealPayload{
		Schema: "gts-ledger-seal/v3", BoardID: board.manifest.BoardID,
		AuthorityID: board.manifest.Authority.AuthorityID, BootID: board.manifest.Authority.BootID,
		CollectorSHA256: board.manifest.Collector.SHA256, LedgerSHA256: hashBytes(data),
		LedgerTailSHA256: previous, Records: uint64(len(board.records)),
	})
	return data
}

func TestVerifyLedgerRejectsReusedExecution(t *testing.T) {
	t.Run("control unique invocations with identical sample values", func(t *testing.T) {
		for _, mode := range []string{modeProduction, modeAA} {
			board := buildSyntheticBoard(t, mode)
			if _, _, err := verifyLedger(&board.manifest, board.dir, board.ledgerBytes(t)); err != nil {
				t.Fatalf("mode %s control board rejected: %v", mode, err)
			}
		}
	})
	tests := []struct {
		name   string
		mode   string
		want   string
		mutate func(*testing.T, *syntheticBoard)
	}{
		{
			name: "reused within Go positions 1 and 4", mode: modeProduction, want: "invocation",
			mutate: func(t *testing.T, board *syntheticBoard) { board.reuseInvocation(t, 1, 1, 1, 4) },
		},
		{
			name: "reused across cycles", mode: modeProduction, want: "invocation",
			mutate: func(t *testing.T, board *syntheticBoard) { board.reuseInvocation(t, 1, 1, 2, 1) },
		},
		{
			name: "reused across attempts", mode: modeProduction, want: "invocation",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.insertRetryRejection(t, 2)
				board.reuseInvocation(t, 1, 1, 2, 1)
			},
		},
		{
			name: "reused between A/A labels", mode: modeAA, want: "invocation",
			mutate: func(t *testing.T, board *syntheticBoard) { board.reuseInvocation(t, 1, 1, 1, 2) },
		},
		{
			name: "collector receipt reference reused", mode: modeProduction, want: "collector receipt reused for another scheduled execution",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.evidence(1, 4).CollectorReceipt = board.evidence(1, 1).CollectorReceipt
			},
		},
		{
			name: "historical v3 receipt", mode: modeProduction, want: `collector receipt schema "gts-collector-position/v3", want gts-collector-position/v4`,
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) {
					receipt.Schema = "gts-collector-position/v3"
				})
			},
		},
		{
			name: "genuine historical v3 receipt", mode: modeProduction, want: `collector receipt schema "gts-collector-position/v3", want gts-collector-position/v4`,
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) {
					receipt.Schema = "gts-collector-position/v3"
					receipt.BoardID = ""
					receipt.Mode = ""
					receipt.Window = 0
					receipt.Cycle = 0
					receipt.Attempt = 0
					receipt.Position = 0
					receipt.InvocationID = ""
					receipt.ExecutionStartMonotonicNS = 0
					receipt.ExecutionEndMonotonicNS = 0
				})
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			board := buildSyntheticBoard(t, test.mode)
			test.mutate(t, board)
			_, _, err := verifyLedger(&board.manifest, board.dir, board.ledgerBytes(t))
			if err == nil {
				t.Fatal("verifyLedger accepted reused execution evidence")
			}
			if test.want != "" && !strings.Contains(err.Error(), test.want) {
				t.Fatalf("verifyLedger error = %v, want mention of %q", err, test.want)
			}
		})
	}
}

func TestVerifyLedgerRejectsBrokenIntervalAndBinding(t *testing.T) {
	const base = uint64(10_000_000_000)
	tests := []struct {
		name   string
		want   string
		mutate func(*testing.T, *syntheticBoard)
	}{
		{
			name: "execution intervals out of order",
			want: "execution intervals are out of order",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.setPositionInterval(t, 1, 2, base+4_000_000_000, base+5_000_000_000)
				board.setPositionInterval(t, 1, 3, base+2_000_000_000, base+3_000_000_000)
			},
		},
		{
			name: "execution end past window end",
			want: "position execution interval is not contained in its window",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.setPositionInterval(t, 1, 4, base+6_000_000_000, base+10_000_000_000)
			},
		},
		{
			name: "execution interval shorter than sample elapsed",
			want: "collector execution interval does not contain the recorded sample elapsed",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.setPositionInterval(t, 1, 2, base+2_000_000_000, base+2_000_000_000+500_000_000)
			},
		},
		{
			name: "inverted execution interval inside window",
			want: "position execution interval is not contained in its window",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.setPositionInterval(t, 1, 2, base+3_000_000_000, base+2_000_000_000)
			},
		},
		{
			name: "execution start before window start",
			want: "position execution interval is not contained in its window",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.setPositionInterval(t, 1, 1, base-3_000_000_000, base-2_000_000_000)
			},
		},
		{
			name: "consecutive windows overlap in time",
			want: "out of order",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.records[1].StartMonotonicNS = base
				board.records[1].EndMonotonicNS = base + 9_000_000_000
				board.setPositionInterval(t, 2, 1, base+500_000_000, base+1_500_000_000)
				board.setPositionInterval(t, 2, 2, base+2_500_000_000, base+3_500_000_000)
				board.setPositionInterval(t, 2, 3, base+4_500_000_000, base+5_500_000_000)
				board.setPositionInterval(t, 2, 4, base+6_500_000_000, base+7_500_000_000)
			},
		},
		{
			name: "reversed consecutive windows",
			want: "out of order",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.records[1].StartMonotonicNS = 1_000_000_000
				board.records[1].EndMonotonicNS = 9_000_000_000
				board.setPositionInterval(t, 2, 1, 1_000_000_000, 2_000_000_000)
				board.setPositionInterval(t, 2, 2, 3_000_000_000, 4_000_000_000)
				board.setPositionInterval(t, 2, 3, 5_000_000_000, 6_000_000_000)
				board.setPositionInterval(t, 2, 4, 7_000_000_000, 8_000_000_000)
			},
		},
		{
			name: "deferred window overlaps previous record",
			want: "out of order",
			mutate: func(t *testing.T, board *syntheticBoard) {
				originals := board.exhaustScheduledWindows(t, []int{59, 60}, map[int]uint64{
					59: 1_170_000_000_000,
					60: 1_190_000_000_000,
				})
				// Window 59 attempts end at 1175s and window 60 attempts at 1195s;
				// deferred window 59 below starts at 1194.5s, before that end.
				_, lane59, fixture59, cycle59, _ := windowIdentity(59)
				_, lane60, fixture60, cycle60, _ := windowIdentity(60)
				board.records = append(board.records, ledgerRecord{
					Window: 59, Lane: lane59, Fixture: fixture59, Cycle: cycle59, Attempt: 4, Phase: "deferred",
					StartMonotonicNS: 1_194_500_000_000, EndMonotonicNS: 1_203_500_000_000,
					ExitCode: 0, ExitClass: "accepted", Positions: originals[59],
				})
				board.setWindowAttempt(t, 59, 4)
				board.setPositionInterval(t, 59, 1, 1_195_000_000_000, 1_196_000_000_000)
				board.setPositionInterval(t, 59, 2, 1_197_000_000_000, 1_198_000_000_000)
				board.setPositionInterval(t, 59, 3, 1_199_000_000_000, 1_200_000_000_000)
				board.setPositionInterval(t, 59, 4, 1_201_000_000_000, 1_202_000_000_000)
				board.records = append(board.records, ledgerRecord{
					Window: 60, Lane: lane60, Fixture: fixture60, Cycle: cycle60, Attempt: 4, Phase: "deferred",
					StartMonotonicNS: 1_204_000_000_000, EndMonotonicNS: 1_213_000_000_000,
					ExitCode: 0, ExitClass: "accepted", Positions: originals[60],
				})
				board.setWindowAttempt(t, 60, 4)
				board.setPositionInterval(t, 60, 1, 1_204_000_000_000, 1_205_000_000_000)
				board.setPositionInterval(t, 60, 2, 1_206_000_000_000, 1_207_000_000_000)
				board.setPositionInterval(t, 60, 3, 1_208_000_000_000, 1_209_000_000_000)
				board.setPositionInterval(t, 60, 4, 1_210_000_000_000, 1_211_000_000_000)
			},
		},
		{
			name: "evidence board not bound",
			want: "position evidence is not bound to board/mode/window/cycle/attempt",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.evidence(1, 1).BoardID = "other-board"
			},
		},
		{
			name: "evidence mode not bound",
			want: "position evidence is not bound to board/mode/window/cycle/attempt",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.evidence(1, 1).Mode = "other-mode"
			},
		},
		{
			name: "evidence window not bound",
			want: "position evidence is not bound to board/mode/window/cycle/attempt",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.evidence(1, 1).Window = 99
			},
		},
		{
			name: "evidence cycle not bound",
			want: "position evidence is not bound to board/mode/window/cycle/attempt",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.evidence(1, 1).Cycle = 99
			},
		},
		{
			name: "evidence attempt not bound",
			want: "position evidence is not bound to board/mode/window/cycle/attempt",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.evidence(1, 1).Attempt = 99
			},
		},
		{
			name: "receipt board differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.BoardID = "other-board" })
			},
		},
		{
			name: "receipt mode differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.Mode = "other-mode" })
			},
		},
		{
			name: "receipt window differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.Window = 99 })
			},
		},
		{
			name: "receipt cycle differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.Cycle = 99 })
			},
		},
		{
			name: "receipt attempt differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.Attempt = 99 })
			},
		},
		{
			name: "receipt position differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.Position = 99 })
			},
		},
		{
			name: "receipt label differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.Label = "other" })
			},
		},
		{
			name: "receipt implementation differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.Implementation = "c" })
			},
		},
		{
			name: "receipt invocation differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.InvocationID = "inv-other" })
			},
		},
		{
			name: "receipt start differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.ExecutionStartMonotonicNS++ })
			},
		},
		{
			name: "receipt end differs",
			want: "collector receipt and sealed position evidence differ",
			mutate: func(t *testing.T, board *syntheticBoard) {
				board.rewriteCollectorReceipt(t, 1, 1, func(receipt *collectorPositionReceipt) { receipt.ExecutionEndMonotonicNS++ })
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			board := buildSyntheticBoard(t, modeProduction)
			test.mutate(t, board)
			_, _, err := verifyLedger(&board.manifest, board.dir, board.ledgerBytes(t))
			if err == nil {
				t.Fatal("verifyLedger accepted broken interval or binding evidence")
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("verifyLedger error = %v, want mention of %q", err, test.want)
			}
		})
	}
}

func parseDisplayRoot(t *testing.T, displayed string) float64 {
	t.Helper()
	value, err := strconv.ParseFloat(displayed, 64)
	if err != nil {
		t.Fatalf("display root %q does not parse: %v", displayed, err)
	}
	return value
}

func requireRootNear(t *testing.T, displayed string, want float64) {
	t.Helper()
	got := parseDisplayRoot(t, displayed)
	// Documented tolerance: display roots are float64 approximations, unlike
	// the exact big.Rat gate products, so they agree only to 1e-12 relative.
	if math.Abs(got-want) > 1e-12*math.Max(1, want) {
		t.Fatalf("display root = %v (%q), want %v within 1e-12 relative", got, displayed, want)
	}
}

func TestDisplayRootExactPowers(t *testing.T) {
	roots := []*big.Rat{
		big.NewRat(1, 2),
		big.NewRat(1, 1),
		big.NewRat(2, 1),
		big.NewRat(10, 1),
	}
	for _, root := range roots {
		want, _ := root.Float64()
		for _, degree := range []int{10, 40} {
			numerator := new(big.Int).Exp(root.Num(), big.NewInt(int64(degree)), nil)
			denominator := new(big.Int).Exp(root.Denom(), big.NewInt(int64(degree)), nil)
			value := new(big.Rat).SetFrac(numerator, denominator)
			before := new(big.Rat).Set(value)
			displayed := displayRoot(value, degree)
			if value.Cmp(before) != 0 {
				t.Fatalf("displayRoot(root=%s degree=%d) mutated the exact rational", root.RatString(), degree)
			}
			requireRootNear(t, displayed, want)
		}
	}
	if got := displayRoot(big.NewRat(8, 1), 0); got != "0" {
		t.Fatalf("displayRoot with zero degree = %q, want 0", got)
	}
	if got := displayRoot(big.NewRat(0, 1), 10); got != "0" {
		t.Fatalf("displayRoot of zero = %q, want 0", got)
	}
	if got := displayRoot(big.NewRat(-8, 1), 3); got != "0" {
		t.Fatalf("displayRoot of negative = %q, want 0", got)
	}
}

func TestAnalyzeUniformTwoToOne(t *testing.T) {
	// Every Go sample takes twice the elapsed time of every C sample at the
	// same iteration count, so each exact cycle product is 4, each cell
	// product is 4^5=1024 (10th root 2), and each lane product is 1024^4=2^40
	// (40th root 2).
	manifest := &boardManifest{BoardID: "board-uniform", Mode: modeProduction}
	windows := make([]acceptedWindow, 60)
	for index := range windows {
		windows[index].Samples = [4]sample{
			{Implementation: "go", Iterations: 1000, ElapsedNS: 1_500_000_000},
			{Implementation: "c", Iterations: 1000, ElapsedNS: 750_000_000},
			{Implementation: "c", Iterations: 1000, ElapsedNS: 750_000_000},
			{Implementation: "go", Iterations: 1000, ElapsedNS: 1_500_000_000},
		}
	}
	receipt, err := analyze(manifest, windows)
	if err != nil {
		t.Fatalf("analyze uniform board: %v", err)
	}
	if len(receipt.Cells) != 12 || len(receipt.Lanes) != 3 {
		t.Fatalf("receipt has %d cells and %d lanes, want 12 and 3", len(receipt.Cells), len(receipt.Lanes))
	}
	for _, cell := range receipt.Cells {
		if cell.Q.Numerator != "1024" || cell.Q.Denominator != "1" {
			t.Fatalf("cell %s/%s exact product = %s/%s, want 1024/1", cell.Lane, cell.Fixture, cell.Q.Numerator, cell.Q.Denominator)
		}
		requireRootNear(t, cell.Root, 2)
	}
	for _, lane := range receipt.Lanes {
		if lane.Q.Numerator != "1099511627776" || lane.Q.Denominator != "1" {
			t.Fatalf("lane %s exact product = %s/%s, want 2^40/1", lane.Lane, lane.Q.Numerator, lane.Q.Denominator)
		}
		requireRootNear(t, lane.Root, 2)
	}
}
