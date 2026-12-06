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

The binaries use `-tags gotreesitter_no_copyleft` (202 permissive languages;
excludes Caddy, disassembly, jq, and Nim). Run `gotreesitter languages` to list
the included languages.

## Persistent client (`gotreesitter serve`)

Use `Client` to keep one warm native worker process across calls (lazy grammar,
parser, and query caching; supports `parse`, `query`, `highlight`, `tags`,
`outline`, `grep`, `loadBlob`, and incremental `open`/`edit`/`queryDocument`):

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
[batch-protocol.md](batch-protocol.md) and
[serve-protocol.md](../cmd/gotreesitter/serve-protocol.md)).

## Build and smoke-check tarballs

```sh
node npm/pack.mjs 1.0.0-rc.3 npm/dist/1.0.0-rc.3 --local
# Or build a subset of targets:
node npm/pack.mjs 1.0.0-rc.3 npm/dist/1.0.0-rc.3 --local --targets linux-x64,darwin-arm64
```

Omit `--local` to build from the matching published Go module tag. Run
`node npm/serve-smoke.mjs` with `GOTREESITTER_BIN` set to verify the persistent
`Client` end-to-end, and `node npm/smoke-packed.mjs` to test packed tarballs in
a compiler-free environment.
