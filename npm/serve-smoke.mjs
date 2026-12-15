import assert from 'node:assert/strict';
import { Client, ServeError, parse, queryBatch } from './gotreesitter.mjs';

const executable = process.env.GOTREESITTER_BIN;
if (!executable) {
  throw new Error('Set GOTREESITTER_BIN to the path of a gotreesitter executable');
}

const oneShot = await parse({
  executable,
  language: 'go',
  source: 'package main\nfunc hi() {}\n',
  include_tree: true,
});
assert.equal(oneShot.language, 'go');
assert.equal(oneShot.has_error, false);
assert.equal(oneShot.tree.type, 'source_file');

const client = new Client({ executable });
try {
  const pong = await client.ping();
  assert.equal(pong.protocol_version, 1);

  const q = await client.query({
    language: 'go',
    query: '(function_declaration name: (identifier) @name)',
    sources: ['package p\nfunc a() {}\n', 'package p\nfunc b() {}\n'],
  });
  assert.equal(q.results.length, 2);
  assert.equal(q.results[0][0].captures[0].text, 'a');
  assert.equal(q.results[1][0].captures[0].text, 'b');

  const g = await client.grep({
    language: 'go',
    pattern: 'add($A, $B)',
    source: 'package p\nfunc f(){ _ = add(1, 2) }\n',
    replacement: 'sum($A, $B)',
  });
  assert.match(g.output, /sum\(1, 2\)/);

  await client.open({ id: 'd1', language: 'go', source: 'package p\nfunc first() {}\n' });
  const before = await client.queryDocument({ id: 'd1', query: '(function_declaration name: (identifier) @name)' });
  assert.equal(before.matches[0].captures[0].text, 'first');

  const edited = await client.edit({ id: 'd1', source: 'package p\nfunc second() {}\n' });
  assert.equal(edited.version, 2);
  const after = await client.queryDocument({ id: 'd1', query: '(function_declaration name: (identifier) @name)' });
  assert.equal(after.matches[0].captures[0].text, 'second');

  await client.closeDocument('d1');
  await assert.rejects(
    () => client.queryDocument({ id: 'd1', query: '(identifier) @x' }),
    (err) => err instanceof ServeError && err.code === 'document_not_found',
  );
} finally {
  await client.close();
}

const batch = await queryBatch(['package p\nfunc x() {}\n', 'package p\nfunc y() {}\n'], {
  executable,
  language: 'go',
  query: '(function_declaration name: (identifier) @name)',
});
assert.equal(batch.length, 2);
assert.equal(batch[0][0].captures[0].text, 'x');
assert.equal(batch[1][0].captures[0].text, 'y');

console.log('npm serve-smoke: PASS');
