# Pinned parser fixtures

The generated manifest pins 59 shapes from `cmd/issue454bench` at 32 KiB, 137 KiB, and 1 MiB. Each row records the actual byte count and a SHA-256 digest. A 137 KiB row also pins its 72-step editing session. The session uses a linear congruential generator with seed 4242. It cycles through insertion, deletion, and replacement.

The real corpus manifest covers all 206 grammars and records 982 source entries. It records each upstream repository, commit, path, source digest, and available license evidence. Selection targets three median files and the largest file within 512 KiB. Five grammars use a named alternate source repository with matching files. Twenty repositories contain fewer than four eligible files. The manifest records every available selection for them.

The repository includes 204 small source samples. They total 438,766 bytes. The CSV and Enforce samples remain in the manifest only. Vega states that dataset licenses vary. Enforce uses the DayZ Public License. Review those terms before local use. All 206 samples have pinned editing sessions. The other source files stay upstream.

Run these commands to check the committed inputs:

```sh
python3 scripts/benchfixture_corpus.py verify --role sample
GOWORK=off go run ./cmd/benchfixturehash
```

Fetch and verify a larger corpus file when a measurement needs it:

```sh
python3 scripts/benchfixture_corpus.py fetch --language go --output "${TMPDIR:-/tmp}/gts-bench-corpus"
```

The fetch command verifies the source commit, license evidence digest, file length, and SHA-256 digest. Regenerate the corpus manifest from the locked local checkouts with `generate`. Then run `GOWORK=off go run ./cmd/benchfixturehash --write --external-root <checkout-root>`. Review the manifest and digest changes before committing them.

## Deterministic counter ledger

`counter_ledger.json` records one pinned sample for each of the 206 grammars. It measures a full parse and the first edit from the pinned session. The CSV and Enforce rows use small synthetic inputs because their source licenses require separate review.

Each row records the default route and the admission candidate route. A candidate decline has a reason. Each accepted row records tokens, new nodes, maximum live versions, multi-version token share, reused bytes, block splices, and stop reason. The row also records the root end and error state.

The share uses parts per million. The default route counts multi-stack tokens. The compact route counts elections with multiple headers, as the cliff report does.

The normal pull request gate samples one edit per grammar. It takes about 30 seconds locally. Continuous integration (CI) allows eight minutes. The 72-step sessions remain pinned for longer runs. This sample avoids a slow PowerShell path after its first edit.

Run the gate with `GOMAXPROCS=1 GOWORK=off go run ./cmd/perfcounterledger`. It rejects a work increase above 2% or a reuse decrease above 2%. It also rejects changes to fixture identity, route decisions, stop reasons, root coverage, and error state.

`--stale notice` runs the same check and then prints a notice for every counter that differs from the committed file in either direction, including the share. `--stale fail` fails on any difference and replaces the ratchet check. A pull request runs `notice`, so two open engine PRs never conflict on the file. A heavy-tier run (nightly, manual, or the `ci:full` label) runs `fail`, so an improvement that was never written back is caught there. The report lists each moved counter with its old and new value and ends with the regeneration command below.

Keep this 2% ratchet strict unless the owner explicitly approves an exception PR. A PR may reset rows or let a guarded counter move only if its body lists every changed row, its old and new values, and the reason. The reason must be a correctness change or a measured trade that improves the result overall. Agents never approve ledger exceptions. See the [R3 rule](../../docs/v1-design.md#r3-counter-ledger-changes).

Regenerate the ledger only for an intentional change:

```sh
GOMAXPROCS=1 GOWORK=off go run ./cmd/perfcounterledger --write --langs all
git diff -- internal/benchfixtures/counter_ledger.json
```

Review the complete ledger diff before committing it. The CI command never writes the ledger.
