use gotreesitter_cli::{Client, QueryError};
use std::env;
use std::path::PathBuf;

fn executable() -> PathBuf {
    env::var_os("GOTREESITTER_TEST_BIN")
        .expect("set GOTREESITTER_TEST_BIN to a gotreesitter executable")
        .into()
}

#[test]
#[ignore = "requires GOTREESITTER_TEST_BIN"]
fn serve_session_lifecycle() {
    let client = Client::new(executable());
    let mut session = client.serve().unwrap();

    assert_eq!(session.ping().unwrap(), 1);

    let parsed = session
        .parse("go", "package main\nfunc hi() {}\n", true)
        .unwrap();
    assert!(!parsed.has_error);
    assert_eq!(parsed.tree.as_ref().unwrap()["type"], "source_file");

    let batch = session
        .query_batch(
            "go",
            "(function_declaration name: (identifier) @name)",
            &["package p\nfunc a() {}\n", "package p\nfunc b() {}\n"],
        )
        .unwrap();
    assert_eq!(batch.len(), 2);
    assert_eq!(
        batch[0].as_ref().unwrap()[0].captures.as_ref().unwrap()[0].text,
        "a"
    );
    assert_eq!(
        batch[1].as_ref().unwrap()[0].captures.as_ref().unwrap()[0].text,
        "b"
    );

    let rewritten = session
        .grep(
            "go",
            "add($A, $B)",
            "package p\nfunc f(){ _ = add(1, 2) }\n",
            Some("sum($A, $B)"),
        )
        .unwrap();
    assert!(rewritten.output.unwrap().contains("sum(1, 2)"));

    let opened = session
        .open("doc1", "go", "package p\nfunc first() {}\n")
        .unwrap();
    assert_eq!(opened.version, 1);
    let m1 = session
        .query_document("doc1", "(function_declaration name: (identifier) @name)")
        .unwrap();
    assert_eq!(
        m1.as_ref().unwrap()[0].captures.as_ref().unwrap()[0].text,
        "first"
    );

    let edited = session
        .edit("doc1", "package p\nfunc second() {}\n")
        .unwrap();
    assert_eq!(edited.version, 2);
    let m2 = session
        .query_document("doc1", "(function_declaration name: (identifier) @name)")
        .unwrap();
    assert_eq!(
        m2.as_ref().unwrap()[0].captures.as_ref().unwrap()[0].text,
        "second"
    );

    assert!(session.close_document("doc1").unwrap());
    let err = session
        .query_document("doc1", "(identifier) @x")
        .unwrap_err();
    match err {
        QueryError::Serve { code, .. } => assert_eq!(code, "document_not_found"),
        other => panic!("expected Serve(document_not_found), got {other}"),
    }

    session.shutdown().unwrap();
}
