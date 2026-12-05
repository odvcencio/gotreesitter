import { execFileSync } from 'node:child_process';
import { accessSync, constants, copyFileSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { delimiter, join, resolve } from 'node:path';

const [npmCLI, smoke, ...packages] = process.argv.slice(2);
if (!npmCLI || !smoke || packages.length === 0) {
  throw new Error('Usage: node smoke-install.mjs NPM_CLI_JS CHECK_MJS PACKAGE [PACKAGE ...]');
}

const compilers = ['go', 'cc', 'c++', 'gcc', 'g++', 'clang', 'clang++', 'clang-cl', 'cl', 'zig'];
const windows = process.platform === 'win32';
const extensions = windows ? (process.env.PATHEXT || '.EXE;.CMD;.BAT;.COM').split(';') : [''];
for (const directory of (process.env.PATH || '').split(delimiter)) {
  for (const tool of compilers) {
    for (const extension of extensions) {
      const candidate = join(directory.replace(/^"(.*)"$/, '$1'), tool + extension);
      try {
        accessSync(candidate, constants.X_OK);
      } catch {
        continue;
      }
      throw new Error(`Compiler available on PATH: ${candidate}`);
    }
  }
}

const project = mkdtempSync(join(tmpdir(), 'npm-install-smoke-'));
try {
  writeFileSync(join(project, 'package.json'), '{"private":true}\n');
  copyFileSync(resolve(smoke), join(project, 'check.mjs'));
  const env = {
    ...process.env,
    npm_config_cache: join(project, 'cache'),
    npm_config_userconfig: join(project, 'user.npmrc'),
    npm_config_globalconfig: join(project, 'global.npmrc'),
    npm_config_ignore_scripts: 'true',
  };
  const options = { cwd: project, env, stdio: 'inherit' };
  const npm = resolve(npmCLI);
  console.log(`${process.platform}/${process.arch}, Node ${process.version}, compiler-free PATH`);
  execFileSync(process.execPath, [
    npm, 'install', '--ignore-scripts', '--include=optional', '--no-audit', '--no-fund', '--', ...packages,
  ], options);
  execFileSync(process.execPath, ['check.mjs', npm], { ...options, timeout: 60_000 });
  console.log('Compiler-free npm install and package smoke check passed.');
} finally {
  rmSync(project, { recursive: true, force: true, maxRetries: 3 });
}
