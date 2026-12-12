package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	g "github.com/odvcencio/gotreesitter"
)

func TestServedDeltaError_RefusesCoreServed(t *testing.T) {
	if err := servedDeltaError("the workload", 0, 0); err != nil {
		t.Fatalf("zero deltas refused: %v", err)
	}
	for _, tc := range [][2]int64{{1, 0}, {0, 1}, {3, 2}} {
		err := servedDeltaError("the workload", tc[0], tc[1])
		if err == nil {
			t.Fatalf("deltas %v accepted, want refusal", tc)
		}
		if !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), "not the legacy baseline") {
			t.Fatalf("deltas %v: unclear refusal %q", tc, err)
		}
	}
}

func TestReadRSSEdits_Scenario(t *testing.T) {
	src := []byte("{\"a\": 1}\n")
	edits := make([]g.InputEdit, 1000)
	for i := range edits {
		edits[i] = g.InputEdit{StartByte: 1, OldEndByte: 1, NewEndByte: 2}
	}
	dir := t.TempDir()
	good := filepath.Join(dir, "edits.json")
	b, err := json.Marshal(rssEditsFile{SourceSHA256: sourceSHA(src), Edits: edits})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(good, b, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readRSSEdits(good, src)
	if err != nil || len(got) != 1000 {
		t.Fatalf("readRSSEdits good file = %d edits, err %v", len(got), err)
	}
	if _, err := readRSSEdits(good, []byte("{\"b\": 2}\n")); err == nil {
		t.Fatal("edits for another source accepted")
	}
	short := filepath.Join(dir, "short.json")
	b, err = json.Marshal(rssEditsFile{SourceSHA256: sourceSHA(src), Edits: edits[:3]})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(short, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readRSSEdits(short, src); err == nil {
		t.Fatal("file with 3 edits accepted, want 1000")
	}
}

func TestReadTimeSites_Scenario(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sites.json")
	f := timeSitesFile{Sites: []timeSite{{
		Label: "edit",
		Text:  []byte("{\"a\":  1}\n"),
		Edit:  g.InputEdit{StartByte: 5, OldEndByte: 5, NewEndByte: 6},
	}}}
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	sites, err := readTimeSites(path)
	if err != nil {
		t.Fatalf("readTimeSites: %v", err)
	}
	if len(sites) != 1 || sites[0].Label != "edit" || string(sites[0].Text) != "{\"a\":  1}\n" || sites[0].Edit.NewEndByte != 6 {
		t.Fatalf("sites = %+v", sites)
	}
}

func TestValidateTimeOrder_Scenario(t *testing.T) {
	sites := []timeSite{{Label: "edit"}, {Label: "typed"}}
	order, err := validateTimeOrder("typed,fresh,edit", sites)
	if err != nil || len(order) != 3 || order[0] != "typed" {
		t.Fatalf("validateTimeOrder good = %v, err %v", order, err)
	}
	for _, bad := range []string{"fresh,edit", "fresh,edit,edit", "fresh,edit,unknown", "fresh,fresh,edit"} {
		if _, err := validateTimeOrder(bad, sites); err == nil {
			t.Fatalf("validateTimeOrder(%q) accepted, want rejection", bad)
		}
	}
}
