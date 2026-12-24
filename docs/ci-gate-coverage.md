# CI gate coverage map

## CI tiers

`.github/workflows/ci.yml` has two tiers. The scope job `exhaustive_parity_scope` decides the tier once
(its output `tier`), and each run name starts with `ci [tier: light]` or
`ci [tier: heavy]`.

- **Light tier.** Every pull request, draft or ready, and every push to `main`.
  A manual run with `-f tier=light` also runs
  it. It runs the root suite without the race detector (`draft-correctness`)
  and, in three shards, the tests of every other package without the race
  detector (`packages_no_race`, which takes the `race_packages` lanes through
  `go run ./cmd/citestplan -lane <name>` plus the stable `grammargen` subset).
  Marking a draft ready starts no new run: drafts and ready PRs run the same
  tier.
- **Heavy tier.** The nightly run (03:17 UTC), a manual run
  (`gh workflow run ci.yml --ref <branch> -f tier=heavy`; heavy is the default),
  and a pull request with the label `ci:full`. Adding the label starts a heavy
  run. A heavy run runs every light job except `packages_no_race`, whose tests
  `race_packages` and `grammargen_stable` run with `-race`.
- **Path-scoped jobs, both tiers.** `ccore-equality-cgo` runs in a light run
  when the change touches the certified core or its inputs; the scope step
  lists the paths, and `cmd/citestplan` checks that the list covers every file
  under `internal/ccore/` and every package that `ccore_bind.go` and
  `ccore_scanner.go` import. `parity-cgo-exhaustive` runs whenever the scope
  sets `run_exhaustive`: on every nightly and manual run, and on a pull request
  (light or heavy) that touches the cgo parity gate tests,
  `cgo_harness/go.mod`, the C oracle binding (`cgo_harness/internal/coracle/`),
  `testdata/ccore_certificates.json`, or `internal/ccore/certified/`.
- **Docs-only pull requests** still skip every code job; `build` passes after
  the scope job's file and whitespace checks.
- **The required check** stays `build`. It requires every job that the tier
  expects. A job that the tier leaves out must be skipped, and that skip counts
  as passed. A job skipped for any other reason fails the gate as before.
- **Manual runs** each have a concurrency group of their own, so a light manual
  run cannot cancel the heavy manual run that a release needs.
- **Releases** require a successful heavy-tier manual run on the candidate
  commit: `release.yml` selects it by its run name, and `cmd/releasegate`
  reports the fact `ci_heavy_tier` that `.github/policy/release.arb` requires.
  `v1_edit_sessions` runs only on heavy manual runs. `editor_latency` runs on
  heavy manual runs and on `ci:full` pull requests when the scope check enables
  it. Both skip nightly runs.
- **Nightly failures** open or update one issue, `ci-nightly: heavy tier failed
  on main` (job `nightly_failure_issue`, script
  `.github/scripts/ci_nightly_issue.py`). The next nightly run whose `build`
  passes closes it; a cancelled nightly run changes nothing.
- **Other workflows.** `cliff-report.yml` measures a pull request only when it
  has the label `ci:full`, keeps one run per pull request, and still runs
  nightly and on manual runs. `grammar-receipts.yml` stays on pull requests: it
  is limited to the changed grammars (at most 8) or a 3-grammar smoke set.
  `harness-image.yml` builds the cgo harness image
  fresh on `main` and caches it for the Docker jobs in `ci.yml`; it runs daily
  and when the Dockerfile or the runner script changes, and never on a pull
  request. `repository-hygiene.yml` runs on every pull request.
  `cross-platform-smoke.yml` runs on pull requests that touch
  `internal/grammarpatch/**` or the workflow file
  `.github/workflows/cross-platform-smoke.yml`, besides nightly and manual
  runs. `perf-scan-gate.yml` never ran on pull requests.

In the table, PR means any pull request, push means a push to `main`,
manual run means `workflow_dispatch` (heavy unless
`tier: light`), and nightly means the schedule. Every job except the scope job
and `build` also needs code CI (`run_code_ci`), which a docs-only pull request
turns off. `cmd/citestplan/tiers_test.go` holds the same tier list and fails
when a job has no tier, when a heavy or light-only job lacks its tier test, or
when `build` does not bind a job's result.

| Job id | Tier | Events | In `build` | Other conditions |
|---|---|---|---|---|
| `exhaustive_parity_scope` | both | every run | yes |  |
| `build` | both | every run | is the gate |  |
| `compile` | light | PR, push, manual run, nightly | yes | parts `build`, `guards`, `vet` (no test-compile part: `vet` type-checks every test file); on hosted runners the compile-only steps use `-p=$(nproc)` and staticcheck uses `GOMAXPROCS=$(nproc)`, while self-hosted runners keep the workflow `GOMAXPROCS=2` / `-p=1` limits |
| `admission_route_equality_fuzz` | light | PR, push, manual run, nightly | yes | restores the pinned parity harness image (`restore-admission-harness`), runs two blocking live pinned-C seed/replay verification steps (`cgo_harness/docker/run_admission_fuzz.sh`), then an advisory 45s bounded live fuzz step |
| `parity_report` | light | PR, push, manual run, nightly | yes |  |
| `perf_scan_budget` | light | PR, push, manual run, nightly | yes |  |
| `counter_ledger` | light | PR, push, manual run, nightly | yes | the light tier gates on the one-sided 2% check and prints a `::notice::` when the committed file differs from a fresh measurement; a heavy run fails on any difference (`--stale fail`) |
| `draft-correctness` | light | PR, push, manual run, nightly | yes | runs its suite with `-json` to a `$RUNNER_TEMP` file, then a pass-event step requires a top-level pass for each moved test (see below) |
| `freshness` | light | PR, push, manual run, nightly | yes |  |
| `apidiff` | light | PR, push, manual run, nightly | yes |  |
| `pr_commit_buildability` | light | PR | yes |  |
| `parity-cgo` | light | PR, push, manual run, nightly | yes | a matrix of four shards (`smoke`, `witnesses`, `misc`, `pinned`); each step names its shard in `if: matrix.shard`, so every step runs in exactly one shard, and `build` reads the combined result |
| `packages_no_race` | light only | PR, push, light manual run | yes | a heavy run skips it: race jobs cover the same tests |
| `ccore-equality-cgo` | heavy; light when scoped | every event | yes | light tier: the change touches the certified core |
| `parity-cgo-exhaustive` | both (scoped) | PR, manual run, nightly | yes | the scope sets `run_exhaustive`: always on nightly and manual runs, path-scoped on a PR, never on a push |
| `race_root_shards` | heavy | PR with `ci:full`, manual run, nightly | through `race_root` |  |
| `root_race_plan` | heavy | PR with `ci:full`, manual run, nightly | through `race_root` |  |
| `race_root_isolated` | heavy | PR with `ci:full`, manual run, nightly | through `race_root` |  |
| `race_root` | heavy | PR with `ci:full`, manual run, nightly | yes |  |
| `race_packages` | heavy | PR with `ci:full`, manual run, nightly | yes |  |
| `grammargen_stable` | heavy | PR with `ci:full`, manual run, nightly | yes |  |
| `admission_route_performance_sanity` | heavy | PR with `ci:full`, manual run, nightly | yes |  |
| `oedit_latency_gate_full` | heavy | manual run | no |  |
| `editor_latency` | heavy | PR with `ci:full`, manual run | yes | the scope sets `run_editor_latency` |
| `v1_edit_sessions` | heavy | manual run | yes |  |
| `wasm_cross_build` | heavy | PR with `ci:full`, manual run, nightly | yes | the js leg also runs the js/wasm tests under Node (inner `go test -timeout=6m`) and the npm bundle smoke test |
| `wasm_tinygo_build` | heavy | PR with `ci:full`, manual run, nightly | yes |  |
| `grammar-lock-stamp-receipts-cgo` | heavy | PR with `ci:full`, manual run, nightly | yes |  |
| `ts2go_blob_freshness` | heavy | PR with `ci:full`, manual run, nightly | yes | a source cache miss fetches about 200 pinned grammars |
| `perf-regression` | heavy | PR with `ci:full` | no |  |
| `nightly_failure_issue` | reporting | nightly, after `build` | no | never changes the verdict |
| `census` (`tablebuild-census.yml`) | scheduled | weekly (Monday 06:00 UTC), manual dispatch | no | runs `cgo_harness/docker/tablebuild_census.sh --strict` in the parity container for every grammar of `grammars/languages.lock`; the `misc` shard of `parity-cgo` runs it for eleven of them on every pull request |

### Moved tests and the pass-event check

The duplicate runs that repeated tests already run in full by
`draft-correctness` are gone: the `focused_tests` job, the compile
`Test Compile` part, the `Test route reachability table` build step, the
guards incremental-invariant sessions step, and the route-equality
seed-corpus step. Every moved test now runs in `draft-correctness`, which
runs `. ./internal/engine ./grammars ./grammars/runtime
./roottest/admission ./roottest/bench ./roottest/parse` with no `-run`
filter (so `go test` also runs the fuzz target's seed corpus):

| Moved test | Now runs in |
|---|---|
| `TestIssue454ReconstructedSessionMatrix` (`roottest/parse`) | `draft-correctness` |
| `TestIncrementalInvariantProbeLedger` (`roottest/parse`) | `draft-correctness` |
| `TestIncrementalNoEditAllocations` (`roottest/parse`) | `draft-correctness` |
| `TestRouteReachabilityTable` (`roottest/admission`) | `draft-correctness` |
| `FuzzAdmissionRouteEquality` seeds (`roottest/admission`) | `draft-correctness` |
| `TestReadTableRow` (`internal/engine`) | `draft-correctness` |
| `TestGotoTarget` (`internal/engine`) | `draft-correctness` |
| `TestBuildCcoreSmallTablesSharedOffsetsAndModes` (`internal/engine`) | `draft-correctness` |

`draft-correctness` runs that suite with `-json` (after `-count=1`), teeing
the events to `$RUNNER_TEMP/draft-correctness-go-test.json` and printing
each event's `Output` field live, under `shell: bash` with
`set -euo pipefail`. The next step, `if: ${{ !cancelled() }}`, runs
`.github/scripts/require_test_passes.py --json "$json"` with the eight
`package:Test` names above. The check succeeds only when every name has a
`pass` event with that exact package and that exact top-level test; a skip,
a fail, a missing test, a pass in another package, or a subtest-only pass
fails the step. The script's own contract tests
(`.github/scripts/require_test_passes_test.py`) run as a guards step of the
`compile` job.

The `parity-cgo` step "Lexer and grammar locked-C regressions" has the
per-name version of the same check: each case arm is a space-separated list
of full test names, the `-run` value is built as `^(name1|name2|...)$` from
that list, each grammar's output is teed to
`$RUNNER_TEMP/lexer-regressions-<grammar>.log`, and
`require_test_passes.py --text "$log" $tests` then requires a top-level
`--- PASS:` line for every listed name. Four names that no longer exist
were removed from that loop (`TestAWKDispatchBlockerRoutes`,
`TestAWKDispatchBlockerReceiptDocument`,
`TestYAMLOneBytePrintableEOFAdmissionMatchesLockedC`, and
`TestOCamlCommentEOFLockedCParity`, along with the `awk` grammar). The
`cmd/citestplan -stale-run-names` check now also reads those case arms, so
a rename there is caught before the run as well as by the PASS check
during it.

### New wiring and smoke-shard placement

The CI wiring additions after the tiers were introduced run as follows.
The two steps that used to sit on `parity-cgo`'s `misc` shard — the longest
light-tier job — now run on the `smoke` shard, which has spare time and
already loads the harness image, so they no longer extend the light tier's
critical path:

- **32-bit unsigned bounds** (`compile` guards): `GOARCH=386 CGO_ENABLED=0`
  runs `TestTreeUnsignedBounds` and `TestSourceSliceBoundsUse64BitComparison`
  (`internal/engine`), `TestCaptureListNoneOn32Bit` (`internal/query`), and
  `TestTableLookupRejectsUnrepresentableState` (`internal/ccore`),
  each with a PASS witness.
- **Shell-test wiring guard** (`compile` guards): every tracked `*_test.sh`
  must appear as a `bash <path>` run line in `ci.yml` (the single-line
  `run: bash <path>` form counts too), not merely be mentioned anywhere in
  the file. The allow-list is currently empty. The enumeration is captured
  with `files=$(git ls-files '*_test.sh')` under `set -euo pipefail`, so a
  failed enumeration fails the step and an empty one is an explicit error;
  the step prints the number of tracked shell tests it checked.
- **Runner self-tests** (`compile` guards): the Docker-free shell contracts
  step, `run_grammargen_c_parity.sh --self-test`,
  `cgo_harness/docker/scandiff.sh --self-test`, and
  `run_grammargen_focus_targets.sh --self-test`.
- **`docker_parity` contracts**: the `parity-cgo` smoke shard, inside the
  harness container (`-tags docker_parity`, PASS witness per test), instead
  of the guards leg. Includes `TestExecDockerCallCountCheckerSelfTest`.
- **Scanner differential smoke**: the `parity-cgo` smoke shard, inside the
  harness image, runs `cgo_harness/docker/scandiff.sh python 20000 1`
  (`TestScannerDiff`, 20,000 calls, seed 1). The full 200,000-call gate
  stays manual.
- **Perf-scan full-span classification unit tests**: the `parity-cgo`
  witnesses shard, inside the harness image, runs
  `TestPerfScanFullParseClassificationUnit`,
  `TestPerfScanFullSpanReasonStatesLeadingPaddingRule`, and
  `TestPerfScanFullSpanReasonAllowsPaddingOnlyStart` with a PASS witness
  per test and no sweep corpus.
- **Scanner differential self-tests**: the `parity-cgo` witnesses shard,
  inside the harness image, runs `-run '^TestScandiffSelf'` with tags
  `cgo treesitter_c_parity` (`-count=1 -v -timeout=8m`) and a PASS witness
  for each of its 29 tests.
- **#2032 grammargen tests**: the `parity-cgo` smoke shard, in the harness
  container against the seeded `javascript` reference.
- **Real-corpus tool tests**: the `parity-cgo` smoke shard. All eight
  packages (`cmd/build_real_corpus`, `cmd/real_corpus_extract`,
  `cmd/real_corpus_sources`, `internal/realcorpus`,
  `cmd/go_c_timing_collect`, `cmd/real_corpus_bench_report`,
  `internal/scandiff`, and the cgo-tagged `cmd/corpus_parity`) run inside
  the harness container in a single `run_parity_in_docker.sh --no-build`
  call: `parity-cgo` never installs Go on the runner (no `setup-go` step
  in that job), so the first call's seven packages run inside the
  harness container: four of them moved there from the runner,
  and three (`cmd/go_c_timing_collect`, `cmd/real_corpus_bench_report`,
  `internal/scandiff`) had no CI step before. One container runs two
  `go test` calls (the seven
  packages together, then `cmd/corpus_parity` with
  `-tags 'cgo treesitter_c_parity'`), both with `-v` tee'd to a log, and a
  `require_test_passes.py` witness names one real test per package, plus a
  second (`TestCorpusCommandDeadlineKillsHungProcess`) for
  `cmd/build_real_corpus` (`TestSelectFilesByBucketFillsToTarget`,
  `TestScanCStyleCommentsSkipsStrings`, `TestSelectLanguagesFromLock`,
  `TestFileMatcherAddsCanonicalNamesToRegistryFallback`,
  `TestCollectorPacketProtocol`,
  `TestNestedBenchmarkFailureNamesOnlyLanguage`,
  `TestScannerSignalTableMatchesDriverSignals`,
  `TestNormalizeArtifactMode`), so the step cannot pass as "no test files".
- **FU-108 widening** (full `cmd/parse_gap_report` + `internal/parsegap` +
  `cmd/gts_mismatch` race run) stays on the `misc` shard ("Verify report
  Lua predicates").
- **`wasm_cross_build`** (js leg): runs `./wasm/grammargen/...` and
  `./wasm/runtime/...` under Node with an inner 6m timeout (inside the job's
  10-minute budget) and the npm bundle smoke test. That js leg is the real
  coverage for `wasm/grammargen`; the native race lane's `wasm` filter stays
  `/wasm/runtime$` because the grammargen files are `js && wasm` tagged and
  skipped on native builds.
- The exhaustive selector step "CGo Structural Parity Exhaustive
  (Incremental + GLR)" now PASS-witnesses every name in its selector:
  `TestParityIncrementalParse`, `TestParityEditSession`,
  `TestParityGLRCanaryGo`, `TestParityGLRCanarySet`,
  `TestParityGLRCapPressureTopLanguages`,
  `TestParityGateCoverageRatchet`, `TestParityGateRequiredModeRatchet`,
  `TestIssue454DiffIncrementalLockedC`, and
  `TestGraduatedCHandlesIssue454Edits`.
- **#2060 parity harness tests** (`parity-cgo` smoke shard, "CGo Parity
  Smoke Gate", label `ci-parity-cgo-smoke`): the following tests, added by
  #2060 (merged at `36d24ca30`), are now selected by that step's anchored
  `--run` selector and PASS-witnessed by its
  `require_test_passes.py --text "$RUNNER_TEMP/parity-cgo-smoke.log"` call:
  `TestParityIncrementalD8FaultProbe`,
  `TestParityIncrementalD8WiringSource`, `TestParityCSetupFaultProbe`,
  `TestParityCSetupFaultProbeMarkerRejectsOrganicUndefinedSymbol`,
  `TestParityCSetupFaultProbeWrongStageRejected`,
  `TestParityD8InnerHasErrorDetailNamesPath`,
  `TestParityHighlightCompletionGateWiring`, `TestParityD8ErrorHistory`,
  `TestParitySetupVerdict`, `TestParityCSetupProbeLegVerdict`,
  `TestCompareNodesNilFails`,
  `TestCompareNodesStreamingStopsAtFirstChildMismatch`,
  `TestCompareNodesStreamingMatchesSnapshotMessages`,
  `TestCompareGoNodesStreamingMatchesSnapshotMessages`,
  `TestParityD8DigestsMatchSnapshotDigests`,
  `TestParityGateRequiredModeRatchetTransitiveSelfTest`,
  `TestParityGateRequiredModeRatchet`,
  `TestParityIncrementalD8FaultProbeForcesSerialChild`,
  `TestParityIncrementalD8WiringSourceSelfTest`,
  `TestGraduationTimePassesGradLaunchCandidateTimeChild`,
  `TestIsAcceptedFullSpanCleanGoTreeAcceptsLeadingPadding`,
  `TestIsAcceptedFullSpanCleanGoTreeUnicodePaddingAndRootStartAtOrBefore`,
  `TestCompareGoNodesStreamingStopsAtFirstChildMismatch`,
  `TestLockedCParityTestsImportThroughVerifiedPath`,
  `TestLockedCParityVerifiedImportCheckerSelfTest`,
  `TestGradRecordMatcherChainStartKeepsBijection`,
  `TestCompareDumpsWithNushellErrorOOBLookaheadLeafEnds`, and
  `TestParityPythonIncrementalRepetitionFoldDelete`. The subprocess helpers
  `TestParityIncrementalD8ProbeChild` and
  `TestParityCSetupFaultProbeChild` are deliberately not selected; their
  parents invoke them in child test binaries.
- **EmitC lexer parity** (`grammargen_stable`, heavy tier, step
  "EmitC lexer parity ran (no skips)"): runs
  `go test ./grammargen -run '^TestEmitC' -count=1 -v` without `-race` and
  requires a top-level PASS line for each of 30 named tests through
  `require_test_passes.py`, so a failed, skipped, or missing test fails
  the step.
- **`parity_report -strict`** (`parity_report`, light tier, step
  "Run Parity Report (External Blob Mode)"): runs in external-blob mode
  (`-tags grammar_blobs_external`) with `-strict`, and exits 1 if any
  grammar is unsupported, fails its smoke parse, or is degraded, or if
  the report has no grammars.
- **Contextual-lookahead and length-neutral PASS checks** (`parity-cgo`,
  light tier): the smoke-shard step "JavaScript and TypeScript contextual
  lookahead against locked C" exits 1 when a named test has no
  `--- PASS:` line in its log; the witnesses-shard step
  "Length-neutral scanner locked-C regressions" fails when
  `require_test_passes.py` finds no top-level PASS line for a named
  length-neutral test. Both docker runs in the contextual step are
  followed by a `require_test_passes.py --text "$log"` line naming the
  selected tests: `"${names[@]}"` in the language loop and the two
  JavaScript names after it.
- **Superseded-issue witnesses** (`parity-cgo`, light tier,
  witnesses shard, step "Witnesses of superseded issues against locked
  C"): runs **22** witness entries including `tree-edits`
  (`TestParityTreeEdit`, tags `cgo treesitter_c_parity`: every node after
  `Tree.Edit` against C), admission-split witnesses (`#2118`, `06261ff29`),
  and D8 error-split replay witnesses (`f964e7086`). Each fails when the test
  exits non-zero or prints no `--- PASS:` line.
  The docker output is also teed to
  `$RUNNER_TEMP/superseded-<label>.log` on the host and checked with
  `require_test_passes.py --text` for the entry's test, inside the loop.
- **Named-run pass witnesses**: a step that names tests with a literal
  `-run`/`--run` pattern captures that run's `-v` output in a
  `$RUNNER_TEMP` log and then checks it with
  `require_test_passes.py --text` naming the pattern's plain test names.
  Two tests that can only skip in a step's environment are not named
  there: `TestParityGLRCapPressureTopLanguages` needs exhaustive parity
  mode, so only the exhaustive step names it, and
  `TestHTTPSectionRetirementLockedCorpusCOracleParity` needs
  `GTS_HTTP_LOCKED_CORPUS` to point at a rest.nvim checkout, which no
  workflow provides, so no workflow runs it. A step that
  selects one subtest per grammar must check the subtest's own
  `--- PASS:` line, because Go prints the parent's PASS line even when
  the filter matches no subtest: the
  "Shared skipped-gap recovery and incremental parity" step witnesses
  its four tests (`TestSharedSkippedGapLockedC`,
  `TestSharedSkippedGapInvalidPrefixLockedC`,
  `TestSharedSkippedGapEditSession`, and
  `TestSharedSkippedGapEditSessionProfiled`) and also checks each
  grammar's subtest line, and the
  "Skipped EOF recovery and padding against locked C" step does the
  same for its one test, `TestRecoverySkippedEOFMatchesLockedC`.
  "Root Package Isolated Race Gate (${{ matrix.target }})" takes its
  test name from the matrix and checks that name with
  `require_test_passes.py --json`. The steps that take their test
  pattern from a variable do not name their tests, so they check with
  `--min-passes 1` that at least one top-level test passed: "Root
  Package Race Tests, Examples, and Fuzz Targets (shard
  ${{ matrix.shard }} of 5)" in `race_root_shards`, for the root
  package run and for the shard run, and "Non-root Race Tests
  (${{ matrix.name }})" in `race_packages`, for the five `grammars-*`
  lanes, which set a test filter. That step also fails when its lane
  has no packages, as the light tier's `packages_no_race` step does, and
  the `grammars-other` lane selects examples and fuzz targets as well as
  the tests the other four ranges leave out. The race jobs run only in
  the heavy tier, so `TestRaceStepsRequirePasses` and
  `TestRacePackagesStepRequiresAPass` in `cmd/citestplan` pin these
  checks on every pull request; the second runs the `race_packages`
  step with a stub `go` command in passing and failing cases, and
  `TestPackagesNoRaceFailsAnEmptyLane` runs the `packages_no_race`
  step with a lane that has no packages.
  The two prefix
  patterns (`^TestEmitC` and `^TestScandiffSelf`) keep their existing
  witnesses, which name every current declaration with that prefix.

## Harness image: build once, cache, retry

`harness-image.yml` builds the cgo harness image on `main`: daily at 02:45
UTC, on a push to `main` that changes `cgo_harness/docker/Dockerfile`,
`cgo_harness/docker/run_parity_in_docker.sh` or the workflow, and on manual
dispatch. It never runs on a pull request. It saves the image in the Actions
cache under `cgo-harness-image-<recipe digest>-<date>-<run id>` and then
deletes the older entries for the same ref. When a scheduled build fails, it
opens or updates the issue `Nightly harness image build failed`.

The six main Docker jobs in `ci.yml` (`editor_latency`, `ts2go_blob_freshness`,
`grammar-lock-stamp-receipts-cgo`, `ccore-equality-cgo`, `parity-cgo` and
`parity-cgo-exhaustive`) restore the newest cache entry for the current
recipe digest and load it; `admission_route_equality_fuzz` and
`v1_edit_sessions` also restore the parity harness image via
`./.github/actions/restore-admission-harness`. If no entry exists or the load fails, the job
builds the image. `parity-cgo` and `parity-cgo-exhaustive` build once with
`run_parity_in_docker.sh --build-only` and pass `--no-build` on every later
call.

`run_parity_in_docker.sh --print-recipe-digest` prints the recipe digest
(the Dockerfile, the fixed build arguments and the host architecture).
`docker build` labels the image `org.gotreesitter.harness-recipe=<digest>`,
and the script skips the build only when an existing image carries the same
label and the Dockerfile has no instruction that the digest cannot cover. A
failed `docker build` is retried only for a known network failure, up to
three attempts, after waits of 10 s and 30 s.
`GTS_DOCKER_BUILD_RETRY_BACKOFFS` overrides the two waits when it holds
exactly two non-negative integers; any other value falls back to `10 30`.

Every action that a workflow in `.github/workflows/` uses is pinned to a
full commit SHA.

## Pinned-C query tests

Every `cgo_harness` step in `ci.yml` passes a fixed `-run` list, so a cgo test
runs only where a step names it. The smoke step of the `parity-cgo` job (light
tier: every pull request and push, and manual and nightly runs) runs the tests
that compare query results with pinned C:

| Test | What it checks |
|---|---|
| `TestQueryCorpus` | Every record of `internal/query/testdata/cases.jsonl` (258 cases in 8 languages) against pinned C. It also checks that the corpus holds every guard case and every semantics case. |
| `TestParityQueryMatchOrderGuard` | The ordered matches of the 31 guard cases equal pinned C (0 known differences). |
| `TestParityQueryNextCaptureOrder` | The public `NextCapture` stream equals pinned C's `ts_query_cursor_next_capture` stream, unsorted, on 12 cases. |
| `TestParityQueryAPI` | `Query` equals pinned C for the highlight and tags queries that gotreesitter ships, from the compiled steps to the matches and captures: 16 languages here, all 206 in the highlight step of `parity-cgo-exhaustive`. |
| `TestParityQueryPointRangeEmptyNodeBoundaries` | Capture streams and match sets at empty-node range boundaries equal pinned C. |
| `TestParityQuerySemantics` | The 107 query-semantics cases (104 agree, 3 known differences skip). |
| `TestParityQueryExactKeywordStringPatterns`, `TestParityQueryExactAlternationResults`, `TestParityQueryExactJavaScriptEcosystemPatterns`, `TestParityQueryExactMissing`, `TestParityQueryQuoteLedSiblings` | The captures of single patterns equal pinned C: quoted tokens, alternations, `MISSING`, anchored siblings. |
| `TestQueryEngineParityCorpus1`, `TestQueryEngineParityKnownDifferences`, `TestQueryEngineParitySchemeHighlight`, `TestQueryEngineParityLimits`, `TestQueryEngineParityFieldConstraints` | The matches of the query engine equal pinned C in order, with match limits, ranges and field constraints. |

These tests add five grammars to the smoke step: json, hare, luau, prolog and squirrel.

`internal/query` and the pure-Go tier `TestQueryCorpusCurrentMatcher`
(`roottest/query`) run in the `query` race lane: in `packages_no_race`
(light tier) and in `race_packages` (heavy tier).

## Tree cursor and node lookups against pinned C

The smoke step of `parity-cgo` runs two tests on 17 languages. Each uses a sample, the sample
with one byte less, and a tree that was edited but not parsed again.

- `TestParityTreeCursor` makes random moves with `TreeCursor` and checks the node, field, depth,
  child index and number of the node after each move. It also uses long files and roots with an
  offset. The reference is C's tree, read with C's cursor from the first child forward: C's move
  to the previous sibling can name the wrong field, and its move to a byte or point can miss a
  child.
- `TestParityDescendantLookups` compares the smallest node at a range of bytes or points, and the
  lookups that go from a node to one near it: siblings, children by byte or by field number, field
  names, the number of nodes below, and the child that a deeper node lies in.

The same step runs `TestQueryEngineParityLimits`, which gives the query cursor random byte, point
and containing ranges in the same 17 languages, and `TestIncludedRangesGoRootParity`, which
compares the included ranges that a Go tree keeps, also after edits.

## Symbol names against pinned C

`TestParitySymbolNames` compares the name of each symbol, and whether it is
visible and named, with pinned C. The smoke step of `parity-cgo` compares the 12
smoke languages, Dart, Hack and Kotlin. The fresh step of `parity-cgo-exhaustive`
compares all 206 languages.

`TestParityNodeSymbols` runs in the same two steps. In every node of two samples per
language it compares `Node.Symbol`, `Node.GrammarSymbol`, `Node.ParseState` and
`Node.NextParseState` with C's functions, and it looks up every name of a grammar with
`Language.SymbolForName`. For the state before each node it compares the list of a
`LookaheadIterator`, and `Language.NextState` with every symbol of the language.

`TestParityInjections` runs in the same two steps. It compares embedded documents that consist
of many ranges, such as the HTML of an ERB file, with those of C: for a template of ERB, PHP,
Liquid and EEx each, and for random changes to them (40 in the smoke step, 600 in the exhaustive
one).

`TestParityQueryExactTop50Generated` needs the C grammars of the top 50
languages. It runs in the highlight step of `parity-cgo-exhaustive`, which
builds all grammars.