# Releasing gotreesitter

## Eligibility

Publish a standard minor release (`planned-minor`), a major release
(`planned-major`), or a major-version release candidate (`release-candidate`)
on any day after the exact commit on `main` passes the full hosted continuous
integration (CI) workflow. Require complete correctness and performance
evidence. Do not use a calendar delay as a replacement for release evidence.

- `planned-minor`: stable `vX.(Y+1).0` release (`prerelease == false`,
  `version_increment == "next-minor"`).
- `planned-major`: stable `v(X+1).0.0` release (`prerelease == false`,
  `version_increment == "next-major"`).
- `release-candidate`: prerelease `v(X+1).0.0-rc.1` (when no RC exists for that
  major base, `version_increment == "next-major-rc1"`) or `vX.Y.Z-rc.(N+1)`
  following an existing `vX.Y.Z-rc.N` (`version_increment == "next-rc"`).
  Prereleases keep `The current release is **<latest-stable>**.` in `README.md`
  and require `The current prerelease is **<version>**.` alongside it. The
  workflow creates the GitHub release with `--prerelease` and verifies
  `.prerelease == true` (and `.prerelease == false` for stable releases).

Use the urgent patch route (`urgent-patch`) only for urgent correctness,
security, or packaging regressions (`prerelease == false`,
`version_increment == "next-patch"`). It still requires an incident and a
reason that delay is worse.

Keep release planning and campaign notes in the private
`hypha://m31labs/gotreesitter` space.

### Release documentation

Use the candidate and the previous release tag to prepare the documentation.

- In `CHANGELOG.md`, name newly certified grammars and describe changes to
  grammar versions, trees, query captures, and parser options that users may
  notice. Give migration steps for any behavior or API change.
- In `README.md`, update the release status line (`The current release is ...`
  and, for a prerelease, `The current prerelease is ...`). In `README.md` and
  the roadmap, update certification counts from that commit, including any
  grammar-specific limits on incremental parsing and included ranges.
- For a prerelease, put the new version in the other files that name the current
  one. `git grep -lE '1\.0\.0-?rc\.?N' -- ':!CHANGELOG.md'` lists them, with `N`
  as the number of the current prerelease: the install and build commands in
  `cmd/gotreesitter`, `docs/distribution.md`, `npm`, `python`, `rust` and
  `wasm/npm`, and the package metadata.
- Update the external scanner and grammar ownership guides for changed scanner
  or blob recipes. After publication, pin the docs site to the released module
  version and refresh its release catalog as described in step 11.

## Release checklist

1. Freeze a coherent scope. Merge the pull requests in that release scope.
   Unrelated open pull requests do not block publication. Do not release from
   a feature branch.
2. Move the accumulated changelog entries from `Unreleased` into a dated
   version section. Update the comparison links and the README release status. Give the
   section the shape in "Release section template" below.
3. Dispatch the full hosted `ci.yml` workflow for the exact commit on `main`
   in the heavy tier (the default):
   `gh workflow run ci.yml --ref main -f tier=heavy`. Require its successful
   completion. The release workflow accepts only a manual run whose name
   starts with `ci [tier: heavy]`; a light-tier run or the nightly run does not
   count. Keep correctness, parity, race, and performance evidence distinct.
   To try the packages before the release exists, run
   `gh workflow run package-artifacts.yml --ref main -f tag=vX.Y.Z -f ref=<commit>`.
   With `ref`, the workflow attaches nothing to a release.
4. Complete the selected performance validation. Record its environment and
   randomized evidence with the release receipt.
5. Dispatch the manual `release.yml` workflow from `main`. Supply the version,
   candidate commit hash, release route, and signed Hyphae receipt ID. The ID
   alone never authorizes the release: `releasegate` must authenticate the
   resolved receipt for that exact version and candidate before the
   `receipt_valid` fact is set (see "Release receipt authentication" below).
6. For an urgent patch, also supply the incident and explain why waiting is
   worse. Do not use this route for ordinary maintenance.
7. Review the verification evidence. Approve the protected `release`
   environment only when Arbiter selects `Allow` and the standing tag-creation
   rule decision below remains satisfied (see "Tag-creation rule gap").
8. Let the workflow repeat the mutable checks. Arbiter reevaluates the
   resulting facts before the workflow creates the tag and GitHub release.
   That authorization covers this version only; it grants no authority for
   another version.
9. Verify that the module proxy can fetch the new version.
10. Checkpoint the version, commit hash, gate results, and any intentionally
   deferred work in Hyphae. Close campaign issues only when the release
   contains their documented acceptance evidence.
11. Bump the documentation site. In the `gotreesitter-docs` repository, pin the
   new module version, refresh the embedded release catalog, and deploy the
   new image. The site skips a release when this step is skipped.

Tags are immutable. If a release is wrong, preserve its tag and publish a
follow-up version.

If a previous governed run pushed the annotated tag for the candidate commit
but failed before creating the GitHub release, rerunning `release.yml` for the
exact same `version` and `candidate_sha` recovers safely: `releasegate` sets
`evidence.tag_matches_candidate = true` only when the existing remote annotated
tag peels to `candidate_sha` (failing closed to `false` whenever the tag is
absent or points elsewhere), `.github/policy/release.arb` requires
`evidence.release_absent and (evidence.tag_absent or evidence.tag_matches_candidate)`,
and `publish` skips tag creation while re-verifying the peeled remote tag commit
before running `gh release create`.

Keep the `receipt_uri` input name for workflow dispatch compatibility. Supply a
signed Hyphae receipt ID, not a `hypha://` URI. Use
`hypha-receipt:YYYY-MM-DD:<short-id>`.

#### Release receipt authentication

The receipt ID's shape and calendar date are input validation only. A
well-formed but absent or unrelated ID does not make `receipt_valid` true.
Before `cmd/releasegate` sets `evidence.receipt_valid`, a receipt verifier
adapter resolves the receipt by ID only and returns its cryptographically
authenticated fields; `cmd/releasegate` itself then binds those fields to
this release: the immutable receipt ID, a signer authorized by the list
checked into `cmd/releasegate` code (never a dispatch input or workflow
environment variable), the `hypha://m31labs/gotreesitter` project, the exact
release version, and the full candidate SHA. An adjacent unsigned metadata
file does not count, and there is no dispatch-controlled receipt-valid flag
or unchecked JSON boolean shortcut.

An invalid signature, an unauthorized signer, a missing receipt, a malformed
receipt ID, or an ID, project, version, or candidate mismatch sets
`receipt_valid` to `false`, so the release policy denies the release. The
rejection is recorded as a releasegate-defined reason code (`malformed-id`,
`not-found`, `invalid-signature`, `unauthorized-signer`, `id-mismatch`,
`project-mismatch`, `version-mismatch`, `candidate-mismatch`, or
`verification-failed`) in `receipt.json` and the summary, and
`releasegate` prints it to stderr; adapter error text is never recorded.
An unavailable verification service, unreadable evidence, a missing verifier
configuration, or an empty authorized-signer list stops fact collection with
an error instead (for a well-formed ID). Both the verify and publish stages
run the collector on the current dispatch inputs, so a receipt that changes
between those stages is denied at publication. `receipt.json` records the
expected ID, project, version, and candidate SHA that were required, the
signer only when the receipt verified, its validity, and any reason code;
it carries no secret material.

`cmd/releasegate` verifies signed receipts offline-style using Go stdlib
`crypto/ed25519` against the checked-in `productionAuthorizedSignerKeys` map
(pinned to `identity://m31labs/odvcencio`). Each receipt is stored as a JSON
asset named `hypha-receipt-YYYY-MM-DD-<short-id>.json` on the repository's
`evidence` release (`https://github.com/odvcencio/gotreesitter/releases/download/evidence/`).
Generate and upload a signed receipt locally before dispatching `release.yml`:

```sh
go run ./cmd/releasegate -sign-receipt \
  -receipt-uri hypha-receipt:YYYY-MM-DD:<short-id> \
  -version vX.Y.Z-rc.N \
  -candidate-sha <40-hex-sha> \
  -signer identity://m31labs/odvcencio \
  -key-file ~/.hyphae/.catalog/identities/odvcencio.key
gh release upload evidence hypha-receipt-YYYY-MM-DD-<short-id>.json --clobber
```

The workflow has no schedule. The Go evidence collector writes deterministic
facts to `policy-facts.json`. It does not choose the release route.

The `.github/policy/release.arb` strategy is the authoritative publication decision.
It selects exactly one `Allow` or `Deny` outcome. The workflow installs Arbiter
v1.9.0 from its digest-pinned release archive.

The strategy denies a release when a fact does not satisfy the release receipt.
These facts include:

- the current `main` commit;
- the authenticated release receipt for this exact version and candidate;
- the exact manual CI run and result;
- the document state;
- the tag and release state;
- the GitHub service result.

The evidence artifacts record the CI run ID, URL, run name, tier, event,
commit, conclusion, and completion time, plus the receipt evidence described
above.

## Release section template

Write each dated version section in the changelog in this order. Drop an empty
heading.

```markdown
## [X.Y.Z] - YYYY-MM-DD

### Highlights
- Three bullets at most, in user words, with numbers and units
  (for example "YAML parse time -5.39% on the legacy corpus").

### Upgrade notes
- One bullet per break: what changed, who it affects, and how to fix it.

### Added
### Changed
### Fixed

### Evidence
- Links to the CI run, benchmark receipt, and pull requests.
```

## External activation gates

Keep the release workflow inactive until repository owners confirm these
controls:

- Verify the checked-in `productionAuthorizedSignerKeys` map in
  `cmd/releasegate/receipt.go` holds the active Hyphae Ed25519 signer public key
  before dispatching a release.
- Create the protected `release` environment.
- Require one owner reviewer for that environment.
- Restrict that environment to `main`.
- Set the default workflow permission to read-only.
- Add a `v*` tag ruleset before publication.
- Block tag updates and deletions.
- Restrict tag creation to the governed release workflow when GitHub supports
  that actor rule.

Treat an unsupported tag actor rule as an external blocker. Do not weaken the
local workflow to compensate for it.

### Tag-creation rule gap

The `Protect version tags` ruleset blocks updates and deletions. It has no rule
that restricts tag creation to the release workflow, because GitHub returned
HTTP status `422` for the Actions integration `15368`. Five of the six
releases since v0.52.0 ran without that actor restriction, and the owner
authorized each one separately. v0.54.0 has no recorded exception; this file
does not confirm whether the ruleset lacked the rule at that release. The five
exceptions are:

| Version | Owner authorization date |
| --- | --- |
| v0.52.0 | 2026-09-05 |
| v0.53.0 | 2026-09-19 |
| v0.55.0 | 2026-09-24 |
| v0.55.1 | 2026-09-26 |
| v0.56.0 | 2026-10-04 |

Five exceptions in 30 days is a standing gap, not a one-time event. Effective
2026-12-20, the repository owner recorded a **standing owner exception** for
ruleset `19788892` (`Protect version tags`): governed `release.yml` runs may
publish `v*` releases without the unsupported GitHub Actions `15368`
tag-creation actor restriction. If GitHub later supports that actor rule (or a
GitHub App bypass actor is configured on ruleset `19788892`), retire this
standing exception. An exception permits publication without the workflow-only
tag-creation actor restriction. It does not permit manual publication or bypass
another gate. Keep these requirements mandatory:

- Publish from the exact candidate commit on protected `main`.
- Require successful full hosted CI for that exact commit.
- Require the protected release environment and owner approval.
- Require the signed release receipt and governed workflow decision.
- Preserve immutable tags, including rules that block updates and deletions.
- Complete and record the required correctness and performance evidence.

An exception changes neither the validation code nor the release policy.
