import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { performance } from 'node:perf_hooks';

const paths = process.argv.slice(2);
if (paths.length !== 2) {
  throw new Error('Usage: node bench-query.mjs BASELINE CANDIDATE');
}
const commands = paths.map(resolveCommand);
const scratch = mkdtempSync(join(tmpdir(), 'gotreesitter-query-bench-'));
const query = join(scratch, 'functions.scm');
const env = { ...process.env, GOT_PARSE_MEMORY_BUDGET_MB: '', GOT_PARSE_MEMORY_HARD_CEILING_MB: '' };

function resolveCommand(path) {
  const executable = resolve(path);
  return executable.endsWith('.cjs') ? [process.execPath, executable] : [executable];
}

function invoke([command, ...prefix], source, captureOutput) {
  const start = performance.now();
  const run = spawnSync(command, [...prefix, 'query', '-json', '-l', 'kotlin', '-f', query, '-'], {
    input: source,
    encoding: 'utf8',
    env,
    stdio: ['pipe', captureOutput ? 'pipe' : 'ignore', 'pipe'],
    timeout: 15_000,
  });
  const milliseconds = performance.now() - start;
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  return captureOutput ? JSON.parse(run.stdout) : milliseconds;
}

function summary(values) {
  values.sort((a, b) => a - b);
  const middle = values.length / 2;
  const median = (values[middle - 1] + values[middle]) / 2;
  const p95 = values[Math.ceil(0.95 * values.length) - 1];
  return { medianMs: Number(median.toFixed(2)), p95Ms: Number(p95.toFixed(2)) };
}

try {
  writeFileSync(query, '(function_declaration (simple_identifier) @function.name)\n');
  const samples = 30;
  const workloads = [1, 2000].map((functions) => {
    const source = Array.from({ length: functions }, (_, i) => `fun answer${i}() = 42\n`).join('');
    const expected = invoke(commands[0], source, true);
    assert.equal(expected.length, functions);
    assert.deepEqual(invoke(commands[1], source, true), expected);

    for (let warmup = 0; warmup < 3; warmup++) {
      for (const command of commands) invoke(command, source, false);
    }
    const results = [[], []];
    for (let sample = 0; sample < samples; sample++) {
      for (const index of sample % 2 === 0 ? [0, 1] : [1, 0]) {
        results[index].push(invoke(commands[index], source, false));
      }
    }
    return {
      functions,
      sourceBytes: Buffer.byteLength(source),
      baseline: summary(results[0]),
      candidate: summary(results[1]),
    };
  });
  console.log(JSON.stringify({
    platform: process.platform,
    arch: process.arch,
    node: process.version,
    samples,
    workloads,
  }, null, 2));
} finally {
  rmSync(scratch, { recursive: true, force: true, maxRetries: 3 });
}
