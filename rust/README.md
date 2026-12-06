# gotreesitter-cli for Rust

Rust client for the pure-Go `gotreesitter` executable, supporting both:

- **Persistent worker sessions (`Client::serve`)** using [serve protocol v1](../cmd/gotreesitter/serve-protocol.md) — keeps one warm process caching decoded grammars, parsers, and compiled queries across `parse`, `query`, `query_batch`, `highlight`, `tags`, `outline`, `grep`, `load_blob`, and incremental `open`/`edit`/`query_document`/`close`.
- **Single-shot batch queries (`Client::query_batch`)** using [batch query protocol v1](../npm/batch-protocol.md).

Because `gotreesitter` ships 202 permissive grammars inside one static binary, Rust projects can parse and query 200+ languages with zero C build time or `cc` cross-compilation setup.

## Usage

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
