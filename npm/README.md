# gotreesitter for npm

`@m31labs/gotreesitter` ships the native `gotreesitter` CLI and a typed
Node/Bun/Deno client across 6 platforms (`linux-x64`, `linux-arm64`,
`darwin-arm64`, `darwin-x64`, `win32-x64`, `win32-arm64`). npm selects only the
matching platform package via `optionalDependencies`, requires no C compiler or
`node-gyp`, and works with `--ignore-scripts`.

```sh
npm install --ignore-scripts @m31labs/gotreesitter
npm exec -- gotreesitter outline main.go
```

The package is not published yet. Until it is, build the tarballs with
`node npm/pack.mjs 1.0.0-rc.4 npm/dist/1.0.0-rc.4 --local` (see below) and
install the `.tgz` files they produce.

The binaries use `-tags gotreesitter_no_copyleft`: 202 languages are
registered, and Caddy, disassembly, jq, and Nim are left out (their tables,
highlight queries, and scanners are not in the binary; see
[licensing](../docs/licensing.md)). Run `gotreesitter languages` to list the
included languages.

## Persistent client (`gotreesitter serve`)

Use `Client` to keep one warm native worker process across calls (lazy grammar,
parser, and query caching; supports `parse`, `query`, `highlight`, `tags`,
`outline`, `grep`, `loadBlob`, and incremental
`open`/`edit`/`queryDocument`/`closeDocument`). Pass `timeoutMs` to
`new Client({ timeoutMs })` (default worker timeout), per call via
`request(method, params, { timeoutMs })`, or to `close(timeoutMs)` (default
`5000` ms) to bound unresponsive workers. `close()` shuts the worker
down. One-shot helpers (`parse`, `query`, `highlight`, `tags`, `outline`,
`grep`, `languages`) start and stop a worker per call; failed requests reject
with `ServeError` (`err.code` is the serve error code):

```js
import { Client } from '@m31labs/gotreesitter';

const ts = new Client();
try {
  const parsed = await ts.parse({
    language: 'go',
    source: 'package main\nfunc hello() {}\n',
    include_tree: true,
  });
  const rewritten = await ts.grep({
    language: 'go',
    pattern: 'add($A, $B)',
    source: 'package p\nfunc f() { _ = add(1, 2) }\n',
    replacement: 'sum($A, $B)',
  });
  console.log(parsed.tree.type, rewritten.output);
} finally {
  await ts.close();
}
```

Both ESM (`import`) and CommonJS (`require`) are supported with bundled
TypeScript definitions (`gotreesitter.d.ts`). `executablePath()` and
`queryBatch()` remain exported for direct CLI and batch-protocol v1 usage (see
[batch-protocol.md](https://github.com/odvcencio/gotreesitter/blob/main/npm/batch-protocol.md) and
[serve-protocol.md](https://github.com/odvcencio/gotreesitter/blob/main/cmd/gotreesitter/serve-protocol.md)).

## Build and smoke-check tarballs

```sh
node npm/pack.mjs 1.0.0-rc.4 npm/dist/1.0.0-rc.4 --local
# Or build a subset of targets:
node npm/pack.mjs 1.0.0-rc.4 npm/dist/1.0.0-rc.4 --local --targets linux-x64,darwin-arm64
```

Omit `--local` to build from the matching published Go module tag; this needs
v1.0.0-rc.3 or newer, the first tags with `serve`. Run
`node npm/serve-smoke.mjs` with `GOTREESITTER_BIN` set to verify the persistent
`Client` end-to-end, and
`node npm/smoke-packed.mjs npm/dist/1.0.0-rc.4 "$(npm root -g)/npm/bin/npm-cli.js" npm/kotlin-smoke.mjs @m31labs/gotreesitter`
to install the packed tarballs from a local registry and test them. Run it
with no compiler on `PATH`.
