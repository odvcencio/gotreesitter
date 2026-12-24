# Contributing to gotreesitter

gotreesitter is a pure-Go tree-sitter runtime (module
`github.com/odvcencio/gotreesitter`). It needs Go 1.22 or newer (see `go.mod`)
and no C toolchain. Running the `grammargen` tests or anything in `cgo_harness`
needs Go 1.25 (see `cgo_harness/go.mod`).

## Build

```sh
go build .
go vet ./grammars          # or the package you changed
```

Build and vet the package you touch. The root package is large, so do not run
`go test ./...` or repository-wide `go build ./...` sweeps on a laptop;
AGENTS.md forbids them on the host because they can run out of memory.

## Test

Run focused tests with an anchored `-run` regex. These two commands are safe on
a developer machine:

```sh
go test -count=1 ./internal/lexrun ./internal/luapattern
go test ./grammars -run '^(TestAllHighlightQueriesCompile|TestAllTagsQueriesCompile)$' -count=1
```

Do not run root-package tests without `-run`, and do not run race sweeps on a
host. CI runs the broad suites.

### Parity runs (Docker)

Grammargen real-corpus parity (a grammargen-built language against the shipped
blob) runs in Docker, one grammar per container:

```sh
bash cgo_harness/docker/run_single_grammar_parity.sh typescript
```

For the smallest regression check in a package:

```sh
bash cgo_harness/docker/run_parity_in_docker.sh \
  -- "cd /workspace && go test ./grammargen -run '^TestGenerateRejectsWhatTablesCannotHold$' -count=1"
```

Other focused lanes, each for one language:

```sh
bash cgo_harness/docker/run_grammargen_focus_targets.sh --mode real-corpus --langs typescript
bash cgo_harness/docker/run_grammargen_focus_targets.sh --mode cgo --langs typescript
```

`run_grammargen_focus_targets.sh` runs with one CPU and one process
(`GOMAXPROCS=1`, `GOFLAGS=-p=1`). Fortran gets tighter memory limits unless you
override them.

To compare `internal/ccore`, the C-faithful parser core, with pinned C for one
language, run the script that the CI job `ccore-equality-cgo` runs for json,
python, c, and typescript. The header of `cgo_harness/docker/ccore_equality.sh`
describes the checks, and the job's step in `.github/workflows/ci.yml` gives the
container limits:

```sh
bash cgo_harness/docker/run_parity_in_docker.sh --label ci-ccore-json \
  -- "bash /workspace/cgo_harness/docker/ccore_equality.sh json"
```

## Send a pull request

1. Fork the repository and branch from `main`.
2. Make one focused change. Keep commits small.
3. Run `gofmt -l .` and `git diff --check`, then the focused tests above.
4. Sign every commit (`git commit -S`); unsigned commits cannot merge. A pull
   request needs one approving review and resolved review conversations.
5. Push your branch and open a pull request. Fill in
   [the template](.github/PULL_REQUEST_TEMPLATE.md): what changed, why, which
   tests ran, and what you did not verify.

Report a parser bug with the parser report issue form, with a minimal input.
Syntax-fact and code-understanding extractors (`FactProgram`, `DeclarationRules`,
`ExtractImports*`, `ExtractHeritage`, etc.) live in
[`m31labs.dev/canopy/pkg/facts`](https://github.com/odvcencio/canopy/tree/main/pkg/facts);
open PRs and issues for those extractors against `odvcencio/canopy` instead.

## What CI runs on a pull request

Every pull request, draft or ready, runs the light tier of
`.github/workflows/ci.yml`. It builds, vets, and checks the layout and API, runs
the root test suite and the tests of every other package without the race
detector, runs the focused tests, checks the counter ledger, and compares a
smoke set with pinned C (`parity-cgo`). A change to the certified core or its
inputs (for example `internal/ccore/`, `internal/engine/`, `cgo_harness/`,
`testdata/ccore_certificates.json`, or `grammars/grammar_blobs/`) also runs
`ccore-equality-cgo`, and a change to a C-oracle parity test
(`cgo_harness/parity_cgo_test.go`, `parity_gate_ratchet_test.go`,
`parity_glr_cap_pressure_test.go`), the C-oracle pin or vendored oracle
(`cgo_harness/go.mod`, `cgo_harness/internal/coracle/`), or the certificates
(`testdata/ccore_certificates.json`, `internal/ccore/certified/`) also runs
the exhaustive comparison with pinned C. The required check `build` passes
when every job of the tier passes. A docs-only pull request (root Markdown,
`docs/`, `LICENSE`, `.github/*.md`) skips the code jobs; `build` passes after
the whitespace check.

The heavy tier adds the race detector, the other comparisons with pinned C, the
editor-latency timing gate, and the WebAssembly builds. To run it on a pull
request, ask a maintainer to add the label `ci:full`. A maintainer can also
start it on a branch of this repository:

```sh
gh workflow run ci.yml --ref <branch> -f tier=heavy
```

The nightly run on `main` runs the heavy tier. A release requires a successful
heavy-tier manual run on the release commit, which also runs the manual-only
edit-session and editor-latency gates. A failed nightly run opens or updates
the issue `ci-nightly: heavy tier failed on main`; the next passing nightly
run closes it.
[docs/ci-gate-coverage.md](docs/ci-gate-coverage.md) lists every job with its
tier.

## Evidence rule

Back every claim with numbers in the pull request body: test output, parity
results, or benchmark results before and after. For performance, use
`scripts/run_randomized_benchmarks.sh` (fixed-order runs are not evidence) and
report `ns/op`, `B/op`, and `allocs/op`. Do not commit evidence files, receipts,
reports, specs, or plans to the repository. Put the numbers in the pull request
body or attach the files to the pull request.

## Rules for every change

[AGENTS.md](AGENTS.md) holds the rules every contributor follows: lanes, the
counter ledger, and the gate presets.

## More

- [docs/architecture.md](docs/architecture.md): how the runtime fits together.
- [docs/build-tags.md](docs/build-tags.md): build tags and environment
  variables.
- [docs/authoring-languages.md](docs/authoring-languages.md): adding a grammar.
- [docs/repository-map.md](docs/repository-map.md): where files live.

The counter ledger (`internal/benchfixtures/counter_ledger.json`) has two
checks. A pull request fails only when a counter gets worse by more than 2%.
It gets a notice when the file differs from a fresh measurement in any other
way, and the heavy tier fails on that difference. To refresh the file from the
current tree, run `GOMAXPROCS=1 GOWORK=off go run ./cmd/perfcounterledger --write --langs all`
and put the whole diff in the pull request body.
