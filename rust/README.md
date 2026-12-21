# gotreesitter-cli for Rust

Rust client for the pure-Go `gotreesitter` executable, supporting both:

- **Persistent worker sessions (`Client::serve`)** using [serve protocol v1](../cmd/gotreesitter/serve-protocol.md) — keeps one warm process caching decoded grammars, parsers, and compiled queries across `parse`, `query`, `query_batch`, `highlight`, `tags`, `outline`, `grep`, `load_blob_path`, and incremental `open`/`edit`/`query_document`/`close_document`. Use `Session::shutdown_with_timeout(Duration)` when you need a custom shutdown deadline (the default `shutdown()` and `Drop` wait up to 5 seconds before killing the child). On invalid JSON or a mismatched response `id`, the session shuts down and closes itself so subsequent requests cannot read stale frames.
- **Single-shot batch queries (`Client::query_batch`)** using [batch query protocol v1](../npm/batch-protocol.md). On a nonzero exit, `QueryError::Exit { status, stdout, stderr }` retains any partial completed result lines written to `stdout`.

Because a `gotreesitter_no_copyleft` binary registers 202 permissive grammars (Caddy, disassembly, jq, and Nim are not registered and their scanners are dropped; their compiled tables are still embedded), Rust projects can parse and query 200+ languages with zero C build time or `cc` cross-compilation setup.

## Usage

Requires a `gotreesitter` executable at **`v1.0.0-rc.3` or newer**
(`go install github.com/odvcencio/gotreesitter/cmd/gotreesitter@v1.0.0-rc.3`);
released CLIs up to `v1.0.0-rc.2` have no `serve` or `query -batch`. The crate
is not published to crates.io yet; use the path dependency below.

```toml
[dependencies]
gotreesitter-cli = { path = "../gotreesitter/rust" }
```

```rust
use gotreesitter_cli::Client;

fn main() -> Result<(), Box<dyn std::error::Error>> {
    // Resolves GOTREESITTER_BIN or `gotreesitter` on PATH:
    let client = Client::from_env();
    let mut session = client.serve()?;

    let parsed = session.parse("go", "package main\nfunc hello() {}\n", true)?;
    println!("root={:?}", parsed.tree.as_ref().map(|t| &t["type"]));

    session.open("main.go", "go", "package main\nfunc first() {}\n")?;
    session.edit("main.go", "package main\nfunc second() {}\n")?;
    let matches = session.query_document(
        "main.go",
        "(function_declaration name: (identifier) @name)",
    )?;
    println!("matches={matches:?}");
    session.shutdown()?;
    Ok(())
}
```

## Testing

```sh
cargo test --manifest-path rust/Cargo.toml --locked
GOTREESITTER_TEST_BIN=/abs/path/to/gotreesitter \
  cargo test --manifest-path rust/Cargo.toml --locked --test serve -- --ignored
```
