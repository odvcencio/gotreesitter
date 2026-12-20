export class ServeError extends Error {
  readonly code: string;
  constructor(code: string, message?: string);
}

export interface ClientOptions {
  executable?: string;
  timeoutMs?: number;
}

export interface TreeNode {
  type: string;
  named: boolean;
  field?: string;
  missing?: boolean;
  error?: boolean;
  start: string;
  end: string;
  start_byte: number;
  end_byte: number;
  truncated?: boolean;
  children?: TreeNode[];
}

export interface QueryCapture {
  name: string;
  type: string;
  start: string;
  end: string;
  start_byte: number;
  end_byte: number;
  text: string;
}

export interface QueryMatch {
  pattern: number;
  captures: QueryCapture[] | null;
}

export interface ParseParams {
  language?: string;
  file?: string;
  source: string;
  include_tree?: boolean;
  max_nodes?: number;
  executable?: string;
}

export interface ParseResult {
  language: string;
  has_error: boolean;
  sexp: string;
  tree?: TreeNode;
}

export interface QueryParams {
  language?: string;
  file?: string;
  query: string;
  source?: string;
  sources?: string[];
  executable?: string;
}

export interface QueryResult {
  matches?: QueryMatch[] | null;
  results?: (QueryMatch[] | null)[];
}

export interface HighlightRange {
  StartByte: number;
  EndByte: number;
  Capture: string;
  PatternIndex?: number;
}

export interface HighlightParams {
  language?: string;
  file?: string;
  source: string;
  executable?: string;
}

export interface HighlightResult {
  ranges: HighlightRange[] | null;
}

export interface TagsParams {
  language?: string;
  file?: string;
  source: string;
  executable?: string;
}

export interface OutlineParams {
  language?: string;
  file?: string;
  source: string;
  executable?: string;
}

export interface GrepMatch {
  file?: string;
  start: string;
  end: string;
  start_byte: number;
  end_byte: number;
  text: string;
}

export interface GrepParams {
  language?: string;
  file?: string;
  pattern: string;
  source: string;
  replacement?: string;
  executable?: string;
}

export interface GrepResult {
  matches?: GrepMatch[];
  output?: string;
  edits?: number;
  diagnostics?: string[];
}

export interface LoadBlobParams {
  name: string;
  path?: string;
  blob_base64?: string;
  highlight_query?: string;
  tags_query?: string;
}

export interface LoadBlobResult {
  name: string;
  symbol_count: number;
}

export interface DocumentState {
  id: string;
  language: string;
  version: number;
  has_error: boolean;
  sexp: string;
}

export interface LanguageInfo {
  name: string;
  extensions?: string[];
  has_highlight: boolean;
  has_tags: boolean;
  custom?: boolean;
}

export class Client {
  constructor(options?: ClientOptions);
  request<T = unknown>(method: string, params?: Record<string, unknown>, options?: { timeoutMs?: number }): Promise<T>;
  ping(): Promise<{ protocol_version: number }>;
  languages(): Promise<{ languages: LanguageInfo[] }>;
  loadBlob(params: LoadBlobParams): Promise<LoadBlobResult>;
  parse(params: ParseParams): Promise<ParseResult>;
  query(params: QueryParams): Promise<QueryResult>;
  highlight(params: HighlightParams): Promise<HighlightResult>;
  tags(params: TagsParams): Promise<{ tags: unknown[] | null }>;
  outline(params: OutlineParams): Promise<{ symbols: unknown[] | null; report: unknown }>;
  grep(params: GrepParams): Promise<GrepResult>;
  open(params: { id: string; language?: string; file?: string; source: string }): Promise<DocumentState>;
  edit(params: { id: string; source: string }): Promise<DocumentState>;
  queryDocument(params: { id: string; query: string }): Promise<{ id: string; version: number; matches: QueryMatch[] | null }>;
  closeDocument(id: string): Promise<{ id: string; closed: boolean }>;
  close(timeoutMs?: number): Promise<void>;
  [Symbol.asyncDispose](): Promise<void>;
}

export function executablePath(): string;
/** On a nonzero batch exit, the rejection error includes any partial raw stdout collected. */
export function queryBatch(
  sources: string[],
  options: { language: string; query: string; signal?: AbortSignal; executable?: string },
): Promise<(QueryMatch[] | null)[]>;
export function parse(params: ParseParams): Promise<ParseResult>;
export function query(params: QueryParams): Promise<QueryResult>;
export function highlight(params: HighlightParams): Promise<HighlightResult>;
export function tags(params: TagsParams): Promise<{ tags: unknown[] | null }>;
export function outline(params: OutlineParams): Promise<{ symbols: unknown[] | null; report: unknown }>;
export function grep(params: GrepParams): Promise<GrepResult>;
export function languages(options?: ClientOptions): Promise<{ languages: LanguageInfo[] }>;
