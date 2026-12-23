## Working in gotreesitter

This file is for everyone who changes this repository: contributors, coding agents, and reviewers. It says how to make a change safely, what a pull request (PR) must show, and what to ask a maintainer before you do it.
[CONTRIBUTING.md](CONTRIBUTING.md) covers setup and first steps. [docs/repository-map.md](docs/repository-map.md) says where things live.

gotreesitter is a tree-sitter runtime in pure Go, with no CGo. It loads the same grammars as the C runtime and aims for the same trees. One engine serves every grammar: `internal/ccore`, reached through the adapters in `internal/engine` (`ccore_bind.go`, `ccore_scanner.go`); scanner-facing types live in the leaf package `internal/scanner`.
Put new engine work in `internal/ccore`, and new engine code in `internal/` (D9). [docs/v1-design.md](docs/v1-design.md) holds the gates that engine work must pass. Put status in PRs, not in this file.
Contributors use `rg` and direct source reads, sign their commits, and put their results in the PR body; maintainers archive raw evidence as section 9 describes. The correctness and performance requirements apply to everyone.

### Rules that always hold

- For parser performance changes, pass focused correctness and pinned-C parity checks before collecting performance evidence, both before and after the change. When you change GLR/incremental logic, validate parity first, then validate performance.
- Keep correctness gating separate from performance gating.
- Add no language-name comparisons in engine files (D6). `cmd/v1guard` checks this; run it as "Before you push" shows.
- Do not add root Go files. The root holds the generated facade (`go run ./cmd/facadegen -write` regenerates it; `go run ./cmd/facadegen -check` verifies it) and three test files. `cmd/v1layout` fails when the root holds more than `rootBudget` (12) Go files. Run `go run ./cmd/v1layout -base <base>` with the PR base. A structural move must refresh the snapshots with `go run ./cmd/v1layout -write` in the same PR.
- Follow [D8](docs/v1-design.md#rules) for incremental and fresh comparisons. Use a fresh parse wherever the applicable incremental invariant remains unproven.
- Check deterministic counters before randomized timing (D10). Work counters must not rise; reuse counters must not fall.
- Put before-and-after counters in every engine PR body. Apply the design's 2% ledger threshold.
- Do not suppress a failing gate, a required check, or a required signature to make a PR pass. Follow only the exception processes that the governing policy allows, and record their approval and scope.
- Keep evidence out of the repository (section 9).

Run the invariant gate for every language that an engine PR can affect:

- Each edit-session step meets the applicable D8 comparison for clean or error trees.
- An `ERROR` root implies `HasError()`.
- The root covers the input, or the stop reason explains the gap.
- A reparse without edits allocates nothing.

The gate runs each edit session twice, with local reparses switched off and as shipped. It replays error-tree differences on the same edit history in pinned C. Hurl needs the 0.27.1 generator from the parity image. Mount it read-only alongside the source and use an empty evidence directory outside the checkout.

```bash
generators=$(mktemp -d)
parity_image=$(bash cgo_harness/docker/verified_parity_image.sh)
docker run --rm --network none --user "$(id -u):$(id -g)" \
  -v "$generators:/out" "$parity_image" cp -R /opt/tree-sitter-cli/0.27.1 /out/
docker run --rm --memory 4g --memory-swap 4g --cpus 2 -e GOMAXPROCS=1 -e GOMEMLIMIT=3GiB \
  -v "$PWD:/workspace:ro" -v "<empty-dir>:/evidence" -v "$generators:/opt/tree-sitter-cli:ro" \
  golang@sha256:3b4a11519ad929d1e1d261a12cff056f0c85b735253d7d861346b9c6f8b36437 \
  bash /workspace/scripts/run_v1_invariant_sessions.sh /evidence
```

CI runs the same script, image and limits, plus cache mounts and the source SHA, in the heavy-tier manual run (`v1_edit_sessions`).

#### Lanes

Keep one active PR per lane:

- Core: `internal/ccore`, `internal/engine` (including the adapters `ccore_bind.go` and `ccore_scanner.go`), `internal/scanner`, and the generated root facade (`cmd/facadegen`).
- Grammars: `grammargen`, `cmd/ts2go`, grammar blobs, and scanner ports.

PRs that change only certificate records, the design's allowlist (`testdata/ccore_certificates.json` and the generated `internal/ccore/certified/gen.go`), do not occupy the core lane.

### Before you push: the checks that fail a PR

Run the row that applies to your change. Read section 6 (Host safety) first: run repository-wide builds, vets and tests only in Docker. Commands run from the repository root unless they say otherwise. Replace angle-bracket placeholders before you run a command. Keep `|` out of table commands: a table cell needs `\|`, and a reader who copies the raw file gets a different command.

| Check | Command | When it applies |
| --- | --- | --- |
| Vet | `go vet ./<package>` for each package you change, or in Docker: `bash cgo_harness/docker/run_parity_in_docker.sh -- "cd /workspace && go vet ./..."` | Every code PR. CI runs `go vet ./...` (compile job, vet part); use Docker for the full sweep (see section 6). |
| Staticcheck | `go run honnef.co/go/tools/cmd/staticcheck@v0.6.1 -checks 'SA4000,SA4003,SA5011,SA4006,SA4009,SA1019' . ./internal/... ./grammargen/ ./grammars/ ./cmd/... ./roottest/admission ./roottest/bench ./roottest/parse ./roottest/query ./overlay/... ./grep/... ./taproot/... ./corpuscheck/...` | Every code PR. CI installs staticcheck v0.6.1 and fails on these checks, test files included. The run loads most of the repository; on a small machine, run it inside `bash cgo_harness/docker/run_parity_in_docker.sh -- "cd /workspace && <command>"` (section 6). |
| Root facade | `GOWORK=off go test ./cmd/facadegen -count=1 && GOWORK=off go run ./cmd/facadegen -check` | Every code PR. Regenerate with `-write` after changing an exported `internal/engine` or `internal/scanner` type. |
| v1guard and v1layout | `git fetch --no-tags origin main && GOWORK=off go test ./cmd/v1guard ./cmd/v1layout -count=1 && GOWORK=off go run ./cmd/v1guard -base FETCH_HEAD && GOWORK=off go run ./cmd/v1layout -base FETCH_HEAD` | Every code PR. CI runs the same tools and tests with `FETCH_HEAD` from a fetch of `main`. |
| citestplan | `go test ./cmd/citestplan -count=1 && go run ./cmd/citestplan && go run ./cmd/citestplan -stale-run-names` | Every code PR. Its tests check `ci.yml` tiers and build-gate bindings, and that the core scope pattern covers every file under `internal/ccore/` and every import of `internal/engine/ccore_bind.go` and `ccore_scanner.go`. `citestplan` runs `go list -race`, so it needs a C toolchain; without one, rely on CI's `compile` job. |
| Repository hygiene and evidence paths | `bash scripts/repository_hygiene_test.sh` and, after committing, `bash scripts/check_evidence_paths.sh "$(git merge-base origin/main HEAD)"` | Every PR. The hygiene test also fails on tracked paths under `docs/perf/`, `docs/performance/`, `docs/benchmarks/`, `cgo_harness/perf_scan/evidence/`, `cgo_harness/perf_scan/out/` and `harness_out/`. |
| Shell tests wired into `ci.yml` | `for f in $(git ls-files '*_test.sh'); do if ! grep -Eq "^[[:space:]]*(run:[[:space:]]+)?bash[[:space:]]+$f([[:space:]].*)?\$" .github/workflows/ci.yml; then echo "not wired: $f"; fi; done` | When you add or change a tracked `*_test.sh`: it must be run by a `bash <path>` line in `.github/workflows/ci.yml`. |
| Incremental invariant ledger | `git fetch origin main && python3 scripts/check_incremental_invariant_ledger.py origin/main` | Every code PR. The script rejects any increase in `testdata/incremental_invariant_ledger.json`. |
| Counter ledger | `GOWORK=off go test ./cmd/perfcounterledger -count=1 && GOMAXPROCS=1 GOWORK=off go run ./cmd/perfcounterledger --stale fail` | Every code PR (CI job `counter_ledger`: the light tier fails on a counter that gets worse by more than 2%; the heavy tier, `--stale fail`, fails on any difference from the committed file). After an improvement, refresh `internal/benchfixtures/counter_ledger.json` with `GOMAXPROCS=1 GOWORK=off go run ./cmd/perfcounterledger --write --langs all` and put the diff in the PR body. A refresh that records a work-counter rise or a reuse-counter fall changes rows in the guarded direction, so R3 governs it: ask a maintainer first. |
| cgo tests in `cgo_harness` | `bash cgo_harness/docker/run_parity_in_docker.sh --label ci-superseded-<label> --memory 4g --gomemlimit 3GiB --cpus 1 --goflags -p=1 --test-parallel 1 --timeout 10m -- "cd /workspace/cgo_harness && go test . -tags 'cgo treesitter_c_parity' -run '^<TestName>\$' -count=1 -v -timeout 10m"` | When you add a test under `cgo_harness`: it runs in CI only after you add its name to a `--run` regex or the witness list in `.github/workflows/ci.yml`. Add `gts_ccore_test_certify` to the tags for certified-core tests. |
| Generated-file freshness | `go run ./cmd/gen_linguist -manifest grammars/languages.manifest -languages-yml grammars/languages.yml -out grammars/linguist_gen.go && git diff --exit-code grammars/linguist_gen.go && go run ./cmd/gen_subset_blob_embeds -check && go run ./cmd/gen_grammar_packages -check && go run ./cmd/gen_license_notices -check && bash scripts/check_generated_ownership.sh` | Every code PR (CI `freshness` job). It also runs `TestGrammargenOwnedBlobsAreReproducible`. |
| Build variants | `bash cgo_harness/docker/run_parity_in_docker.sh -- "cd /workspace && go build ./... && go build -tags gotreesitter_no_copyleft ./..."`, then `go test ./grammars/ -tags gotreesitter_no_copyleft -run '^TestCopyleft' -count=1` and `bash scripts/subset_build_sweep.sh` | Every code PR. CI runs these builds, the subset sweep, and the `TestCopyleft` tests with `grammar_set_core` and `grammar_blobs_external` too; run the full builds in Docker (see section 6). |
| Public API | `go run golang.org/x/exp/cmd/apidiff@v0.0.0-20260811152304-ee035b5b010f -incompatible <old.export> <new.export>`, with exports written by `-w` from `git archive <latest vX.Y.Z tag>` and from the work tree | When the public API of package `gotreesitter` changes. List an intended break in `.github/apidiff-accepted-breaks.txt` (exact apidiff line, PR, upgrade note, tab-separated). |
| Every commit builds | `orig=$(git rev-parse --abbrev-ref HEAD); for c in $(git rev-list --reverse origin/main..HEAD); do git checkout -q --detach "$c"; if ! bash cgo_harness/docker/run_parity_in_docker.sh -- 'cd /workspace && go build ./...'; then echo "does not build: $c"; break; fi; done; git checkout -q "$orig"` | Every code PR. Start on your branch with a clean working tree. CI builds every commit in `base..head`; it skips the sweep, with a warning, when the PR has more than 50 commits. |
| Remaining guards steps | `bash .github/scripts/editor_latency_scope_test.sh && bash .github/scripts/editor_latency_legs_test.sh && bash scripts/run_randomized_benchmarks_test.sh && bash scripts/run_primary_go_suite_test.sh && bash cgo_harness/pure_c/go_driver_test.sh && bash cgo_harness/pure_c/run_canonical_go_full_parse_test.sh && bash cgo_harness/docker/run_parity_in_docker_label_test.sh && bash cgo_harness/docker/tablebuild_census_test.sh && bash cgo_harness/docker/ownership_fixup_pipeline_test.sh && bash cgo_harness/docker/run_parity_in_docker_test.sh && bash cgo_harness/docker/run_parse_gap_report_test.sh && bash cgo_harness/grammar_receipts/run_one_in_docker_test.sh && bash cgo_harness/docker/run_grammargen_c_parity.sh --self-test && bash cgo_harness/docker/scandiff.sh --self-test && bash cgo_harness/docker/run_grammargen_focus_targets.sh --self-test && GOARCH=386 CGO_ENABLED=0 go test ./internal/engine -run '^TestTreeUnsignedBounds$' -count=1 && GOARCH=386 CGO_ENABLED=0 go test ./internal/engine -run '^TestSourceSliceBoundsUse64BitComparison$' -count=1 && GOARCH=386 CGO_ENABLED=0 go test ./internal/query -run '^TestCaptureListNoneOn32Bit$' -count=1 && GOARCH=386 CGO_ENABLED=0 go test ./internal/ccore -run '^TestTableLookupRejectsUnrepresentableState$' -count=1 && python3 scripts/benchfixture_corpus.py verify --role sample && GOWORK=off go run ./cmd/benchfixturehash && python3 .github/scripts/require_test_passes_test.py && python3 .github/scripts/fuzz_issues_test.py && GOMAXPROCS=1 go test ./grammargen -run '^TestBuildLexDFAPreservesLongerPreferredTokenAfterImmediateAccept$' -count=1 -timeout=2m && GOMAXPROCS=1 go test ./grammargen -run '^TestNormalizeNamedImmediateTokenKeepsAuthoredPrecedence$' -count=1 -timeout=2m && GOMAXPROCS=1 go test ./grammargen -run '^TestResolveActionConflictVisibleLoweredRepeatBodyAssociativity$' -count=1 -timeout=2m && GOMAXPROCS=1 go test ./grammargen -run '^TestSupertypeMapUsesPublicAlias$' -count=1 -timeout=2m && GOMAXPROCS=1 go test ./grammargen -run '^TestSupertypeMapDeduplicatesPublicAliases$' -count=1 -timeout=2m && GOWORK=off go test ./cmd/grammardashboard -count=1 && go run ./cmd/grammardashboard -check` | Every code PR. These are the remaining steps in CI's guards part. |
| Parity report and perf scan budget | `GOTREESITTER_GRAMMAR_BLOB_DIR=grammars/grammar_blobs go run -tags grammar_blobs_external ./cmd/parity_report -strict` and `cd cgo_harness && GOWORK=off go test ./cmd/perf_scan_budget ./cmd/perf_scan_status -count=1 && GOWORK=off go run ./cmd/perf_scan_budget -budget perf_scan/perf_ratio_budgets.json` | Every code PR. Both are light-tier jobs that `build` requires. |

`build` also requires light-tier jobs that need Docker or a long run, so CI runs them for you: `packages_no_race`, `correctness (no race)` (`draft-correctness`), `admission_route_equality_fuzz`, `parity-cgo` (a smoke set against pinned C), when the change touches the core, `ccore-equality-cgo` (run its lanes locally with the core preset in section 7), and, when the scope sets `run_exhaustive` (every nightly and manual run, and a pull request that touches its paths), `parity-cgo-exhaustive`.

### Kinds of change, and when each is done

| Change | Where | Done when |
| --- | --- | --- |
| Core engine | `internal/ccore`, `internal/engine` (`ccore_bind.go`, `ccore_scanner.go`), `internal/scanner` | The core preset (section 7) passes, including the package tests with `-race`. Counters follow section "Rules that always hold". |
| Scanner port | scanner files under `grammars/` (`grammars/*_scanner*.go`, `grammars/runtime/`, `grammars/internal/`) | The port does what the pinned C scanner does, and a comment cites the C `file:line`. A test without cgo pins the behaviour. The grammar's parity suite does not regress. |
| Grammar generation | `grammargen`, `cmd/ts2go`, grammar blobs | The smallest Docker regression test passes, and so do the one-language real-corpus and C parity focus targets that cover the change. The PR states any unsupported target and anything not verified. No blob changes unless the PR says why. |
| Graduation | `testdata/ccore_certificates.json`, `internal/ccore/certified/gen.go` | Certify a new or changed grammar blob only after the [graduation gate](docs/v1-design.md#graduation-gate-one-language) passes: add or update its record in `testdata/ccore_certificates.json`, run `go run ./cmd/ccorecert`, and put the results in the PR body for each grammar. |
| Documentation | `docs/`, root `*.md` | After you commit, `bash scripts/check_evidence_paths.sh "$(git merge-base origin/main HEAD)"` passes, and the PR's `evidence paths` check passes in CI. Each claim has a source a reader can check. |
| Release | `CHANGELOG.md`, `README.md` | Section 12. |

Facts that a first change often misses:

- A core change follows the function of the pinned C tree-sitter 0.27.1 runtime that it corresponds to, and cites `C/<file>:<line>` in the function comment. `internal/ccore` imports only the standard library.
- In a Go scanner, index `validSymbols` by external-token index, but pass `lang.ExternalSymbols[i]` to `SetResultSymbol`: the result takes a language symbol ID. See [docs/external-scanners.md](docs/external-scanners.md).
- A scanner port must preserve the pinned C scanner's behaviour and its decisions about when two states are equal. Reuse checkpoints must encode all state that can affect later scans and restore it exactly. When the complete state cannot be represented, save what the C scanner saves and report it through `CheckpointIncomplete() bool`.
- `internal/ccore` governs external-scanner incremental reuse through `testdata/ccore_certificates.json`. When a scanner payload reports `CheckpointIncomplete() bool`, the core goes on with what was saved, as C does, and a reparse from a tree without an error to a tree without an error becomes a fresh parse (D8). (`UsesExternalScannerCheckpoints` is only read by `cmd/scannercert`, and `SupportsIncrementalReuse` is only read on `TokenSource`.) Keep uncertified configurations on the fresh-parse fallback.
- Before you regenerate a shipped blob, check who owns it and its recipe (`grammars/grammar_ownership.go`, [docs/grammar-ownership.md](docs/grammar-ownership.md)). A blob that `grammargen` owns is built with `cmd/grammargen` from the documented recipe, including its LR-splitting setting, and must pass its case of `TestGrammargenOwnedBlobsAreReproducible`.

### What a PR must show

1. What changed and why, in the first lines.
2. Testing: each command and its result. For a regression fix, verify that the regression test fails on the base commit and passes with the fix; report both results.
3. Evidence: numbers with their source. An engine PR gives counters before and after.
4. Risk, and what was not verified.
5. Signed commits, a branch that is up to date with `main`, the `build` check green on the exact head, one approving review, and every review conversation resolved.

Reviewers check the same five points. Review the claim against the code, not against the PR text.

### Ask a maintainer first

Do not decide these yourself.

- An exception to the counter ledger (R3, [v1 design](docs/v1-design.md#r3-counter-ledger-changes)). Agents never approve one.
- Recording a known difference from C for a grammar. It requires proof that the grammar cannot graduate, a witness, the blocking mechanism, an explanation of why no generic mechanism serves it, and the repository owner's approval. A known difference does not authorize intentional divergence from C.
- Publishing a release ([docs/releasing.md](docs/releasing.md)).
- Changing a gate in the v1 design.

### 6) Host safety

- Do not run repository-wide `go test ./...`, `go test ./... -race`, or `go build ./...` on the host. Broad host sweeps can OOM developer machines and make attribution harder.
- For heavy correctness, parity, or race coverage, use Docker isolation only and keep runs to one language/grammar at a time.
- Prefer reproducible runs over ad-hoc spot checks.
- When chasing an OOM, keep narrowing the workload until one language and one suite remain.
- Use `rg` to search; scope a search to the smallest useful path.

#### Correctness gate

Run these before and after a performance change (rule in "Rules that always hold"):

- Focused package/unit tests inside Docker, scoped with `-run` whenever possible.
- Parity-focused Docker suites under `cgo_harness`.
- For a change to `internal/ccore`, `internal/engine`, `internal/scanner`, or `cmd/facadegen`: the core preset (section 7).

### 7) Gate Presets

The commands below contain placeholders; do not type the angle brackets. Replace `TestName` with the name of an existing regression test, and confirm that it ran.
Replace `<grammar>` with a name that `bash cgo_harness/docker/run_single_grammar_parity.sh --list` prints; that runner uses the names `c_lang` and `go_lang`. Replace `<language>` with a target that the focus runner supports; it accepts `c`, and `go` is not a supported target. Fortran supports the real-corpus mode only.

Correctness preset:
- `bash cgo_harness/docker/run_parity_in_docker.sh -- "cd /workspace && go test ./grammargen -run '^TestName$' -count=1"` for the smallest regression that covers the change
- `bash cgo_harness/docker/run_single_grammar_parity.sh <grammar>`
- `bash cgo_harness/docker/run_grammargen_focus_targets.sh --mode real-corpus --langs <language>`
- `bash cgo_harness/docker/run_grammargen_focus_targets.sh --mode cgo --langs <language>`

Core preset, for `internal/ccore`, `internal/engine`, `internal/scanner`, and `cmd/facadegen`:
- Run the equality lane of each supported language that the change can affect, one container per language. This JSON example runs as written; replace `json` in both places with `python`, `c`, or `typescript` as needed:
  `bash cgo_harness/docker/run_parity_in_docker.sh --label ccore-json --wall-timeout 45m -- "bash /workspace/cgo_harness/docker/ccore_equality.sh json"`
  The script compares parse traces line by line, visible-tree digests, and subtree-record hashes with pinned C. Comparisons for the languages other than JSON normalize the spelling of symbol names. It runs incremental chains for JSON, Python, TypeScript, and the C edit session. It also checks the core's table lookups against `internal/engine`'s, scanner isolation, and the JSON goldens. The CI job `ccore-equality-cgo` runs all four languages.
- `bash cgo_harness/docker/ccore_equality.sh --self-test` proves that a skipped or misspelled test fails the script.
- `bash cgo_harness/docker/run_parity_in_docker.sh -- "cd /workspace && go test -race ./internal/ccore/... -count=1 -timeout=10m"` runs the core's package tests with the race detector.
- `v1guard`, `v1layout`, `citestplan`, and `facadegen`: use the commands in "Before you push: the checks that fail a PR".

The `editor_latency` job runs only in the heavy CI tier, for a PR with the label `ci:full` or a manual run; the nightly run skips it (see the job's `if:` in `.github/workflows/ci.yml`). In those runs it always runs unless the file `.github/ccore-unrouted` exists; then the PR base's copy of `.github/scripts/editor_latency_scope.sh` decides.

Race preset:
- CI or dedicated-container only.

Perf preset:
- `bash scripts/run_randomized_benchmarks.sh --output /tmp/gotreesitter-bench.txt`

### 8) Performance loop and metrics

Use this loop for optimization work:
1. Baseline with stable settings.
2. Make one focused change.
3. Pass correctness and invariant gates, then compare deterministic counters.
4. Re-run the same randomized benchmarks and compare results with `benchstat`.
5. Apply the [v1 hard gates and ratchets](docs/v1-design.md#performance-gate-one-language). Record directional regressions and their tradeoffs.

Stable settings:
- `GOMAXPROCS=1`
- `-count=1` per process
- one process per explicit shuffle seed
- 20 shuffle seeds by default
- `-benchtime=750ms`
- `-benchmem`

Use `scripts/run_randomized_benchmarks.sh` for every before-and-after comparison. Do not use a fixed-order benchmark run as comparison evidence.

Primary bench trio:
- `BenchmarkGoParseFullDFA`
- `BenchmarkGoParseIncrementalSingleByteEditDFA`
- `BenchmarkGoParseIncrementalNoEditDFA`

The trio parses Go through the public parser, which serves every grammar on `internal/ccore`. A grammar without a certificate record gets fresh reparses for incremental edits, so when you benchmark another grammar, name it and say whether it is certified. The trio lives in `./roottest/bench`, and CI runs it with `--primary-go-suite --package ./roottest/bench --tags ''`.
To measure the core alone, select the `BenchmarkCcore` benchmarks in the `cgo_harness` module, set `CCORE_LANG`, use the tags `cgo treesitter_c_parity`, and run through the randomized driver inside Docker.

Metrics and targets. Track at minimum:
- `ns/op`
- `B/op`
- `allocs/op`
- Max RSS on large-file runs (`/usr/bin/time -v`)

Release-blocking performance safety requirements:
- Do not permit a crash, an out-of-memory failure, or runaway memory retention.
- Preserve the parser memory-budget contracts.
- Complete the benchmark suite and publish reproducible evidence (in the PR body and the `evidence` release; see section 9).

Attribution for incremental hot path — when profiling incremental edits, split attribution into:
- `Tree.Edit(edit)`
- reuse-cursor/reuse-selection work
- reparse/rebuild work

Use profiled runs to decide whether the next win comes from:
- reuse/invalidation scope,
- GLR/recovery/materialization cost,
- or allocator sizing/retention.

### 9) Commits and evidence

Commit discipline:
- Keep commits scoped and bisectable.
- Drop scratch/debug artifacts before commit.
- Sign every commit; the repository requires verified signatures. Use squash merges when landing PRs on `main`.

Replace `<file>` in the upload command below with the path of the local file.

#### Evidence stays out of the repository

Do not commit receipts, screens, censuses, certificates, raw logs, profiles, or benchmark archives.

1. Put the numbers and the verdict in the pull request (PR) body.
2. Attach raw files to the GitHub release named `evidence`: `gh release upload evidence <file> --repo odvcencio/gotreesitter`. Pack a folder of files into one `.tar.gz` first.
3. Link to a release asset or a pinned commit instead of copying its content into a doc.

The repository keeps user-facing docs, test inputs, and generated files that a test checks.
CI (`.github/workflows/repository-hygiene.yml`) runs `scripts/check_evidence_paths.sh`.
It rejects new `docs/benchmarks/` files, dated or receipt-named docs, archives and raw logs under `docs/`, and `docs/` files over 200,000 bytes (except `docs/changelog/`).
`scripts/evidence_paths_allowlist.txt` lists the few existing files that wait for retirement. It may only shrink.

### 10) Prose standard: Plain language

Write plainly: lead with the point, use common words and the active voice, keep each term consistent, back claims with evidence (numbers, links, test output), and say what you did not verify.

Use numbers from pinned benchmarks or CI runs as receipts.

### 11) Lessons that are rules

1. The core-preset comparisons (parse traces, visible trees, subtree records, incremental sessions) complement each other: passing one does not replace the others.
2. Give every new lexer, scanner, or recovery rule a test with a timeout. Include empty input and input without a final newline. A count of differing states does not show a hang.
3. A rule that infers what a generated C lexer does from the grammar blob is a heuristic. Mark it `HEURISTIC`. Say in the PR how many pinned lex states it was checked on and how many differ.
4. A gate must fail if a test that its verdict needs is skipped, matches no test, or compares no inputs. Inputs may be committed fixtures, literals, or deterministic generated inputs. List file fixtures by name, and fail if a listed file cannot be read.
5. Do not weaken a gate to make the same PR pass. A change that repairs or strengthens a gate must test its passing and its failing cases. Record any exception that the governing policy authorizes.

### 12) Releases

Follow [docs/releasing.md](docs/releasing.md), including these checks:

1. The date in the candidate's changelog heading must equal the `America/Los_Angeles` date when verification and when publication each collect their evidence. If the date changes before publication, update the candidate documents and repeat the required validation.
2. Nothing may merge to `main` between the full manual CI run on the candidate commit and the tag.
3. Publication requires approval of the protected `release` environment, and the version's tag-rule exception while `docs/releasing.md` requires one.
