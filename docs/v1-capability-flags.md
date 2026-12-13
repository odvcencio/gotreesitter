# Capability flags (retired)

This page is retired. It is kept so that old links resolve.

It used to be a table, generated from `internal/sched`, of the request modes
(`incremental`, `token_source`, `observer`, `work_limits` and others) that a
compact scheduler did or did not serve. That scheduler (`internal/sched` and
`internal/parsercorephase0`) has been removed. No code generates this page now.
Public parse methods no longer build a `sched.Request`.

Every grammar now parses on `internal/ccore`. Admission is decided in
`internal/engine/ccore_bind.go` (`ccoreAdmitQuietForErr`). A language without
a matching certificate is admitted with `Fresh`, `Recover`, `Scan` and
`Ranges`, and its incremental edits reparse fresh. A declined request
returns a nil tree and an error. The counted reasons the code raises
include `included_ranges`, `scanner_refused`, `scanner_changed`,
`config_changed`, `provider_not_granted`, `panic`, `core_stop` and
`scanner_checkpoint_incomplete`. A language's certificate records which modes the core may
serve for it: `Fresh`, `Recover`, `Scan`, `Incr`, `Ranges`, `Forest` and
`ErrReuse` (`internal/ccore/certified/certified.go`).
See [v1-migration.md](v1-migration.md) for the current routing, and
[external-scanners.md](external-scanners.md) for how scanners reach the core.
