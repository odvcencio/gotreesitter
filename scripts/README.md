# Scripts

For heavy correctness, parity, and race work, use CI or the Docker runners under
`cgo_harness/docker` and keep runs to one language at a time. The scripts in
this directory are focused host-side helpers, not the default path for OOM
diagnosis.

## Script categories

- **Benchmarks & latency**: `run_randomized_benchmarks.sh`, `bench_baseline.sh`,
  `issue454_scan_comparable.sh`, `editor_latency_gate.py`,
  `run_editor_latency_gate.sh`, `benchfixture_corpus.py`.
- **Release & packaging**: `pack_release_assets.mjs`, `install.sh`,
  `install.ps1`, `subset_build_sweep.sh`.
- **Hygiene & guards**: `check_evidence_paths.sh`, `check_generated_ownership.sh`,
  `check_incremental_invariant_ledger.py`, `refresh_a0_manifest_cascade.sh`,
  `repository_hygiene_test.sh`.
- **Graduation & invariant gates**: `graduation_gate.sh`,
  `run_v1_invariant_sessions.sh`, `run_primary_go_suite.sh`,
  `run_cliff_report_in_docker.sh`.
- **Workspace & cleanup**: `with_grammar_subset.sh`,
  `prune_harness_artifacts.sh`.
- **Review swarm prompts**: `swarms/*.eus` (focused repository review prompts
  for admission parity, coverage, runner, nightly fuzz, runtime, grammar,
  consumer, and validation reviews).

## Key helpers

`with_grammar_subset.sh` is the host-side low-memory wrapper for focused grammar
work. It forces serial subset builds, wires in external blob loading, and can
point built-in grammar loaders at local grammargen `.bin` overrides.

`prune_harness_artifacts.sh` reports root build products, reproducible caches,
and run receipts separately. It defaults to a dry run. `--delete` removes only
root build products and reproducible caches; durable harness and benchmark
receipts require the separate `--delete-receipts` opt-in. Private agent state and
notes are never cleanup targets.

`check_generated_ownership.sh` checks each tracked generated Go file. It
requires one standard marker and a known generator command.

`refresh_a0_manifest_cascade.sh` refreshes the grammar lock hash recorded in
the A0 census manifest (`testdata/dispatcher_census_a0_manifest_v1.json`). Pass
`--tracked` to also verify the tracked census manifest exists. Pass `--check`
to report drift without an edit; CI runs that mode.

`issue454_scan_comparable.sh` builds `cmd/issue454bench` and times full
parses at 32 and 64 KiB for the 48 languages compared in issue 454.

`run_randomized_benchmarks.sh` runs the full-parse, incremental and tagging
benchmarks of `./roottest/bench` once per explicit shuffle
seed. Pass each output file to `benchstat` for a before-and-after comparison.

The default set includes:

- the primary full-parse and incremental benchmarks;
- the random single-byte edit control;
- the tagger benchmarks.

Run a paired comparison from the candidate checkout. Supply the baseline
checkout and a separate output path.

```sh
bash scripts/run_randomized_benchmarks.sh \
  --baseline-root /absolute/path/to/baseline \
  --baseline-output /tmp/gts-base.txt \
  --output /tmp/gts-head.txt
benchstat /tmp/gts-base.txt /tmp/gts-head.txt
```

Each pair uses the same shuffle seed. The driver reverses checkout order for
each successive seed and holds one lock across the complete campaign.
Each process uses `GOMAXPROCS=1`, `-count=1`, and `-benchmem`.
The defaults remain 20 seeds and a 750 millisecond benchmark duration.

The current driver runs both checkouts. The baseline does not need to contain
this script. Each output records the checkout identity, settings, and seed
boundaries. Dirty checkout metadata identifies development runs; it does not
authenticate their source contents.

Require `# status: complete` as the final line in both outputs before comparing
them. A failed or interrupted process leaves the campaign incomplete.
Output paths must differ and must not already exist.

Use `--require-benchmarks` with comma-separated names to require those timing
rows in every process. The driver removes Go's CPU suffix before matching.
Continuous integration requires each member of the primary trio for every
seed. A partial sample set cannot pass as a complete comparison.

Set the same build tags and fixture controls for both checkouts. Use
`--tags ''` to measure the ordinary build. Keep instrumented diagnostics
separate from timing evidence. Paired order reduces drift bias but does not
establish a quiet host or certify grammar parity.

Continuous integration uses paired runs for its advisory Go benchmark trio in
the `perf-regression` job, which runs only for a pull request labeled
`ci:full` and does not gate `build`. It retains the separate memory probe and
reports interrupted campaigns as inconclusive. Use certified corpus and fleet
runs for language-wide claims.
