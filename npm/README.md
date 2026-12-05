# gotreesitter for npm

The npm preview ships the gotreesitter CLI for Linux x64 and Windows x64.
npm selects the executable for your platform. Installation needs Node and npm,
with optional dependencies enabled. It works with `--ignore-scripts`.
Once your registry has the preview, run:

```sh
npm install --ignore-scripts @m31labs/gotreesitter@1.0.0-rc.3
npm exec -- gotreesitter query -json -l kotlin -f symbols.scm Example.kt
```

The binaries use the `gotreesitter_no_copyleft` build tag, which excludes the
Caddy, disassembly, jq, and Nim grammars. Run `npm exec -- gotreesitter languages`
to see the included languages.

## Build the preview

From a Linux build machine with Go, Node, and npm, run:

```sh
node npm/pack.mjs 1.0.0-rc.3 npm/dist/1.0.0-rc.3 --local
```

This builds the CLI from the checkout with `CGO_ENABLED=0` and writes three
tarballs. The command package lists the two platform packages as optional
dependencies. Omit `--local` to build the binary from the matching Go module
tag once that tag is available.

## Check tarballs before publishing

Run the check on each target with Node, npm, and `tar` on PATH. Pass a directory
containing the command and platform tarballs, with one version per package.

```sh
node npm/smoke-packed.mjs npm/dist/1.0.0-rc.3 /path/to/npm-cli.js npm/kotlin-smoke.mjs @m31labs/gotreesitter@1.0.0-rc.3
```

For RC3, also run `early-stop-smoke.mjs` and `batch-smoke.mjs`. The
early-stop check lowers the parser memory budget and checks the exit status,
diagnostics, and file contents after a rejected rewrite.

The check serves the tarballs over loopback and installs the command by name.
It verifies that npm selects only the matching platform package and that the
installed command returns the expected Kotlin capture.

## Check a package without compilers

Run the smoke check with a compiler-free Linux or Windows Node environment.
Pass the path to npm's `bin/npm-cli.js`, a standalone ES module with your
assertions, and any npm package specs or absolute tarball paths to install.

```sh
node npm/smoke-install.mjs /path/to/npm-cli.js npm/kotlin-smoke.mjs @m31labs/gotreesitter@1.0.0-rc.3
```

The check runs in a temporary project with a fresh npm cache, fresh npm config
files, and lifecycle scripts disabled. A registry set in `npm_config_registry`
is used for package and dependency resolution.

To test another grammar, replace `kotlin-smoke.mjs` with a module that imports
the installed grammar and asserts the result of a parse or query. The module
runs inside the temporary project, so imports resolve from the installed
packages. It receives the npm CLI path as its first argument if it needs to
run an installed command.

## Compare Kotlin query latency

Run `node npm/bench-query.mjs BASELINE CANDIDATE` with two native executables
for the current OS. You can also pass the installed `gotreesitter.cjs` launcher
to measure its startup overhead. The check confirms identical captures first,
then reports median and p95 wall time for one and 2,000 Kotlin functions.

Node tools making repeated calls can resolve the installed binary once and
invoke it directly. The local preview exposes `executablePath()` for that use.

```js
const { execFileSync } = require('node:child_process');
const { executablePath } = require('@m31labs/gotreesitter');

const gotreesitter = executablePath();
const result = execFileSync(gotreesitter, ['query', '-json', '-l', 'kotlin', '-f', 'symbols.scm', 'Example.kt']);
```

When documents share a language and query, use `queryBatch` to run them in
one native process. It returns one result per document in input order and
rejects if a parse stops early. See the [batch query protocol](batch-protocol.md)
for the wire format.

```js
const { queryBatch } = require('@m31labs/gotreesitter');

queryBatch(['fun first() = 1\n', 'fun second() = 2\n'], {
  language: 'kotlin',
  query: '(function_declaration (simple_identifier) @name)',
}).then(console.log);
```
