# Grammar receipts

`gts-grammar-receipt/v1` is a JSON snapshot for one grammar. The Go types and
validation live in `internal/grammarreceipt`. Receipts record inputs and
toolchain identities alongside fresh and incremental locked-C parity and the
current invariant result. A passing receipt records evidence; it does not
graduate a grammar.

The route probe is `grammars.ParseSmokeSample(grammar)`. It gives a stable,
small fixture for checking that the parse is served by internal/ccore
(`accepted`, `declined` with a reason, or `unavailable`). The schema field
keeps its old name `compact_route`. The receipt also records each selected corpus
file and the route class used for that parse. Corpus selection takes the four
largest matching files no larger than 1 KiB from the authenticated source
checkout. The per-file byte cap is recorded in the receipt. The corpus lock
digest authenticates the full 206-grammar lock; the manifest digest
authenticates the selected files and their locked revisions.

Before selection, the generator checks that the corpus checkout is at the locked
commit, has the locked origin, and has no changes. Two kinds of change do not
count:

- Untracked files under `.gts-extracted/<grammar>`, when the grammar's lock row
  selects exactly that directory. Five injection grammars (`comment`, `doxygen`,
  `gitcommit`, `jsdoc`, `markdown_inline`) take their samples from such a tree.
  `cgo_harness/cmd/real_corpus_extract` builds it from the pinned checkout, and
  `real_corpus_sources` does not. `run_one_in_docker.sh` runs the extractor in a
  separate, writable container before the receipt run, which mounts the corpus
  read-only. `gitcommit` fetches the checkout's full commit history (without
  file contents), so that container needs network access. If the extractor
  fails, the script prints a `::warning::` line, removes the partial tree and
  goes on. The receipt then records the missing corpus: no corpus files,
  `unavailable` parity and invariant results, and a `corpus-unavailable`
  failure. The job still produces the grammar's receipt.
- A file that git reports as modified only because the checkout holds a Git LFS
  object where the commit holds its pointer. Odin's vendored Windows libraries
  are stored this way. A checkout made with git-lfs replaces each pointer with
  its object. The harness image has no git-lfs, so its git cannot map the object
  back to the pointer. The check accepts such a file only when the pointer
  committed at HEAD (a version 1 pointer under 1,024 bytes) names the file's
  exact size and SHA-256. It checks each file on its own, so it also accepts a
  checkout restored from the Actions cache, where git re-hashes every file and
  reports all the LFS files, not only the last one written, as modified.

The incremental check uses the design's 72-step session on the largest
selected file: 24 insertions, 24 replacements, and 24 deletions across 16
labeled sites per edit class. At every step it compares incremental Go with
fresh Go and canonical fresh locked C. C's incremental tree digests and any
incremental-versus-fresh disagreements remain separate diagnostic evidence
(`c_incremental_failure`); they do not override the Go parity result. It also checks
root coverage, ERROR-root reporting, and zero allocations for a no-edit Go
reparse. These bounded checks are a receipt sample, not the wider E-A
graduation gate.

The generator runs inside the cgo harness Docker image and accepts exactly one
grammar per invocation:

```sh
flock /tmp/gts-docker.lock \
  cgo_harness/grammar_receipts/run_one_in_docker.sh \
  go /srv/gotreesitter-perf/corpus_sources \
  /path/to/corpus_sources.lock \
  "$(awk 'NR == 1 {print $1}' cgo_harness/perf_scan/corpus_sources.lock.sha256)" \
  /tmp/grammar-receipts
```

Lean 4 remains opt-in. Its C grammar and corpus source pins are in
`lean_c_oracle.lock` and `lean_corpus_sources.lock`; each has a SHA-256
sidecar. The generator loads the C runtime commit through
`cgo_harness.COracleIdentity`, so a runtime pin change regenerates receipts
without a command change.

`run_one_in_docker.sh` defaults to a 90-minute per-grammar Docker wall limit.
Set `GTS_GRAMMAR_RECEIPT_WALL_TIMEOUT` to override it. A timeout writes a
valid receipt with `execution.status`, `time_limit`, and `timeout` parity and
invariant results; it never records a pass. The timeout receipt records the
same grammar, C oracle, route, cohort, and corpus identities without rerunning
parity.

`.github/workflows/grammar-receipts.yml` runs one grammar per matrix job, on
the isolated runner pool (`GTS_ISOLATED_RUNNER_LABELS`) for trusted heads when
configured and on GitHub-hosted runners otherwise, and uploads each JSON receipt as a workflow artifact,
plus a summary artifact and a run summary table. It never writes receipt files
into the repository and needs no secrets. Each job loads the cgo harness image
and fetches only its own grammar's corpus checkout at the commit pinned in
the corpus lock. The lock is not committed, so a committed copy cannot stand in for authenticated evidence. The digest in
`cgo_harness/perf_scan/corpus_sources.lock.sha256` is the authentication. Each
run reads the lock from the `corpus_lock_url` dispatch input or the
`GTS_CORPUS_LOCK_URL` repository variable and checks it against that digest
(`scripts/fetch_grammar_receipt_lock.sh`). The URL is not a secret: the lock lists only public repositories at commits, so
any pull request run can read it, and the digest check, not URL secrecy,
authenticates the lock. Without a URL, dispatch, schedule and
release runs fail, and pull request runs skip the receipt jobs. The harness image
and the checkouts are cached with `actions/cache`. Triggers:

- `workflow_dispatch` with a `grammars` input (`smoke`, `all`, or a list such as
  `go,python`) and a `max_parallel` input;
- a nightly schedule (09:41 UTC) and `release`: all 206 default grammars plus Lean 4;
- `pull_request` for changes under `cgo_harness/`, `grammars/`, `internal/`, or
  the root package: the grammars whose files the pull request changes (at most
  8), or a 3-grammar smoke set when it changes none.

`scripts/plan_grammar_receipts.py` chooses the grammars. The receipt records
the commit that ran: the pull request head for pull requests.
The summary checks that every planned grammar has exactly one receipt and
rejects missing, duplicate, or unplanned receipts. It publishes coverage
failures alongside the available parity evidence. A recorded parity failure,
unavailable sample, or timeout still counts as a receipt; it never counts as
a passing graduation result.

`run_all_in_docker.sh` generates every receipt on one machine. Set
`GTS_GRAMMAR_RECEIPT_CORPUS_ROOT` to a directory that holds one corpus checkout
per grammar (`cgo_harness/cmd/real_corpus_sources -apply` creates it from the
lock). Set `GTS_GRAMMAR_RECEIPT_CORPUS_LOCK` to the authenticated lock (fetch it
with `scripts/fetch_grammar_receipt_lock.sh <url> <path>`). Optional variables:
`GTS_GRAMMAR_RECEIPT_REPORT_DIR` (default `/tmp/grammar-receipts`; receipts and
the one-table summary go there), `GTS_GRAMMAR_RECEIPT_DOCKER_LOCK` (default
`/tmp/gts-docker.lock`), and `GTS_GRAMMAR_RECEIPT_WALL_TIMEOUT`. The script
takes the Docker lock for each Docker operation and releases it between
grammars.
