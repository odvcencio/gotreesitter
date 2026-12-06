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
  execFileSync('node', [packScript, '1.0.0-rc.3', work], { stdio: 'inherit' });
  const unpacked = join(work, 'unpacked');
  execFileSync('mkdir', ['-p', unpacked]);
  execFileSync('tar', ['-xzf', join(work, 'm31labs-gotreesitter-wasm-1.0.0-rc.3.tgz'), '-C', unpacked]);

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
  ts.close('doc1');

  console.log('wasm/npm smoke: PASS');
} finally {
  rmSync(work, { recursive: true, force: true });
}
process.exit(0);
