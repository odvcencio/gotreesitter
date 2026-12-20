import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import pkg from './gotreesitter.cjs';

const { Client } = pkg;

function writeStub(dir, name, lines) {
  const file = path.join(dir, name);
  fs.writeFileSync(file, ['#!/usr/bin/env node', "'use strict';", ...lines, ''].join('\n'), {
    mode: 0o755,
  });
  fs.chmodSync(file, 0o755);
  return file;
}

async function main() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'gotreesitter-client-unit-'));
  try {
    const ignoreStub = writeStub(dir, 'ignore-shutdown', [
      "process.stdin.setEncoding('utf8');",
      "process.stdin.on('data', () => {});",
      'setInterval(() => {}, 1000);',
    ]);

    const mismatchStub = writeStub(dir, 'mismatch', [
      "process.stdin.setEncoding('utf8');",
      "let buffer = '';",
      "process.stdin.on('data', (chunk) => {",
      '  buffer += chunk;',
      '  let idx;',
      "  while ((idx = buffer.indexOf('\\n')) !== -1) {",
      '    const line = buffer.slice(0, idx);',
      '    buffer = buffer.slice(idx + 1);',
      '    if (!line.trim()) continue;',
      '    try { JSON.parse(line); } catch { continue; }',
      "    process.stdout.write(JSON.stringify({ id: 999999, ok: true, result: {} }) + '\\n');",
      '  }',
      '});',
      'setInterval(() => {}, 1000);',
    ]);

    // Test 1: close(150) against a child that ignores shutdown resolves promptly.
    {
      const client = new Client({ executable: ignoreStub });
      try {
        // Start the child without awaiting a response (the stub never replies).
        client.ping().catch(() => {});
        await new Promise((resolve) => setTimeout(resolve, 50));
        const start = performance.now();
        await client.close(150);
        const elapsed = performance.now() - start;
        assert.ok(elapsed < 1500, `close(150) took ${elapsed}ms, expected < 1500ms`);
      } finally {
        await client.close(150);
      }
    }

    // Test 2: mismatched response id rejects promptly with protocol mismatch.
    {
      const client = new Client({ executable: mismatchStub });
      try {
        const start = performance.now();
        await assert.rejects(client.ping(), /protocol mismatch/);
        const elapsed = performance.now() - start;
        assert.ok(elapsed < 1500, `protocol mismatch rejection took ${elapsed}ms, expected < 1500ms`);
      } finally {
        await client.close(150);
      }
    }

    // Test 3: per-call timeoutMs against a silent child rejects with timeout error.
    {
      const client = new Client({ executable: ignoreStub });
      try {
        const start = performance.now();
        await assert.rejects(
          client.request('ping', undefined, { timeoutMs: 120 }),
          /timed out after 120ms/,
        );
        const elapsed = performance.now() - start;
        assert.ok(elapsed < 1500, `timeout rejection took ${elapsed}ms, expected < 1500ms`);
      } finally {
        await client.close(150);
      }
    }

    // The first worker fails. Its pending output and close event must
    // leave the replacement worker's first response intact.
    for (const [name, failure, expected] of [
      ['invalid-json', "process.stdout.write('{not-json}\\n');", /invalid JSON/],
      ['partial-line', "process.stdout.write('{', () => process.exit(9));", /exited with 9/],
    ]) {
      const stub = writeStub(dir, name, [
        "const lines = require('node:readline').createInterface({ input: process.stdin });",
        "lines.on('line', (line) => {",
        '  const { id } = JSON.parse(line);',
        '  if (id === 1) {',
        '    ' + failure,
        '    return;',
        '  }',
        "  process.stdout.write(JSON.stringify({ id, ok: true, result: 'restarted' }) + '\\n');",
        '});',
      ]);
      const client = new Client({ executable: stub, timeoutMs: 2000 });
      const failed = client.ping();
      const first = client._child;
      try {
        await assert.rejects(failed, expected);
        if (name === 'invalid-json') assert.ok(first.killed, 'malformed worker was left running');
        assert.equal(await client.ping(), 'restarted');
      } finally {
        if (first.exitCode === null && first.signalCode === null) first.kill();
        await client.close(150);
      }
    }

    // A failed batch preserves the raw output of completed documents.
    {
      const batchFailureStub = writeStub(dir, 'batch-failure', [
        'process.stdin.resume();',
        "process.stdin.on('end', () => {",
        "  process.stdout.write('[]\\n');",
        "  process.stderr.write('stopped on document 2\\n');",
        '  process.exitCode = 7;',
        '});',
      ]);
      await assert.rejects(
        pkg.queryBatch(['document 1', 'document 2'], {
          executable: batchFailureStub, language: 'test', query: '(identifier)',
        }),
        (error) => {
          assert.equal(error.code, 7);
          assert.equal(error.signal, null);
          assert.equal(error.stderr, 'stopped on document 2\n');
          assert.equal(error.stdout, '[]\n');
          assert.equal(error.message, 'stopped on document 2');
          return true;
        },
      );
    }

    // A late response for a timed-out request must not kill an unrelated
    // in-flight request with a protocol mismatch.
    {
      const lateStub = writeStub(dir, 'late-timeout', [
        "const lines = require('node:readline').createInterface({ input: process.stdin });",
        'let firstId = null;',
        "lines.on('line', (line) => {",
        '  const { id } = JSON.parse(line);',
        '  if (firstId === null) {',
        '    firstId = id;',
        '    return;',
        '  }',
        '  setTimeout(() => {',
        "    process.stdout.write(JSON.stringify({ id: firstId, ok: true, result: 'late' }) + '\\n');",
        "    process.stdout.write(JSON.stringify({ id, ok: true, result: 'second-ok' }) + '\\n');",
        '  }, 40);',
        '});',
      ]);
      const client = new Client({ executable: lateStub, timeoutMs: 2000 });
      try {
        await assert.rejects(client.request('ping', undefined, { timeoutMs: 60 }), /timed out after 60ms/);
        const second = await client.request('ping', undefined, { timeoutMs: 1000 });
        assert.equal(second, 'second-ok');
      } finally {
        await client.close(150);
      }
    }

    console.log('npm client-unit: PASS');
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

main().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
