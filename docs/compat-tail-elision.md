# Compact fresh-path compat-tail elision (retired)

This page is retired. It is kept so that old links still resolve.

It used to describe a shortcut on the compact fresh-parse route. The route
skipped the result-compatibility tail for languages that had no live
compatibility handler. That code has been removed, together with its eligibility
registry (`internal/compat/`), `admission_switch_candidate.go`,
`parser_result_compat.go` and `result_compat_elision.go`. None of these files
exist in the repository now.

Every grammar now parses on `internal/ccore`, so there is no compact route and
no tail to elide. For how grammars route today, see
[v1-migration.md](v1-migration.md) ("Summary of runtime changes"). For the
history of the removal, see the files in [changelog/](changelog/).
