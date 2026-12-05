import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const npm = process.argv[2];
const packageName = '@m31labs/gotreesitter';
const nativePackage = `${packageName}-${process.platform}-${process.arch}`;
const manifestPath = (name) => join('node_modules', name, 'package.json');
const launcher = JSON.parse(readFileSync(manifestPath(packageName), 'utf8'));
const installed = Object.keys(launcher.optionalDependencies).filter((name) => existsSync(manifestPath(name)));
assert.deepEqual(installed, [nativePackage], 'npm must install exactly the native companion package');
const native = JSON.parse(readFileSync(manifestPath(nativePackage), 'utf8'));
assert.equal(native.version, launcher.version);
assert.deepEqual(native.os, [process.platform]);
assert.deepEqual(native.cpu, [process.arch]);

const bin = process.platform === 'win32' ? 'gotreesitter.cmd' : 'gotreesitter';
assert.ok(existsSync(join('node_modules', '.bin', bin)), 'npm did not install the gotreesitter command');

writeFileSync('function.scm', '(function_declaration (simple_identifier) @function.name)\n');
const json = execFileSync(process.execPath, [
  npm, 'exec', '--offline', '--', 'gotreesitter', 'query', '-json', '-l', 'kotlin', '-f', 'function.scm', '-',
], { input: 'fun answer() = 42\n', encoding: 'utf8' });
const matches = JSON.parse(json);
assert.deepEqual(matches, [{
  pattern: 0,
  captures: [{
    name: 'function.name',
    type: 'simple_identifier',
    start: '1:5',
    end: '1:11',
    start_byte: 4,
    end_byte: 10,
    text: 'answer',
  }],
}]);
console.log(`Kotlin query captured ${matches[0].captures[0].text} as @function.name (bytes 4–10).`);
