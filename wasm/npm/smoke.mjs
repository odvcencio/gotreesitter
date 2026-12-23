import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const repoRoot = fileURLToPath(new URL('../../', import.meta.url));
const packScript = fileURLToPath(new URL('./pack.mjs', import.meta.url));
const work = mkdtempSync(join(tmpdir(), 'gotreesitter-wasm-smoke-'));

try {
  execFileSync('node', [packScript, '1.0.0-rc.4', work], { stdio: 'inherit' });
  const unpacked = join(work, 'unpacked');
  execFileSync('mkdir', ['-p', unpacked]);
  execFileSync('tar', ['-xzf', join(work, 'm31labs-gotreesitter-wasm-1.0.0-rc.4.tgz'), '-C', unpacked]);

  const entryURL = pathToFileURL(join(unpacked, 'package', 'index.mjs')).href;
  const { init } = await import(entryURL);
  const ts = await init();

  const goBlob = readFileSync(join(repoRoot, 'grammars', 'grammar_blobs', 'go.bin'));
  ts.loadBlob('go', goBlob, '(function_declaration name: (identifier) @function)');

  const src = 'package main\nfunc hello() {}\n';
  const parsed = ts.parse('go', src);
  assert.equal(parsed.hasError, false);
  assert.equal(parsed.tree.type, 'source_file');

  const queried = ts.query('go', src, '(function_declaration name: (identifier) @name)');
  assert.equal(queried.matches.length, 1);
  assert.equal(queried.matches[0].captures[0].text, 'hello');

  const ranges = ts.highlight('go', src);
  assert.ok(ranges.length > 0);

  ts.open('go', 'doc1', src);
  ts.update('doc1', 'package main\nfunc world() {}\n');
  const updated = ts.queryDocument('doc1', '(function_declaration name: (identifier) @name)');
  assert.equal(updated.matches[0].captures[0].text, 'world');

  // An editor updates without the lists and asks for the visible lines.
  const quiet = ts.update('doc1', 'package main\nfunc there() {}\n', { highlights: false, tags: false });
  assert.deepEqual([quiet.revision, quiet.highlights, quiet.tags], [3, [], []]);
  assert.deepEqual(ts.highlightDocument('doc1', 13, 28).map((h) => [h.start16, h.end16, h.capture]), [[18, 23, 'function']]);
  ts.close('doc1');

  // Raw loadBlob boundary: invalid blob values must be rejected with
  // {ok: false} without terminating the runtime or corrupting the
  // previously loaded 'go' language.
  const revoked = Proxy.revocable(new Uint8Array(goBlob), {});
  revoked.revoke();
  const spoofedDataView = new DataView(new ArrayBuffer(4));
  Object.setPrototypeOf(spoofedDataView, Uint8Array.prototype);
  const invalidBlobs = [
    null,
    [1, 2, 3],
    { length: 5 },
    new Uint8Array(0),
    new Uint16Array([1, 2]),
    new Proxy(new Uint8Array(goBlob), {}),
    Object.create(Uint8Array.prototype),
    revoked.proxy,
    spoofedDataView,
  ];
  for (const [index, bad] of invalidBlobs.entries()) {
    const res = ts.raw.loadBlob('go', bad, '');
    assert.equal(res.ok, false, `raw loadBlob accepted invalid blob at index ${index}`);
    assert.equal(typeof res.error, 'string');
    assert.ok(res.error.length > 0);
  }

  // The previously loaded language still parses after the rejections.
  const afterInvalid = ts.parse('go', src);
  assert.equal(afterInvalid.hasError, false);
  assert.equal(afterInvalid.tree.type, 'source_file');

  // Valid raw forms still load: a clamped array and a Node Buffer (a
  // Uint8Array subclass), then parse a function declaration.
  const clamped = ts.raw.loadBlob('go', new Uint8ClampedArray(goBlob), '(function_declaration name: (identifier) @function)');
  assert.equal(clamped.ok, true);
  const buffered = ts.raw.loadBlob('go', Buffer.from(goBlob), '(function_declaration name: (identifier) @function)');
  assert.equal(buffered.ok, true);
  const funcParsed = ts.query('go', 'package main\nfunc added() {}\n', '(function_declaration name: (identifier) @name)');
  assert.equal(funcParsed.matches.length, 1);
  assert.equal(funcParsed.matches[0].captures[0].text, 'added');

  // A real Uint8Array whose own byteLength or subarray accessor throws
  // must still load through the built-in getters and a fresh copy.
  const throwingByteLength = new Uint8Array(goBlob);
  Object.defineProperty(throwingByteLength, 'byteLength', {
    get() { throw new Error('throwing byteLength'); },
  });
  const byteLengthResult = ts.raw.loadBlob('go', throwingByteLength, '(function_declaration name: (identifier) @function)');
  assert.equal(byteLengthResult.ok, true, `throwing byteLength blob rejected: ${byteLengthResult.error ?? ''}`);
  const throwingSubarray = new Uint8Array(goBlob);
  Object.defineProperty(throwingSubarray, 'subarray', {
    value() { throw new Error('throwing subarray'); },
  });
  const subarrayResult = ts.raw.loadBlob('go', throwingSubarray, '(function_declaration name: (identifier) @function)');
  assert.equal(subarrayResult.ok, true, `throwing subarray blob rejected: ${subarrayResult.error ?? ''}`);

  const finalParsed = ts.parse('go', src);
  assert.equal(finalParsed.hasError, false);
  assert.equal(finalParsed.tree.type, 'source_file');

  console.log('wasm/npm smoke: PASS');
} finally {
  rmSync(work, { recursive: true, force: true });
}
process.exit(0);
