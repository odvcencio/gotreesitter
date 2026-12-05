#!/usr/bin/env node

module.exports = { executablePath, queryBatch };

if (require.main === module) {
  const { spawnSync } = require('node:child_process');
  try {
    const { status, signal, error } = spawnSync(executablePath(), process.argv.slice(2), { stdio: 'inherit' });
    if (error) throw error;
    if (signal) process.kill(process.pid, signal);
    process.exitCode = status ?? 1;
  } catch (error) {
    console.error(`gotreesitter: ${error.message}`);
    process.exitCode = 1;
  }
}

function executablePath() {
  const { name, optionalDependencies } = require('./package.json');
  const { platform, arch } = process;
  const dependency = `${name}-${platform}-${arch}`;
  if (!optionalDependencies[dependency]) {
    throw new Error(`unsupported platform ${platform}/${arch}`);
  }

  const executable = platform === 'win32' ? 'gotreesitter.exe' : 'gotreesitter';
  try {
    return require.resolve(`${dependency}/${executable}`);
  } catch (cause) {
    if (cause.code !== 'MODULE_NOT_FOUND') throw cause;
    throw new Error(`missing ${dependency}; install with optional dependencies enabled`);
  }
}

async function queryBatch(sources, { language, query, signal } = {}) {
  if (!Array.isArray(sources)) throw new TypeError('sources must be an array of strings');
  if (typeof language !== 'string' || !language || typeof query !== 'string' || !query) {
    throw new TypeError('language and query must be non-empty strings');
  }
  const frames = Array.from(sources, (source) => {
    if (typeof source !== 'string') throw new TypeError('each source must be a string');
    return JSON.stringify(source) + '\n';
  });
  const documentCount = frames.length;
  const input = frames.join('');
  const { spawn } = require('node:child_process');
  const child = spawn(executablePath(), ['query', '-batch', '-batch-version', '1', '-l', language, '-q', query], {
    signal, windowsHide: true,
  });
  return new Promise((resolve, reject) => {
    const output = [];
    const diagnostics = [];
    child.once('error', reject);
    child.stdout.setEncoding('utf8').on('data', (chunk) => output.push(chunk));
    child.stderr.setEncoding('utf8').on('data', (chunk) => diagnostics.push(chunk));
    child.stdout.once('error', reject);
    child.stderr.once('error', reject);
    child.stdin.on('error', (error) => {
      if (error.code !== 'EPIPE') reject(error);
    });
    child.once('close', (code, signal) => {
      if (code !== 0) {
        const stderr = diagnostics.join('');
        reject(Object.assign(new Error(stderr.trim() || `gotreesitter exited with ${signal ?? code}`), {
          code, signal, stderr,
        }));
        return;
      }
      try {
        const stdout = output.join('');
        const results = stdout ? stdout.trimEnd().split('\n').map((line) => JSON.parse(line)) : [];
        if (results.length !== documentCount) throw new Error('gotreesitter returned the wrong number of results');
        resolve(results);
      } catch (error) {
        reject(error);
      }
    });
    child.stdin.end(input);
  });
}
