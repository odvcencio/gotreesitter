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
  constructor({ executable, timeoutMs } = {}) {
    this._executable = executable || null;
    this._timeoutMs = timeoutMs || 0;
    this._child = null;
    this._nextId = 1;
    this._pending = new Map();
    this._timedOut = new Set();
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

    // A failed process can emit data or close after a replacement starts.
    // Keep its partial lines and diagnostics local to that process.
    let buffer = '';
    const stderr = [];
    let stderrBytes = 0;
    const failChild = (err, terminate = false) => {
      if (this._child !== child) return;
      this._child = null;
      for (const entry of this._pending.values()) {
        if (entry.timer) clearTimeout(entry.timer);
        entry.reject(err);
      }
      this._pending.clear();
      this._timedOut.clear();
      if (terminate) {
        try { child.kill(); } catch {}
      }
    };

    child.once('error', (err) => failChild(err));
    child.stderr.setEncoding('utf8').on('data', (chunk) => {
      const cap = 64 * 1024;
      if (stderrBytes >= cap) return;
      let buf = Buffer.from(chunk, 'utf8');
      const remaining = cap - stderrBytes;
      if (buf.length > remaining) buf = buf.subarray(0, remaining);
      stderr.push(buf.toString('utf8'));
      stderrBytes += buf.length;
    });
    child.stdin.on('error', (err) => {
      if (err.code !== 'EPIPE') failChild(err, true);
    });
    child.stdout.setEncoding('utf8').on('data', (chunk) => {
      if (this._child !== child) return;
      buffer += chunk;
      let idx;
      while ((idx = buffer.indexOf('\n')) !== -1) {
        const line = buffer.slice(0, idx).trim();
        buffer = buffer.slice(idx + 1);
        if (!line) continue;
        let msg;
        try {
          msg = JSON.parse(line);
        } catch (err) {
          failChild(new Error(`gotreesitter serve returned invalid JSON: ${err.message}`), true);
          return;
        }
        const entry = this._pending.get(msg?.id);
        if (!entry) {
          if (this._timedOut.delete(msg?.id)) {
            continue;
          }
          if (this._pending.size > 0 && !this._closed) {
            failChild(new Error(`gotreesitter serve protocol mismatch: unexpected response id ${JSON.stringify(msg?.id)}`), true);
          }
          continue;
        }
        this._pending.delete(msg.id);
        if (entry.timer) clearTimeout(entry.timer);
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
      if (this._child !== child) return;
      if (this._pending.size > 0) {
        const diagnostic = stderr.join('').trim();
        failChild(new Error(diagnostic || `gotreesitter serve exited with ${signal ?? code}`));
      } else {
        this._child = null;
      }
    });
    return child;
  }

  request(method, params, options) {
    const child = this._ensureStarted();
    const id = this._nextId++;
    const payload = params === undefined ? { id, method } : { id, method, params };
    const effectiveTimeout = options?.timeoutMs ?? this._timeoutMs;
    return new Promise((resolve, reject) => {
      const entry = { resolve, reject, timer: null };
      if (effectiveTimeout > 0) {
        entry.timer = setTimeout(() => {
          if (this._pending.delete(id)) {
            if (this._timedOut.size >= 1024) {
              this._timedOut.delete(this._timedOut.values().next().value);
            }
            this._timedOut.add(id);
            reject(new Error(`gotreesitter serve request ${method} timed out after ${effectiveTimeout}ms`));
          }
        }, effectiveTimeout);
        entry.timer.unref?.();
      }
      this._pending.set(id, entry);
      child.stdin.write(JSON.stringify(payload) + '\n', (err) => {
        if (err && this._pending.has(id)) {
          this._pending.delete(id);
          if (entry.timer) clearTimeout(entry.timer);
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

  async close(timeoutMs = 5000) {
    if (this._closed) return;
    this._closed = true;
    const child = this._child;
    if (!child) return;
    const id = this._nextId++;
    let timer = null;
    let onClose = null;
    let timedOut = false;
    try {
      const shutdownPromise = new Promise((resolve) => {
        this._pending.set(id, { resolve, reject: resolve, timer: null });
        try {
          child.stdin.end(JSON.stringify({ id, method: 'shutdown' }) + '\n');
        } catch {
          resolve();
        }
      });
      const closePromise = new Promise((resolve) => {
        if (child.exitCode !== null || child.signalCode !== null) {
          resolve();
          return;
        }
        onClose = () => resolve();
        child.once('close', onClose);
      });
      const timeoutPromise = new Promise((resolve) => {
        timer = setTimeout(() => {
          timedOut = true;
          try { child.kill(); } catch {}
          resolve();
        }, timeoutMs);
        timer.unref?.();
      });
      await Promise.race([shutdownPromise, closePromise, timeoutPromise]);
    } catch {
      try { child.kill(); } catch {}
    } finally {
      if (timer) clearTimeout(timer);
      if (onClose) {
        try { child.removeListener('close', onClose); } catch {}
      }
      const entry = this._pending.get(id);
      if (entry) {
        this._pending.delete(id);
        if (entry.timer) clearTimeout(entry.timer);
      }
      if (timedOut) {
        try { child.kill(); } catch {}
      }
    }
  }
}

if (typeof Symbol.asyncDispose === 'symbol') {
  Client.prototype[Symbol.asyncDispose] = Client.prototype.close;
}

async function withOneShot(options, fn) {
  const { executable, timeoutMs, ...rest } = options || {};
  const client = new Client({ executable, timeoutMs });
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
        const stdout = output.join('');
        const stderr = diagnostics.join('');
        reject(Object.assign(new Error(stderr.trim() || `gotreesitter exited with ${signal ?? code}`), {
          code, signal, stderr, stdout,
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
