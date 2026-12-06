//! Run the gotreesitter CLI with batch query protocol v1 or persistent serve protocol v1.

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::env;
use std::error::Error;
use std::fmt;
use std::io::{self, BufRead, BufReader, BufWriter, Write};
use std::path::{Path, PathBuf};
use std::process::{Child, ChildStdin, ChildStdout, Command, ExitStatus, Stdio};
use std::thread;

/// A client for an installed gotreesitter executable.
#[derive(Debug, Clone)]
pub struct Client {
    executable: PathBuf,
}

impl Client {
    /// Use an executable path supplied by the caller.
    pub fn new(executable: impl Into<PathBuf>) -> Self {
        Self {
            executable: executable.into(),
        }
    }

    /// Resolve the executable from `GOTREESITTER_BIN`, falling back to `gotreesitter` on `PATH`.
    pub fn from_env() -> Self {
        if let Some(bin) = env::var_os("GOTREESITTER_BIN") {
            if !bin.is_empty() {
                return Self::new(bin);
            }
        }
        let default_name = if cfg!(windows) {
            "gotreesitter.exe"
        } else {
            "gotreesitter"
        };
        Self::new(default_name)
    }

    /// Start a persistent `gotreesitter serve` worker process that caches decoded
    /// grammars, parsers, and compiled queries across requests.
    pub fn serve(&self) -> Result<Session, QueryError> {
        Session::spawn(&self.executable)
    }

    /// Query UTF-8 documents in order, using one process for the whole batch.
    /// A failed process returns its exit status and diagnostics.
    pub fn query_batch(
        &self,
        language: &str,
        query: &str,
        sources: &[&str],
    ) -> Result<Vec<DocumentMatches>, QueryError> {
        let mut child = Command::new(&self.executable)
            .args([
                "query",
                "-batch",
                "-batch-version",
                "1",
                "-l",
                language,
                "-q",
                query,
            ])
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(QueryError::Io)?;
        let stdin = child.stdin.take().expect("piped child stdin");

        // Drain stdout and stderr while writing input so a full pipe cannot stall the batch.
        let (output, written) = thread::scope(|scope| {
            let writer = scope.spawn(move || -> io::Result<()> {
                let mut stdin = BufWriter::new(stdin);
                for source in sources {
                    serde_json::to_writer(&mut stdin, source).map_err(io::Error::other)?;
                    stdin.write_all(b"\n")?;
                }
                stdin.flush()
            });
            let output = child.wait_with_output();
            (output, writer.join().expect("batch input writer panicked"))
        });
        let output = output.map_err(QueryError::Io)?;
        if !output.status.success() {
            return Err(QueryError::Exit {
                status: output.status,
                stderr: String::from_utf8_lossy(&output.stderr).into_owned(),
            });
        }
        written.map_err(QueryError::Io)?;
        decode_results(&output.stdout, sources.len())
    }
}

/// Persistent worker session backed by `gotreesitter serve -protocol-version 1`.
pub struct Session {
    child: Child,
    stdin: Option<BufWriter<ChildStdin>>,
    stdout: BufReader<ChildStdout>,
    next_id: u64,
    closed: bool,
}

#[derive(Serialize)]
struct ServeRequest<'a> {
    id: u64,
    method: &'a str,
    #[serde(skip_serializing_if = "Option::is_none")]
    params: Option<Value>,
}

#[derive(Deserialize)]
struct ServeResponse {
    ok: bool,
    result: Option<Value>,
    error: Option<ServeErrorBody>,
}

#[derive(Deserialize)]
struct ServeErrorBody {
    code: String,
    message: String,
}

impl Session {
    fn spawn(executable: &Path) -> Result<Self, QueryError> {
        let mut child = Command::new(executable)
            .args(["serve", "-protocol-version", "1"])
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()
            .map_err(QueryError::Io)?;
        let stdin = BufWriter::new(child.stdin.take().expect("piped serve stdin"));
        let stdout = BufReader::new(child.stdout.take().expect("piped serve stdout"));
        Ok(Self {
            child,
            stdin: Some(stdin),
            stdout,
            next_id: 1,
            closed: false,
        })
    }

    /// Send a raw serve protocol v1 request and decode its `result` payload.
    pub fn request(&mut self, method: &str, params: Option<Value>) -> Result<Value, QueryError> {
        if self.closed {
            return Err(QueryError::Protocol("session is closed".into()));
        }
        let id = self.next_id;
        self.next_id += 1;
        let stdin = self
            .stdin
            .as_mut()
            .ok_or_else(|| QueryError::Protocol("session stdin closed".into()))?;
        let req = ServeRequest { id, method, params };
        serde_json::to_writer(&mut *stdin, &req).map_err(io::Error::other).map_err(QueryError::Io)?;
        stdin.write_all(b"\n").map_err(QueryError::Io)?;
        stdin.flush().map_err(QueryError::Io)?;

        let mut line = String::new();
        let n = self.stdout.read_line(&mut line).map_err(QueryError::Io)?;
        if n == 0 {
            let status = self.child.wait().map_err(QueryError::Io)?;
            return Err(QueryError::Exit {
                status,
                stderr: String::new(),
            });
        }
        let resp: ServeResponse = serde_json::from_str(&line)
            .map_err(|err| QueryError::Protocol(format!("invalid JSON response: {err}")))?;
        if resp.ok {
            Ok(resp.result.unwrap_or(Value::Null))
        } else {
            let err = resp.error.unwrap_or(ServeErrorBody {
                code: "internal_error".into(),
                message: "gotreesitter serve error".into(),
            });
            Err(QueryError::Serve {
                code: err.code,
                message: err.message,
            })
        }
    }

    pub fn ping(&mut self) -> Result<u64, QueryError> {
        let v = self.request("ping", None)?;
        v.get("protocol_version")
            .and_then(Value::as_u64)
            .ok_or_else(|| QueryError::Protocol("missing protocol_version".into()))
    }

    pub fn languages(&mut self) -> Result<Vec<LanguageInfo>, QueryError> {
        let v = self.request("languages", None)?;
        let list = v
            .get("languages")
            .cloned()
            .ok_or_else(|| QueryError::Protocol("missing languages array".into()))?;
        serde_json::from_value(list)
            .map_err(|e| QueryError::Protocol(format!("decode languages: {e}")))
    }

    pub fn load_blob_path(
        &mut self,
        name: &str,
        path: &Path,
    ) -> Result<LoadBlobResult, QueryError> {
        let v = self.request(
            "load_blob",
            Some(json!({ "name": name, "path": path.to_string_lossy() })),
        )?;
        serde_json::from_value(v)
            .map_err(|e| QueryError::Protocol(format!("decode load_blob: {e}")))
    }

    pub fn parse(
        &mut self,
        language: &str,
        source: &str,
        include_tree: bool,
    ) -> Result<ParseResult, QueryError> {
        let v = self.request(
            "parse",
            Some(json!({
                "language": language,
                "source": source,
                "include_tree": include_tree,
            })),
        )?;
        serde_json::from_value(v).map_err(|e| QueryError::Protocol(format!("decode parse: {e}")))
    }

    pub fn query(
        &mut self,
        language: &str,
        query: &str,
        source: &str,
    ) -> Result<DocumentMatches, QueryError> {
        let v = self.request(
            "query",
            Some(json!({ "language": language, "query": query, "source": source })),
        )?;
        let matches = v.get("matches").cloned().unwrap_or(Value::Null);
        serde_json::from_value(matches)
            .map_err(|e| QueryError::Protocol(format!("decode query matches: {e}")))
    }

    pub fn query_batch(
        &mut self,
        language: &str,
        query: &str,
        sources: &[&str],
    ) -> Result<Vec<DocumentMatches>, QueryError> {
        let v = self.request(
            "query",
            Some(json!({ "language": language, "query": query, "sources": sources })),
        )?;
        let results = v
            .get("results")
            .cloned()
            .ok_or_else(|| QueryError::Protocol("missing results array".into()))?;
        serde_json::from_value(results)
            .map_err(|e| QueryError::Protocol(format!("decode query results: {e}")))
    }

    pub fn highlight(
        &mut self,
        language: &str,
        source: &str,
    ) -> Result<Vec<HighlightRange>, QueryError> {
        let v = self.request(
            "highlight",
            Some(json!({ "language": language, "source": source })),
        )?;
        let ranges = v.get("ranges").cloned().unwrap_or_else(|| json!([]));
        if ranges.is_null() {
            return Ok(vec![]);
        }
        serde_json::from_value(ranges)
            .map_err(|e| QueryError::Protocol(format!("decode highlight: {e}")))
    }

    pub fn tags(&mut self, language: &str, source: &str) -> Result<Value, QueryError> {
        let v = self.request(
            "tags",
            Some(json!({ "language": language, "source": source })),
        )?;
        Ok(v.get("tags").cloned().unwrap_or(Value::Null))
    }

    pub fn outline(&mut self, language: &str, source: &str) -> Result<Value, QueryError> {
        self.request(
            "outline",
            Some(json!({ "language": language, "source": source })),
        )
    }

    pub fn grep(
        &mut self,
        language: &str,
        pattern: &str,
        source: &str,
        replacement: Option<&str>,
    ) -> Result<GrepResult, QueryError> {
        let mut params = json!({
            "language": language,
            "pattern": pattern,
            "source": source,
        });
        if let Some(repl) = replacement {
            params["replacement"] = json!(repl);
        }
        let v = self.request("grep", Some(params))?;
        serde_json::from_value(v).map_err(|e| QueryError::Protocol(format!("decode grep: {e}")))
    }

    pub fn open(
        &mut self,
        id: &str,
        language: &str,
        source: &str,
    ) -> Result<DocumentState, QueryError> {
        let v = self.request(
            "open",
            Some(json!({ "id": id, "language": language, "source": source })),
        )?;
        serde_json::from_value(v).map_err(|e| QueryError::Protocol(format!("decode open: {e}")))
    }

    pub fn edit(&mut self, id: &str, source: &str) -> Result<DocumentState, QueryError> {
        let v = self.request("edit", Some(json!({ "id": id, "source": source })))?;
        serde_json::from_value(v).map_err(|e| QueryError::Protocol(format!("decode edit: {e}")))
    }

    pub fn query_document(&mut self, id: &str, query: &str) -> Result<DocumentMatches, QueryError> {
        let v = self.request("query_document", Some(json!({ "id": id, "query": query })))?;
        let matches = v.get("matches").cloned().unwrap_or(Value::Null);
        serde_json::from_value(matches)
            .map_err(|e| QueryError::Protocol(format!("decode query_document: {e}")))
    }

    pub fn close_document(&mut self, id: &str) -> Result<bool, QueryError> {
        let v = self.request("close", Some(json!({ "id": id })))?;
        Ok(v.get("closed").and_then(Value::as_bool).unwrap_or(false))
    }

    pub fn shutdown(mut self) -> Result<(), QueryError> {
        if !self.closed {
            let _ = self.request("shutdown", None);
            self.closed = true;
            self.stdin.take();
            let _ = self.child.wait();
        }
        Ok(())
    }
}

impl Drop for Session {
    fn drop(&mut self) {
        if !self.closed {
            self.closed = true;
            if let Some(mut stdin) = self.stdin.take() {
                let _ = stdin.write_all(b"{\"id\":0,\"method\":\"shutdown\"}\n");
                let _ = stdin.flush();
            }
            let _ = self.child.wait();
        }
    }
}

/// Matches for one document. `None` means the document had no matches.
pub type DocumentMatches = Option<Vec<Match>>;

#[derive(Debug, Deserialize, PartialEq, Eq)]
pub struct Match {
    pub pattern: usize,
    pub captures: Option<Vec<Capture>>,
}

#[derive(Debug, Deserialize, PartialEq, Eq)]
pub struct Capture {
    pub name: String,
    #[serde(rename = "type")]
    pub node_type: String,
    pub start: String,
    pub end: String,
    pub start_byte: usize,
    pub end_byte: usize,
    pub text: String,
}

#[derive(Debug, Deserialize, PartialEq, Eq)]
pub struct LanguageInfo {
    pub name: String,
    #[serde(default)]
    pub extensions: Vec<String>,
    pub has_highlight: bool,
    pub has_tags: bool,
    #[serde(default)]
    pub custom: bool,
}

#[derive(Debug, Deserialize, PartialEq, Eq)]
pub struct LoadBlobResult {
    pub name: String,
    pub symbol_count: u32,
}

#[derive(Debug, Deserialize, PartialEq)]
pub struct ParseResult {
    pub language: String,
    pub has_error: bool,
    pub sexp: String,
    pub tree: Option<Value>,
}

#[derive(Debug, Deserialize, PartialEq, Eq)]
pub struct HighlightRange {
    #[serde(rename = "StartByte")]
    pub start_byte: usize,
    #[serde(rename = "EndByte")]
    pub end_byte: usize,
    #[serde(rename = "Capture")]
    pub capture: String,
}

#[derive(Debug, Deserialize, PartialEq, Eq)]
pub struct GrepMatch {
    pub file: Option<String>,
    pub start: String,
    pub end: String,
    pub start_byte: usize,
    pub end_byte: usize,
    pub text: String,
}

#[derive(Debug, Deserialize, PartialEq, Eq)]
pub struct GrepResult {
    pub matches: Option<Vec<GrepMatch>>,
    pub output: Option<String>,
    pub edits: Option<usize>,
    pub diagnostics: Option<Vec<String>>,
}

#[derive(Debug, Deserialize, PartialEq, Eq)]
pub struct DocumentState {
    pub id: String,
    pub language: String,
    pub version: usize,
    pub has_error: bool,
    pub sexp: String,
}

#[derive(Debug)]
pub enum QueryError {
    Io(io::Error),
    Exit { status: ExitStatus, stderr: String },
    Serve { code: String, message: String },
    Protocol(String),
}

impl fmt::Display for QueryError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Io(error) => write!(f, "gotreesitter I/O: {error}"),
            Self::Exit { status, stderr } => {
                write!(f, "gotreesitter exited with {status}")?;
                if !stderr.trim().is_empty() {
                    write!(f, ": {}", stderr.trim())?;
                }
                Ok(())
            }
            Self::Serve { code, message } => write!(f, "gotreesitter serve ({code}): {message}"),
            Self::Protocol(message) => write!(f, "gotreesitter protocol: {message}"),
        }
    }
}

impl Error for QueryError {
    fn source(&self) -> Option<&(dyn Error + 'static)> {
        match self {
            Self::Io(error) => Some(error),
            _ => None,
        }
    }
}

fn decode_results(stdout: &[u8], expected: usize) -> Result<Vec<DocumentMatches>, QueryError> {
    let mut results = Vec::with_capacity(expected);
    for (index, frame) in stdout.split_inclusive(|&byte| byte == b'\n').enumerate() {
        let document = index + 1;
        if !frame.ends_with(b"\n") {
            return Err(QueryError::Protocol(format!(
                "unterminated result {document}"
            )));
        }
        let result = serde_json::from_slice(frame).map_err(|error| {
            QueryError::Protocol(format!("invalid result for document {document}: {error}"))
        })?;
        results.push(result);
    }
    if results.len() != expected {
        return Err(QueryError::Protocol(format!(
            "expected {expected} results, received {}",
            results.len()
        )));
    }
    Ok(results)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn validates_result_framing_and_count() {
        assert_eq!(decode_results(b"", 0).unwrap(), vec![]);
        assert_eq!(decode_results(b"null\n", 1).unwrap(), vec![None]);
        for (output, count, diagnostic) in [
            (b"null".as_slice(), 1, "unterminated result 1"),
            (b"\n", 1, "invalid result for document 1"),
            (b"null\n", 2, "expected 2 results, received 1"),
            (b"null\nnull\n", 1, "expected 1 results, received 2"),
        ] {
            let error = decode_results(output, count).unwrap_err();
            assert!(error.to_string().contains(diagnostic), "{error}");
        }
    }
}
