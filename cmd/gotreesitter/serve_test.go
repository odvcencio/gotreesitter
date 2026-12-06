package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammargen"
)

func buildTestCustomBlob(t *testing.T) ([]byte, string) {
	t.Helper()
	g := grammargen.NewGrammar("cli_custom_kv")
	g.Define("document", grammargen.Repeat(grammargen.Sym("entry")))
	g.Define("entry", grammargen.Seq(
		grammargen.Field("key", grammargen.Sym("identifier")),
		grammargen.Str("="),
		grammargen.Field("value", grammargen.Choice(
			grammargen.Sym("number"),
			grammargen.Sym("string"),
		)),
	))
	g.Define("identifier", grammargen.Pat(`[A-Za-z_][A-Za-z0-9_]*`))
	g.Define("number", grammargen.Pat(`[0-9]+`))
	g.Define("string", grammargen.Pat(`"[^"]*"`))
	g.SetExtras(grammargen.Pat(`\s`))

	blob, err := grammargen.Generate(g)
	if err != nil {
		t.Fatalf("generate custom blob: %v", err)
	}
	p := filepath.Join(t.TempDir(), "custom_kv.bin")
	if err := os.WriteFile(p, blob, 0o644); err != nil {
		t.Fatalf("write custom blob: %v", err)
	}
	return blob, p
}

func TestBlobSupportOnParseQueryAndGrep(t *testing.T) {
	_, blobPath := buildTestCustomBlob(t)
	src := "host = \"localhost\"\nport = 8080\n"
	cfgFile := writeFile(t, "app.myconf", src)

	// parse with -blob
	code, out, errOut := runCLI(t, "", "parse", "-blob", blobPath, cfgFile)
	if code != 0 || errOut != "" || !strings.Contains(out, "(document") || !strings.Contains(out, "(entry") {
		t.Fatalf("parse -blob = %d, out=%q, err=%q", code, out, errOut)
	}

	// parse -json with -blob from stdin
	code, out, errOut = runCLI(t, src, "parse", "-json", "-blob", blobPath, "-")
	var parsed struct {
		Language string `json:"language"`
		HasError bool   `json:"has_error"`
		Sexp     string `json:"sexp"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || code != 0 || parsed.HasError || parsed.Language != "cli_custom_kv" {
		t.Fatalf("parse -json -blob = %d, out=%q, err=%q, jsonErr=%v", code, out, errOut, err)
	}

	// query with -blob
	code, out, errOut = runCLI(t, "", "query", "-json", "-blob", blobPath, "-q", "(entry key: (identifier) @k value: (number) @v)", cfgFile)
	if code != 0 || errOut != "" || !strings.Contains(out, `"text": "port"`) || !strings.Contains(out, `"text": "8080"`) {
		t.Fatalf("query -blob = %d, out=%q, err=%q", code, out, errOut)
	}

	// query -batch with -blob
	batchIn := "\"a = 1\\n\"\n\"b = 2\\n\"\n"
	code, out, errOut = runCLI(t, batchIn, "query", "-batch", "-blob", blobPath, "-q", "(entry key: (identifier) @k)")
	if code != 0 || errOut != "" || strings.Count(out, "\n") != 2 || !strings.Contains(out, `"a"`) || !strings.Contains(out, `"b"`) {
		t.Fatalf("query -batch -blob = %d, out=%q, err=%q", code, out, errOut)
	}

	// grep with -blob
	code, out, errOut = runCLI(t, "", "grep", "-json", "-blob", blobPath, "$K = 8080", cfgFile)
	if code != 0 || errOut != "" || !strings.Contains(out, "port = 8080") {
		t.Fatalf("grep -blob = %d, out=%q, err=%q", code, out, errOut)
	}

	// -l and -blob are mutually exclusive
	for _, args := range [][]string{
		{"parse", "-l", "go", "-blob", blobPath, cfgFile},
		{"query", "-l", "go", "-blob", blobPath, "-q", "(entry) @e", cfgFile},
		{"grep", "-l", "go", "-blob", blobPath, "$K = 1", cfgFile},
	} {
		if code, _, errOut := runCLI(t, "", args...); code != 2 || !strings.Contains(errOut, "specify only one of -l or -blob") {
			t.Errorf("run(%v) = %d, stderr=%q; want exit 2 and conflict error", args, code, errOut)
		}
	}
}

func TestGrepRecursiveDirectoryAndJSON(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("pkg/a.go", "package pkg\nimport \"fmt\"\nfunc f() { fmt.Println(\"hi\") }\n")
	mustWrite("pkg/sub/b.go", "package sub\nimport \"fmt\"\nfunc g() { fmt.Println(42) }\n")
	mustWrite("notes.unknownext", "fmt.Println(\"ignored\")\n")
	mustWrite(".git/ignored.go", "package git\nfunc h() { fmt.Println(\"skip\") }\n")
	mustWrite("node_modules/ignored.go", "package nm\nfunc h() { fmt.Println(\"skip\") }\n")

	code, out, errOut := runCLI(t, "", "grep", "-json", "-l", "go", "fmt.Println($X)", dir)
	if code != 0 || errOut != "" {
		t.Fatalf("recursive grep = %d, out=%q, err=%q", code, out, errOut)
	}
	var matches []grepJSONMatch
	if err := json.Unmarshal([]byte(out), &matches); err != nil {
		t.Fatalf("unmarshal grep json: %v\n%s", err, out)
	}
	if len(matches) != 2 {
		t.Fatalf("got %d matches, want 2: %+v", len(matches), matches)
	}
	for _, m := range matches {
		if strings.Contains(m.File, ".git") || strings.Contains(m.File, "node_modules") {
			t.Errorf("unexpected match in skipped dir: %+v", m)
		}
	}
}

func runServeRequests(t *testing.T, requests ...string) (int, []serveResponse, string) {
	t.Helper()
	input := strings.Join(requests, "\n") + "\n"
	code, out, errOut := runCLI(t, input, "serve", "-protocol-version", "1")
	var resps []serveResponse
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r serveResponse
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("unmarshal serve response %q: %v", line, err)
		}
		resps = append(resps, r)
	}
	return code, resps, errOut
}

func TestServeFullLifecycle(t *testing.T) {
	blobBytes, blobPath := buildTestCustomBlob(t)
	blobB64 := base64.StdEncoding.EncodeToString(blobBytes)

	reqs := []string{
		`{"id":1,"method":"ping"}`,
		`{"id":2,"method":"parse","params":{"language":"go","source":"package main\nfunc hi() {}\n","include_tree":true}}`,
		`{"id":3,"method":"query","params":{"language":"go","query":"(function_declaration name: (identifier) @name)","sources":["package p\nfunc a() {}\n","package p\nfunc b() {}\n"]}}`,
		`{"id":4,"method":"highlight","params":{"language":"go","source":"package main\nfunc hi() {}\n"}}`,
		`{"id":5,"method":"tags","params":{"language":"go","source":"package main\nfunc hi() {}\n"}}`,
		`{"id":6,"method":"outline","params":{"language":"go","source":"package main\nfunc hi() {}\n"}}`,
		`{"id":7,"method":"grep","params":{"language":"go","pattern":"add($A, $B)","source":"package p\nfunc f(){ _ = add(1, 2) }\n","replacement":"sum($A, $B)"}}`,
		`{"id":8,"method":"load_blob","params":{"name":"kv_path","path":` + mustJSON(t, blobPath) + `}}`,
		`{"id":9,"method":"load_blob","params":{"name":"kv_b64","blob_base64":` + mustJSON(t, blobB64) + `}}`,
		`{"id":10,"method":"query","params":{"language":"kv_b64","query":"(entry key: (identifier) @k value: (number) @v)","source":"port = 9000\n"}}`,
		`{"id":11,"method":"open","params":{"id":"doc1","language":"go","source":"package main\nfunc first() {}\n"}}`,
		`{"id":12,"method":"query_document","params":{"id":"doc1","query":"(function_declaration name: (identifier) @name)"}}`,
		`{"id":13,"method":"edit","params":{"id":"doc1","source":"package main\nfunc second() {}\n"}}`,
		`{"id":14,"method":"query_document","params":{"id":"doc1","query":"(function_declaration name: (identifier) @name)"}}`,
		`{"id":15,"method":"close","params":{"id":"doc1"}}`,
		`{"id":16,"method":"query_document","params":{"id":"doc1","query":"(identifier) @x"}}`,
		`{"id":17,"method":"languages"}`,
		`{"id":18,"method":"shutdown"}`,
	}

	code, resps, errOut := runServeRequests(t, reqs...)
	if code != 0 || errOut != "" {
		t.Fatalf("serve exit=%d, stderr=%q", code, errOut)
	}
	if len(resps) != len(reqs) {
		t.Fatalf("got %d responses, want %d", len(resps), len(reqs))
	}

	// Check each response except #16 (closed doc) is OK.
	for i, r := range resps {
		if i == 15 {
			if r.OK || r.Error == nil || r.Error.Code != "document_not_found" {
				t.Fatalf("resp[15] (closed doc) = %+v, want document_not_found", r)
			}
			continue
		}
		if !r.OK {
			t.Fatalf("resp[%d] (id=%s) failed: %+v", i, string(r.ID), r.Error)
		}
	}

	// Verify structured tree in parse response (#2)
	parseRes := resps[1].Result.(map[string]any)
	treeMap := parseRes["tree"].(map[string]any)
	if treeMap["type"] != "source_file" {
		t.Errorf("parse tree root = %v, want source_file", treeMap["type"])
	}

	// Verify batch query response (#3)
	queryBatchRes := resps[2].Result.(map[string]any)["results"].([]any)
	if len(queryBatchRes) != 2 {
		t.Errorf("batch query results len = %d, want 2", len(queryBatchRes))
	}

	// Verify grep replace response (#7)
	grepRes := resps[6].Result.(map[string]any)
	if !strings.Contains(grepRes["output"].(string), "sum(1, 2)") {
		t.Errorf("grep replace output = %v, want sum(1, 2)", grepRes["output"])
	}

	// Verify custom blob query response (#10)
	kvJSON, _ := json.Marshal(resps[9].Result)
	if !strings.Contains(string(kvJSON), `"port"`) || !strings.Contains(string(kvJSON), `"9000"`) {
		t.Errorf("kv_b64 query result = %s", kvJSON)
	}

	// Verify incremental edit updated query_document (#12 -> #14)
	doc1Before, _ := json.Marshal(resps[11].Result)
	doc1After, _ := json.Marshal(resps[13].Result)
	if !strings.Contains(string(doc1Before), `"first"`) || !strings.Contains(string(doc1After), `"second"`) {
		t.Errorf("incremental edit mismatch: before=%s after=%s", doc1Before, doc1After)
	}
}

func TestServeResilientToErrorsAndEarlyStop(t *testing.T) {
	t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
	large := strings.Repeat("value = 1\n", 1024)
	code, resps, errOut := runServeRequests(t,
		`{not valid json`,
		`{"id":"u1","method":"nonexistent"}`,
		`{"id":"u2","method":"parse","params":{"language":"nosuchlang","source":"x"}}`,
		`{"id":"u3","method":"parse","params":{"language":"python","source":`+mustJSON(t, large)+`}}`,
		`{"id":"ok1","method":"ping"}`,
	)
	if code != 0 || errOut != "" {
		t.Fatalf("serve exit=%d, stderr=%q", code, errOut)
	}
	if len(resps) != 5 {
		t.Fatalf("got %d responses, want 5", len(resps))
	}
	wantCodes := []string{"invalid_request", "invalid_request", "unknown_language", "parse_stopped_early"}
	for i, want := range wantCodes {
		if resps[i].OK || resps[i].Error == nil || resps[i].Error.Code != want {
			t.Errorf("resp[%d] = %+v, want error code %q", i, resps[i], want)
		}
	}
	if !resps[4].OK {
		t.Fatalf("server did not recover after errors: %+v", resps[4])
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
