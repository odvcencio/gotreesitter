// Package highlightqueries holds the highlight query of each grammar, one file
// per grammar. To change the colors of a language, change its file here and run
// `go run ./cmd/gen_grammar_packages` if the file is new.
//
// The folder upstream has the queries/highlights.scm that cmd/ts2go finds in the
// pinned grammar repository. Some of those files are empty or a stub, and some
// miss the parent layers (html_tags) that editors add. The query of such a
// language is in this folder instead, and the folder upstream has none.
//
// A file in this folder starts with a header: one "; Source:" line per upstream
// file (repository, path, commit, license) and a "; Change:" line that says what
// differs from upstream, or "none". A query that was written for this repository
// has the line "; Source: this repository." Record each file in
// licenses/highlight_queries.json too: `go run ./cmd/gen_license_notices -check`
// fails when a header and that audit disagree, and THIRD_PARTY_NOTICES takes its
// attribution for these files from the audit.
//
// A query that builds on others names them in its first line, "; inherits: a,b".
// The line counts nowhere else. cmd/gen_grammar_packages/highlights.go has the
// parents of upstream files without that line.
package highlightqueries
