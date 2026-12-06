#!/usr/bin/env node

'use strict';

class ServeError extends Error {
  constructor(code, message) {
    super(message || code);
    this.name = 'ServeError';
    this.code = code;
  }
}

class Client {
  constructor({ executable } = {}) {
    this._executable = executable || null;
    this._child = null;
    this._nextId = 1;
    this._pending = new Map();
    this._buffer = '';
    this._stderr = [];
    this._closed = false;
  }

  _ensureStarted() {
    if (this._closed) {
      throw new Error('gotreesitter client is closed');
    }
    if (this._child) {
      return this._child;
    }
    const { spawn } = require('node:child_process');
    const bin = this._executable || executablePath();
    const child = spawn(bin, ['serve', '-protocol-version', '1'], {
      windowsHide: true,
    });
    this._child = child;

    const failAll = (err) => {
      this._child = null;
      for (const { reject } of this._pending.values()) {
        reject(err);
      }
      this._pending.clear();
    };

    child.once('error', failAll);
    child.stderr.setEncoding('utf8').on('data', (chunk) => this._stderr.push(chunk));
    child.stdin.on('error', (err) => {
      if (err.code !== 'EPIPE') failAll(err);
    });
    child.stdout.setEncoding('utf8').on('data', (chunk) => {
      this._buffer += chunk;
      let idx;
      while ((idx = this._buffer.indexOf('\n')) !== -1) {
        const line = this._buffer.slice(0, idx).trim();
        this._buffer = this._buffer.slice(idx + 1);
        if (!line) continue;
        let msg;
        try {
          msg = JSON.parse(line);
        } catch (err) {
          failAll(new Error(`gotreesitter serve returned invalid JSON: ${err.message}`));
          return;
        }
        const entry = this._pending.get(msg.id);
        if (!entry) continue;
        this._pending.delete(msg.id);
        if (msg.ok) {
          entry.resolve(msg.result);
        } else {
          const code = msg.error?.code || 'internal_error';
          const message = msg.error?.message || 'gotreesitter serve error';
          entry.reject(new ServeError(code, message));
        }
      }
    });
    child.once('close', (code, signal) => {
      if (this._pending.size > 0) {
        const stderr = this._stderr.join('').trim();
        failAll(new Error(stderr || `gotreesitter serve exited with ${signal ?? code}`));
      } else {
        this._child = null;
      }
    });
    return child;
  }

  request(method, params) {
    const child = this._ensureStarted();
    const id = this._nextId++;
    const payload = params === undefined ? { id, method } : { id, method, params };
    return new Promise((resolve, reject) => {
      this._pending.set(id, { resolve, reject });
      child.stdin.write(JSON.stringify(payload) + '\n', (err) => {
        if (err && this._pending.has(id)) {
          this._pending.delete(id);
          reject(err);
        }
      });
    });
  }

  ping() { return this.request('ping'); }
  languages() { return this.request('languages'); }
  loadBlob(params) { return this.request('load_blob', params); }
  parse(params) { return this.request('parse', params); }
  query(params) { return this.request('query', params); }
  highlight(params) { return this.request('highlight', params); }
  tags(params) { return this.request('tags', params); }
  outline(params) { return this.request('outline', params); }
  grep(params) { return this.request('grep', params); }
  open(params) { return this.request('open', params); }
  edit(params) { return this.request('edit', params); }
  queryDocument(params) { return this.request('query_document', params); }
  closeDocument(id) { return this.request('close', { id }); }

  async close() {
    if (this._closed) return;
    this._closed = true;
    const child = this._child;
    if (!child) return;
    try {
      const id = this._nextId++;
      await new Promise((resolve) => {
        this._pending.set(id, { resolve, reject: resolve });
        child.stdin.end(JSON.stringify({ id, method: 'shutdown' }) + '\n');
      });
    } catch {
      child.kill();
    }
  }
}

if (typeof Symbol.asyncDispose === 'symbol') {
  Client.prototype[Symbol.asyncDispose] = Client.prototype.close;
}

async function withOneShot(options, fn) {
  const { executable, ...rest } = options || {};
  const client = new Client({ executable });
  try {
    return await fn(client, rest);
  } finally {
    await client.close();
  }
}

const parse = (params) => withOneShot(params, (c, rest) => c.parse(rest));
const query = (params) => withOneShot(params, (c, rest) => c.query(rest));
const highlight = (params) => withOneShot(params, (c, rest) => c.highlight(rest));
const tags = (params) => withOneShot(params, (c, rest) => c.tags(rest));
const outline = (params) => withOneShot(params, (c, rest) => c.outline(rest));
const grep = (params) => withOneShot(params, (c, rest) => c.grep(rest));
const languages = (options) => withOneShot(options, (c) => c.languages());

module.exports = {
  Client,
  ServeError,
  executablePath,
  queryBatch,
  parse,
  query,
  highlight,
  tags,
  outline,
  grep,
  languages,
};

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
  if (process.env.GOTREESITTER_BIN) {
    return process.env.GOTREESITTER_BIN;
  }
  const { name, optionalDependencies } = require('./package.json');
  const { platform, arch } = process;
  const dependency = `${name}-${platform}-${arch}`;
  if (!optionalDependencies || !optionalDependencies[dependency]) {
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

async function queryBatch(sources, { language, query: pattern, signal, executable } = {}) {
  if (!Array.isArray(sources)) throw new TypeError('sources must be an array of strings');
  if (typeof language !== 'string' || !language || typeof pattern !== 'string' || !pattern) {
    throw new TypeError('language and query must be non-empty strings');
  }
  const frames = Array.from(sources, (source) => {
    if (typeof source !== 'string') throw new TypeError('each source must be a string');
    return JSON.stringify(source) + '\n';
  });
  const documentCount = frames.length;
  const input = frames.join('');
  const { spawn } = require('node:child_process');
  const bin = executable || executablePath();
  const child = spawn(bin, ['query', '-batch', '-batch-version', '1', '-l', language, '-q', pattern], {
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
