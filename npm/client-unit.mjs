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

    console.log('npm client-unit: PASS');
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

main().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
