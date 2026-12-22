package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestServeEditFailurePreservesDocument(t *testing.T) {
	t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
	large := strings.Repeat("value = 1\n", 4096)
	code, resps, errOut := runServeRequests(t,
		`{"id":"open1","method":"open","params":{"id":"doc1","language":"python","source":"keep_me = 1\n"}}`,
		`{"id":"edit_fail","method":"edit","params":{"id":"doc1","source":`+mustJSON(t, large)+`}}`,
		`{"id":"query_after","method":"query_document","params":{"id":"doc1","query":"(identifier) @id"}}`,
	)
	if code != 0 || errOut != "" {
		t.Fatalf("serve exit=%d, stderr=%q", code, errOut)
	}
	if len(resps) != 3 {
		t.Fatalf("got %d responses, want 3", len(resps))
	}
	if !resps[0].OK {
		t.Fatalf("open failed: %+v", resps[0])
	}
	if resps[1].OK || resps[1].Error == nil || resps[1].Error.Code != "parse_stopped_early" {
		t.Fatalf("edit_fail = %+v, want parse_stopped_early", resps[1])
	}
	if !resps[2].OK {
		t.Fatalf("query_document after failed edit failed: %+v", resps[2])
	}
	encoded, err := json.Marshal(resps[2].Result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"keep_me"`) {
		t.Fatalf("preserved doc query = %s, want keep_me", encoded)
	}
}
