import './wasm_exec.js';

let cachedRuntimePromise = null;

function unwrap(res, op) {
  if (!res || !res.ok) {
    const err = new Error(res?.error || `gotreesitter wasm ${op} failed`);
    if (res && typeof res.errorOffset === 'number') {
      err.errorOffset = res.errorOffset;
    }
    throw err;
  }
  return res;
}

function wrapApi(raw) {
  return {
    raw,
    loadBlob(name, blob, highlightQuery = '', tagsQuery = '') {
      const bytes = blob instanceof Uint8Array ? blob : new Uint8Array(blob);
      return unwrap(raw.loadBlob(name, bytes, highlightQuery, tagsQuery), 'loadBlob');
    },
    parse(name, source) {
      const res = unwrap(raw.parse(name, source), 'parse');
      return {
        sexp: res.sexp,
        hasError: Boolean(res.hasError),
        tree: res.tree ? JSON.parse(res.tree) : null,
      };
    },
    query(name, source, queryText) {
      const res = unwrap(raw.query(name, source, queryText), 'query');
      return {
        matches: res.matches || [],
        truncated: Boolean(res.truncated),
      };
    },
    highlight(name, source) {
      const res = unwrap(raw.highlight(name, source), 'highlight');
      return res.ranges || [];
    },
    open(name, documentID, source, lists) {
      return unwrap(raw.open(name, documentID, source, lists), 'open');
    },
    update(documentID, source, lists) {
      return unwrap(raw.update(documentID, source, lists), 'update');
    },
    highlightDocument(documentID, start16, end16) {
      return unwrap(raw.highlightDocument(documentID, start16, end16), 'highlightDocument').highlights;
    },
    queryDocument(documentID, queryText) {
      const res = unwrap(raw.queryDocument(documentID, queryText), 'queryDocument');
      return {
        matches: res.matches || [],
        truncated: Boolean(res.truncated),
      };
    },
    close(documentID) {
      return unwrap(raw.close(documentID), 'close');
    },
  };
}

async function instantiateWasm(wasmSource, importObject) {
  if (wasmSource instanceof ArrayBuffer || ArrayBuffer.isView(wasmSource)) {
    const bytes = wasmSource instanceof ArrayBuffer
      ? wasmSource
      : wasmSource.buffer.slice(wasmSource.byteOffset, wasmSource.byteOffset + wasmSource.byteLength);
    return WebAssembly.instantiate(bytes, importObject);
  }

  const url = wasmSource instanceof URL ? wasmSource : new URL(wasmSource, import.meta.url);
  if (url.protocol === 'file:') {
    const { readFile } = await import('node:fs/promises');
    const bytes = await readFile(url);
    return WebAssembly.instantiate(bytes, importObject);
  }
  if (typeof WebAssembly.instantiateStreaming === 'function') {
    try {
      return await WebAssembly.instantiateStreaming(fetch(url), importObject);
    } catch {
      // Fall back to ArrayBuffer when the server omits application/wasm.
    }
  }
  const resp = await fetch(url);
  if (!resp.ok) {
    throw new Error(`failed to fetch ${url}: ${resp.status} ${resp.statusText}`);
  }
  const bytes = await resp.arrayBuffer();
  return WebAssembly.instantiate(bytes, importObject);
}

/**
 * Load and initialize the gotreesitter WebAssembly runtime.
 * Works in browsers (streaming fetch) and Node.js (file URL or bytes).
 */
export async function init(wasmSource = new URL('./gotreesitter-runtime.wasm', import.meta.url)) {
  if (!cachedRuntimePromise) {
    cachedRuntimePromise = (async () => {
      const GoCtor = globalThis.Go;
      if (typeof GoCtor !== 'function') {
        throw new Error('Go WebAssembly runtime (wasm_exec.js) did not register globalThis.Go');
      }
      const go = new GoCtor();
      const { instance } = await instantiateWasm(wasmSource, go.importObject);
      // Go's WASM main blocks forever to serve JS callbacks; do not await go.run().
      go.run(instance).catch((err) => {
        cachedRuntimePromise = null;
        console.error('gotreesitter WASM runtime exited:', err);
      });
      if (!globalThis.gotreesitter) {
        throw new Error('gotreesitter WASM module did not register globalThis.gotreesitter');
      }
      return wrapApi(globalThis.gotreesitter);
    })().catch((err) => {
      cachedRuntimePromise = null;
      throw err;
    });
  }
  return cachedRuntimePromise;
}

export default { init };
