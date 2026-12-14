# Distribution and Embedding Guide

`gotreesitter` compiles with `CGO_ENABLED=0` across every major desktop, server,
container, browser, and WASI target. Choose the distribution door that matches
your runtime.

## Matrix at a glance

| Ecosystem / Runtime | Channel | Grammar set | Zero C toolchain |
| --- | --- | --- | --- |
| **Go (single language)** | `import "github.com/odvcencio/gotreesitter/grammars/<name>"` | 1 grammar (`Language()`, `HighlightQuery()`, `TagsQuery()`) | Yes |
| **Go (full catalog)** | `go get github.com/odvcencio/gotreesitter` | 206 grammars (202 with `-tags gotreesitter_no_copyleft`) | Yes |
| **CLI (Linux / macOS)** | `scripts/install.sh`, Homebrew (`gotreesitter.rb`), Nix (`flake.nix`) | 202 permissive grammars (`gotreesitter`, `grammargen`, `tsquery`) | Yes |
| **CLI (Windows)** | `scripts/install.ps1`, Scoop (`gotreesitter.json`) | 202 permissive grammars | Yes |
| **Containers / CI** | `Dockerfile` (`FROM scratch`), `.github/actions/setup-gotreesitter` | 202 permissive grammars | Yes |
| **Node.js / Bun / Deno** | `@m31labs/gotreesitter` (`npm/`, 6 platform optional deps) | 202 permissive grammars, works with `--ignore-scripts` | Yes |
| **Python (`pip` / `uvx`)** | `gotreesitter` (`python/`, 8 `py3-none-*` binary wheels) | 202 permissive grammars, zero CPython ABI coupling | Yes |
| **Rust** | `gotreesitter-cli` (`rust/`, `Client::serve` + `query_batch`) | 202 permissive grammars, zero `cc` C build time | Yes |
| **Browser / Edge JS** | `@m31labs/gotreesitter-wasm` (`wasm/npm/`) | External `.bin` blobs loaded on demand | Yes |
| **Sandboxed WASI hosts** | `gotreesitter_<ver>_wasip1_wasm.tar.gz` (`GOOS=wasip1 GOARCH=wasm`) | 202 permissive grammars (Wasmtime, Wazero, Chicory/JVM, Ruby, .NET) | Yes |

The npm, PyPI, Rust, WASM, WASI, Homebrew, Scoop, installer and GitHub Action
channels in this table are not published yet:
`.github/workflows/package-artifacts.yml` builds the npm tarballs and Python
wheels but keeps them as workflow artifacts, CI builds
`@m31labs/gotreesitter-wasm` only inside `node wasm/npm/smoke.mjs` and
discards it, and the Rust crate sets `publish = false`, so use a path or git
dependency for Rust. The Nix flake and the `Dockerfile` build from source and
need no release. Until a release attaches CLI archives, build the CLI from
source or install it with
`go install github.com/odvcencio/gotreesitter/cmd/gotreesitter@main`.

## Go

- **Single grammar (smallest binary, zero catalog import):**
  ```go
  import (
      "github.com/odvcencio/gotreesitter"
      golang "github.com/odvcencio/gotreesitter/grammars/go"
  )

  lang := golang.Language()
  hl, _ := gotreesitter.NewHighlighter(lang, golang.HighlightQuery())
  tg, _ := gotreesitter.NewTagger(lang, golang.TagsQuery())
  ```
- **Custom out-of-tree grammars:** see [authoring-languages.md](authoring-languages.md) and `cmd/tsquery -blob`.

## CLI, Installers, Containers & CI

The one-line installers and the GitHub Action are not published yet, because
no release has CLI archives attached. Use the Go install command below or
build from source until a release attaches archives; the installer and action
commands below set an explicit version and work only after archives are
attached.

- **Go toolchain:** `go install github.com/odvcencio/gotreesitter/cmd/gotreesitter@main` (see [cmd/gotreesitter/README.md](../cmd/gotreesitter/README.md); `@latest` is v0.59.0, which has no `serve`).
- **Manual download:** a manual run of `.github/workflows/package-artifacts.yml` with `upload_release: true` attaches per-platform `.tar.gz` and `.zip` archives, `SHA256SUMS`, `gotreesitter.rb`, and `gotreesitter.json` to a release. No release has archives attached yet.
- **Linux / macOS one-line installer** (verifies `SHA256SUMS`): the installers download the archive attached to a release, and GitHub's latest release excludes prereleases, so set the version explicitly. Replace `vX.Y.Z` with a release tag that has archives attached:
  ```sh
  curl -fsSL https://raw.githubusercontent.com/odvcencio/gotreesitter/main/scripts/install.sh | GOTREESITTER_VERSION=vX.Y.Z sh
  ```
- **Windows PowerShell installer** (verifies `SHA256SUMS`):
  ```powershell
  $env:GOTREESITTER_VERSION = "vX.Y.Z"; irm https://raw.githubusercontent.com/odvcencio/gotreesitter/main/scripts/install.ps1 | iex
  ```
- **Nix flake:**
  ```sh
  nix run github:odvcencio/gotreesitter -- outline main.go
  ```
- **Distroless container (`FROM scratch`):**
  ```sh
  docker build -t gotreesitter .
  docker run --rm -i gotreesitter parse -l go - < main.go
  ```
- **GitHub Actions:** use `@main` with an explicit version, because no `v1` ref exists:
  ```yaml
  - uses: odvcencio/gotreesitter/.github/actions/setup-gotreesitter@main
    with:
      version: vX.Y.Z   # a release tag that has CLI archives attached
  ```
- **Homebrew / Scoop:** `scripts/pack_release_assets.mjs` writes a Homebrew formula (`gotreesitter.rb`) and a Scoop manifest (`gotreesitter.json`). Run `package-artifacts.yml` by hand with `upload_release: true` to attach them to a release; a release created by `release.yml` does not start that workflow. No tap or bucket publishes them yet; use the Go install command above or build from source.

## Polyglot SDKs (Node, Python, Rust, and any other language)

All non-Go native SDKs talk to the same static binary: their persistent
clients use **serve protocol v1** (`gotreesitter serve`, NDJSON over stdio —
see [`cmd/gotreesitter/serve-protocol.md`](../cmd/gotreesitter/serve-protocol.md)),
and their one-shot `queryBatch` / `query_batch` helpers use
[batch query protocol v1](../npm/batch-protocol.md).

Install and API details: [Node](../npm/README.md), [Python](../python/README.md), [Rust](../rust/README.md).

- One warm worker lazily caches decoded grammars, parsers, and compiled queries.
- Supports `parse` (with optional structured CST), `query` (single and batch),
  `highlight`, `tags`, `outline`, `grep` (match and rewrite), custom `.bin`
  blobs (`load_blob`), and stateful incremental documents
  (`open`/`edit`/`query_document`/`close`).
- Building a client in Ruby, Elixir (`Port`), PHP, Java/Kotlin, C#/.NET,
  Neovim Lua, or Emacs takes ~100 lines of standard-library JSON + stdio pipes
  with zero FFI or C ABI maintenance.

## Browser & WASI WebAssembly

- **Browser / Node / Edge ESM:** [`wasm/npm/`](../wasm/npm/README.md) packages
  `gotreesitter-runtime.wasm` (built with `grammar_blobs_external gotreesitter_no_copyleft`), the matching
  `wasm_exec.js`, and TypeScript types. `node wasm/npm/pack.mjs <version> <dir> --with-grammars`
  also packs `@m31labs/gotreesitter-grammars`, which holds the 202 permissive `.bin` blobs
  for loading on demand.
- **WASI (`wasip1/wasm`):** `scripts/pack_release_assets.mjs` emits
  `gotreesitter_<ver>_wasip1_wasm.tar.gz` for sandboxed runtimes where spawning
  native child processes is disallowed (Wasmtime, Wazero, Cloudflare Workers,
  JVM Chicory, Ruby/PHP/.NET WASI hosts).
