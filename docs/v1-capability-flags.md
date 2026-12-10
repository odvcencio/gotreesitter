# Capability flags (retired)

This page is retired. It is kept so that old links resolve.

It used to be a table, generated from `internal/sched`, of the request modes
(`incremental`, `token_source`, `observer`, `work_limits` and others) that a
compact scheduler did or did not serve. That scheduler (`internal/sched` and
`internal/parsercorephase0`) has been removed. No code generates this page now.
Public parse methods no longer build a `sched.Request`.

Every grammar now parses on `internal/ccore`. Admission is decided in
`internal/engine/ccore_bind.go`: a request goes to the core, or it is declined
with a counted reason (for example `not_certified`, `observer`, `work_limits` or
`included_ranges`). A language's certificate records which modes the core may
serve for it: `Fresh`, `Recover`, `Scan`, `Incr`, `Ranges`, `Forest` and
`ErrReuse` (`internal/ccore/certified/certified.go`).
See [v1-migration.md](v1-migration.md) for the current routing, and
[external-scanners.md](external-scanners.md) for how scanners reach the core.
