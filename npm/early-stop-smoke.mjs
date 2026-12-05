import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const npm = process.argv[2];
const env = { ...process.env, GOT_PARSE_MEMORY_BUDGET_MB: '1' };

function run(args) {
  const result = spawnSync(process.execPath, [npm, 'exec', '--offline', '--', 'gotreesitter', ...args], {
    encoding: 'utf8',
    env,
    timeout: 15_000,
  });
  assert.ifError(result.error);
  assert.equal(result.status, 1, `${args[0]} must fail when parsing stops: ${result.stderr}`);
  return result;
}

const source = 'value = 1\n'.repeat(1024);
writeFileSync('large.py', source);
writeFileSync('identifiers.scm', '(identifier) @name\n');
const parsed = run(['parse', '-json', 'large.py']);
assert.equal(JSON.parse(parsed.stdout).stopped_early, true);
assert.match(parsed.stderr, /parse stopped early \(memory_budget\)/);

const injected = '```python\n' + 'value = 1; '.repeat(1023) + 'value = 1\n```\n';
writeFileSync('fenced.md', injected);
for (const args of [
  ['query', '-json', '-f', 'identifiers.scm', 'large.py'],
  ['highlight', '-json', 'large.py'],
  ['highlight', '-json', 'fenced.md'],
  ['tags', '-json', 'large.py'],
  ['outline', '-json', 'large.py'],
  ['grep', 'value = 1', 'large.py'],
  ['grep', '-w', '-r', 'value = 2', 'value = 1', 'large.py'],
]) {
  const result = run(args);
  assert.equal(result.stdout, '', `unexpected partial output from ${args[0]}`);
  assert.match(result.stderr, /memory_budget/);
}
assert.equal(readFileSync('large.py', 'utf8'), source);

const small = 'value = 1\n'.repeat(100);
writeFileSync('grow.py', small);
const replacement = 'value = 1; '.repeat(32) + 'value = 1';
const rewrite = run(['grep', '-w', '-r', replacement, 'value = 1', 'grow.py']);
assert.equal(rewrite.stdout, '');
assert.match(rewrite.stderr, /validate rewrite:.*memory_budget/);
assert.equal(readFileSync('grow.py', 'utf8'), small);

const corpus = join('fixtures', 'python', 'test', 'corpus');
mkdirSync(corpus, { recursive: true });
writeFileSync(join(corpus, 'stop.txt'),
  '==================\nEarly stop with :error\n:error\n==================\n\n' +
  source + '\n------------------\n\n');
const tested = run(['test', '--root', 'fixtures', '--langs', 'python', '-v']);
assert.match(tested.stdout, /FAIL \[go_parse_error\]/);
assert.match(tested.stdout, /memory_budget/);

console.log('Early stops failed across the CLI, including injected highlighting and rewrite validation.');

const { default: gotreesitter } = await import('@m31labs/gotreesitter');
const executable = gotreesitter.executablePath();
writeFileSync('functions.scm', '(function_declaration (simple_identifier) @function.name)\n');
const direct = spawnSync(executable, ['query', '-json', '-l', 'kotlin', '-f', 'functions.scm', '-'], {
  input: 'fun answer() = 42\n',
  encoding: 'utf8',
  timeout: 15_000,
});
assert.ifError(direct.error);
assert.equal(direct.status, 0, direct.stderr);
const captures = JSON.parse(direct.stdout).flatMap((match) => match.captures);
assert.equal(captures.length, 1);
assert.equal(captures[0].text, 'answer');
assert.equal(captures[0].name, 'function.name');
console.log('Direct execution through the npm executablePath API captured answer.');
