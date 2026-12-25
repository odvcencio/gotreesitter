import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { executablePath, queryBatch } = require('@m31labs/gotreesitter');
const kotlin = {
  language: 'kotlin',
  query: '(function_declaration (simple_identifier) @function.name)',
};
const documents = [
  '// café\nfun answer() = 42\n',
  Array.from({ length: 2000 }, (_, index) => `fun answer${index}() = 42\n`).join(''),
  '// No functions in this document.',
];
const expected = documents.map((input) => JSON.parse(execFileSync(executablePath(), [
  'query', '-json', '-l', kotlin.language, '-q', kotlin.query, '-',
], { input, encoding: 'utf8', maxBuffer: 4 * 1024 * 1024 })));
assert.equal(expected[0][0].captures[0].text, 'answer');
assert.equal(expected[1].length, 2000);
assert.deepEqual(await queryBatch(documents, kotlin), expected);

const budget = process.env.GOT_PARSE_MEMORY_BUDGET_MB;
try {
  process.env.GOT_PARSE_MEMORY_BUDGET_MB = '1';
  await assert.rejects(queryBatch(['first = 1\n', 'value = 1\n'.repeat(4096)], {
    language: 'python',
    query: '(identifier) @name',
  }), (error) => {
    assert.equal(error.code, 1);
    assert.match(error.message, /document 2: parse stopped early \(memory_budget\)/);
    assert.equal(JSON.parse(error.stdout)[0].captures[0].text, 'first');
    return true;
  });
} finally {
  if (budget === undefined) delete process.env.GOT_PARSE_MEMORY_BUDGET_MB;
  else process.env.GOT_PARSE_MEMORY_BUDGET_MB = budget;
}
console.log('Node batch matched the single-document results and rejected an incomplete parse.');
