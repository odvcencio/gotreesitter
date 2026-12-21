package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestComputeByteEditAlignsUTF8RuneBoundaries(t *testing.T) {
	cases := []struct {
		name      string
		oldSrc    string
		newSrc    string
		wantStart uint32
		wantOld   uint32
		wantNew   uint32
	}{
		{
			name:      "4-byte emoji replacement",
			oldSrc:    "😀",
			newSrc:    "😁",
			wantStart: 0,
			wantOld:   4,
			wantNew:   4,
		},
		{
			name:      "2-byte latin replacement with ASCII prefix and suffix",
			oldSrc:    "aéx",
			newSrc:    "aèx",
			wantStart: 1,
			wantOld:   3,
			wantNew:   3,
		},
		{
			name:      "emoji inserted between ASCII",
			oldSrc:    "ab",
			newSrc:    "a😀b",
			wantStart: 1,
			wantOld:   1,
			wantNew:   5,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			edit := computeByteEdit([]byte(tc.oldSrc), []byte(tc.newSrc))
			if edit.StartByte != tc.wantStart || edit.OldEndByte != tc.wantOld || edit.NewEndByte != tc.wantNew {
				t.Fatalf("computeByteEdit(%q, %q) = [%d,%d)->[%d,%d), want [%d,%d)->[%d,%d)",
					tc.oldSrc, tc.newSrc,
					edit.StartByte, edit.OldEndByte, edit.StartByte, edit.NewEndByte,
					tc.wantStart, tc.wantOld, tc.wantStart, tc.wantNew)
			}
		})
	}
}

func TestServeOpenDocSurvivesLoadBlobAndInvalidatesAliases(t *testing.T) {
	blob, _ := buildTestCustomBlob(t)
	s := newServeSession()
	defer s.closeAll()

	call := func(method string, params any) (any, *serveError) {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		res, serr, _ := s.handle(serveRequest{Method: method, Params: raw})
		return res, serr
	}

	// Resolve "python" and its alias "py" into cache.
	pyLang, serr := s.resolveLang("py", "")
	if serr != nil || pyLang == nil {
		t.Fatalf("resolveLang(py) failed: %v", serr)
	}
	origLang := pyLang.lang

	// Open a document under "python".
	_, serr = call("open", map[string]any{
		"id":       "doc1",
		"language": "python",
		"source":   "x = 1\n",
	})
	if serr != nil {
		t.Fatalf("open doc1 failed: %v", serr)
	}

	// Replace "python" via load_blob with a completely different grammar.
	_, serr = call("load_blob", map[string]any{
		"name":        "python",
		"blob_base64": base64.StdEncoding.EncodeToString(blob),
	})
	if serr != nil {
		t.Fatalf("load_blob failed: %v", serr)
	}

	// Alias "py" must no longer stay pinned to the replaced *serveLang.
	if cached, ok := s.langs["py"]; ok && cached.lang == origLang {
		t.Fatal("alias 'py' remained pinned to replaced python *serveLang")
	}

	// The already-open document must still edit and query against its original *serveLang.
	res, serr := call("edit", map[string]any{
		"id":     "doc1",
		"source": "x = 2\n",
	})
	if serr != nil {
		t.Fatalf("edit doc1 after load_blob failed: %v", serr)
	}
	sexp := res.(map[string]any)["sexp"].(string)
	if !strings.Contains(sexp, "module") {
		t.Fatalf("edit doc1 returned unexpected tree for wrong language: %s", sexp)
	}

	qres, serr := call("query_document", map[string]any{
		"id":    "doc1",
		"query": "(assignment left: (identifier) @lhs)",
	})
	if serr != nil {
		t.Fatalf("query_document doc1 after load_blob failed: %v", serr)
	}
	rawMatches, err := json.Marshal(qres)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawMatches), `"x"`) {
		t.Fatalf("query_document doc1 missed expected capture: %s", string(rawMatches))
	}
}
