export interface WasmTreeNode {
  type: string;
  named: boolean;
  field?: string;
  missing?: boolean;
  error?: boolean;
  start: number;
  end: number;
  start16: number;
  end16: number;
  truncated?: boolean;
  children?: WasmTreeNode[];
}

export interface WasmParseResult {
  sexp: string;
  hasError: boolean;
  tree: WasmTreeNode | null;
}

export interface WasmQueryCapture {
  name: string;
  type: string;
  text: string;
  start: number;
  end: number;
  start16: number;
  end16: number;
}

export interface WasmQueryMatch {
  pattern: number;
  captures: WasmQueryCapture[];
}

export interface WasmQueryResult {
  matches: WasmQueryMatch[];
  truncated: boolean;
}

/**
 * A highlight range returned by the stateless `highlight` call.
 * `startByte` and `endByte` are UTF-8 byte offsets into the source string.
 */
export interface WasmHighlightRange {
  /** UTF-8 byte offset where the range starts. */
  startByte: number;
  /** UTF-8 byte offset where the range ends. */
  endByte: number;
  capture: string;
}

/** A row and column. In document mode the column counts UTF-16 code units. */
export interface WasmPoint {
  row: number;
  column: number;
}

/**
 * A highlight range in the `highlights` array that `open` and `update` return.
 * `start16` and `end16` are UTF-16 code-unit offsets, so they index a
 * JavaScript string directly.
 */
export interface WasmDocumentHighlightRange {
  /** UTF-16 code-unit offset where the range starts. */
  start16: number;
  /** UTF-16 code-unit offset where the range ends. */
  end16: number;
  startPoint: WasmPoint;
  endPoint: WasmPoint;
  capture: string;
  /** Index of the pattern in the highlight query that gave the range its capture. */
  patternIndex: number;
}

export interface GotreesitterWasm {
  readonly raw: Record<string, unknown>;
  loadBlob(
    name: string,
    blob: Uint8Array | ArrayBuffer,
    highlightQuery?: string,
    tagsQuery?: string,
  ): { ok: true };
  parse(name: string, source: string): WasmParseResult;
  query(name: string, source: string, queryText: string): WasmQueryResult;
  highlight(name: string, source: string): WasmHighlightRange[];
  open(name: string, documentID: string, source: string): Record<string, unknown>;
  update(documentID: string, source: string): Record<string, unknown>;
  queryDocument(documentID: string, queryText: string): WasmQueryResult;
  close(documentID: string): { ok: true };
}

export function init(wasmSource?: string | URL | ArrayBuffer | ArrayBufferView): Promise<GotreesitterWasm>;
export default { init };
