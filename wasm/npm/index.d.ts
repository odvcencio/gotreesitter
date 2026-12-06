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

export interface WasmHighlightRange {
  startByte: number;
  endByte: number;
  capture: string;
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
