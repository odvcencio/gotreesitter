use gotreesitter_cli::{Capture, Client, DocumentMatches, Match, QueryError};
use std::env;
use std::fmt::Write as _;
use std::io::Write as _;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};

const KOTLIN_QUERY: &str = "(function_declaration (simple_identifier) @function.name)";

fn executable() -> PathBuf {
    env::var_os("GOTREESITTER_TEST_BIN")
        .expect("set GOTREESITTER_TEST_BIN to the absolute path to the staged RC3 executable")
        .into()
}

fn kotlin_single(executable: &Path, source: &str) -> DocumentMatches {
    let mut child = Command::new(executable)
        .args(["query", "-json", "-l", "kotlin", "-q", KOTLIN_QUERY, "-"])
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .unwrap();
    child
        .stdin
        .take()
        .unwrap()
        .write_all(source.as_bytes())
        .unwrap();
    let output = child.wait_with_output().unwrap();
    assert!(
        output.status.success(),
        "{}",
        String::from_utf8_lossy(&output.stderr)
    );
    serde_json::from_slice(&output.stdout).unwrap()
}

#[test]
#[ignore = "requires the staged RC3 executable"]
fn kotlin_batch_matches_rc3() {
    let executable = executable();
    let client = Client::new(&executable);
    let mut large = String::new();
    for index in 0..2000 {
        writeln!(large, "fun answer{index}() = 42").unwrap();
    }
    let documents = [
        "fun answer() = 42\n",
        "// café\nfun answer() = 42\n",
        &large,
        "// No functions in this document.",
        "",
    ];
    let expected: Vec<_> = documents
        .iter()
        .map(|source| kotlin_single(&executable, source))
        .collect();
    assert_eq!(
        expected[0],
        Some(vec![Match {
            pattern: 0,
            captures: Some(vec![Capture {
                name: "function.name".into(),
                node_type: "simple_identifier".into(),
                start: "1:5".into(),
                end: "1:11".into(),
                start_byte: 4,
                end_byte: 10,
                text: "answer".into(),
            }]),
        }])
    );
    assert_eq!(expected[2].as_ref().unwrap().len(), 2000);
    assert_eq!(expected[3..], [None, None]);
    assert_eq!(
        client
            .query_batch("kotlin", KOTLIN_QUERY, &documents)
            .unwrap(),
        expected
    );
    assert!(client
        .query_batch("kotlin", KOTLIN_QUERY, &[])
        .unwrap()
        .is_empty());

    // A second large input puts pressure on stdin while the first result fills stdout.
    let paired = client
        .query_batch("kotlin", KOTLIN_QUERY, &[&large, &large])
        .unwrap();
    assert_eq!(paired[0], expected[2]);
    assert_eq!(paired[1], expected[2]);
}

#[test]
#[ignore = "requires staged RC3 and GOT_PARSE_MEMORY_BUDGET_MB=1"]
fn rejects_early_stop_after_complete_result() {
    assert_eq!(env::var("GOT_PARSE_MEMORY_BUDGET_MB").as_deref(), Ok("1"));
    let client = Client::new(executable());
    let input = "value = 1\n".repeat(1024);
    let trailing = "tail = 0\n".repeat(16384);
    let error = client
        .query_batch(
            "python",
            "(identifier) @name",
            &["first = 1\n", &input, &trailing],
        )
        .unwrap_err();
    match error {
        QueryError::Exit { status, stderr, .. } => {
            assert_eq!(status.code(), Some(1));
            assert!(
                stderr.contains("document 2: parse stopped early (memory_budget)"),
                "{stderr}"
            );
        }
        other => panic!("expected the parser's exit status and diagnostics, got {other}"),
    }
}
