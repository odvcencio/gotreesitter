# `@m31labs/gotreesitter-wasm`

Prebuilt WebAssembly runtime for `gotreesitter` (browser, Node.js, and edge
workers) with matching `wasm_exec.js` and TypeScript definitions. Load only the
`.bin` grammar blobs your application needs. Grammar blobs come from
`@m31labs/gotreesitter-grammars` (`blobs/<name>.bin`, built with
`--with-grammars`) or from `grammars/grammar_blobs/` in this repository.
Neither package is published to npm yet; build them with
`node wasm/npm/pack.mjs 1.0.0-rc.4 wasm/npm/dist/1.0.0-rc.4 --with-grammars`
(below).

## Usage

```js
import { init } from '@m31labs/gotreesitter-wasm';

const ts = await init();
const blob = new Uint8Array(await (await fetch('/grammars/go.bin')).arrayBuffer());
ts.loadBlob('go', blob, '(function_declaration name: (identifier) @function)');

const parsed = ts.parse('go', 'package main\nfunc hello() {}\n');
console.log(parsed.tree.type, parsed.sexp);

// Incremental editor document lifecycle (UTF-16 offsets):
ts.open('go', 'main.go', 'package main\nfunc first() {}\n');
ts.update('main.go', 'package main\nfunc second() {}\n');
const visible = ts.highlightDocument('main.go', 0, 27); // the highlights of a part of the text
const matches = ts.queryDocument('main.go', '(function_declaration name: (identifier) @name)');
ts.close('main.go');
```

## Build & smoke test locally

```sh
node wasm/npm/pack.mjs 1.0.0-rc.4 wasm/npm/dist/1.0.0-rc.4 --with-grammars
node wasm/npm/smoke.mjs
```
