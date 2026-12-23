package d8replay

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	ts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

func validRequest() Request {
	return Request{
		Language: "go",
		Initial:  []byte("initial"),
		Steps: []benchfixtures.EditStep{
			{Source: []byte("first edit"), Edit: ts.InputEdit{StartByte: 1, OldEndByte: 1, NewEndByte: 1}},
			{Source: []byte("second edit"), Edit: ts.InputEdit{StartByte: 2, OldEndByte: 2, NewEndByte: 2}},
		},
		Checks: []Check{
			{Step: 1, Fresh: Tree{Digest: "fresh-1", Hash: 11, Rows: 2}, Incremental: Tree{Digest: "incremental-1", Hash: 12, Rows: 2}},
			{Step: 2, Fresh: Tree{Digest: "fresh-2", Hash: 21, Rows: 3}, Incremental: Tree{Digest: "incremental-2", Hash: 22, Rows: 3}},
		},
	}
}

func TestRequestValidate(t *testing.T) {
	if err := validRequest().Validate(); err != nil {
		t.Fatalf("genuine request rejected: %v", err)
	}
	tests := []struct {
		name string
		edit func(*Request)
	}{
		{"no comparisons", func(r *Request) { r.Checks = nil }},
		{"no language", func(r *Request) { r.Language = "" }},
		{"past last step", func(r *Request) { r.Checks[1].Step++ }},
		{"step zero", func(r *Request) { r.Checks[0].Step = 0 }},
		{"duplicate step", func(r *Request) { r.Checks[1].Step = 1 }},
		{"out of order", func(r *Request) { r.Checks[0].Step, r.Checks[1].Step = 2, 1 }},
		{"fresh digest missing", func(r *Request) { r.Checks[0].Fresh.Digest = "" }},
		{"fresh rows missing", func(r *Request) { r.Checks[0].Fresh.Rows = 0 }},
		{"incremental digest missing", func(r *Request) { r.Checks[0].Incremental.Digest = "" }},
		{"incremental rows missing", func(r *Request) { r.Checks[0].Incremental.Rows = 0 }},
		{"local fresh tree", func(r *Request) { r.Checks[0].Fresh.Local = true }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := validRequest()
			tt.edit(&r)
			if err := r.Validate(); err == nil {
				t.Fatal("Validate() succeeded, want error")
			}
		})
	}
}

func TestMatchesRequiresExactPassAndInput(t *testing.T) {
	r := validRequest()
	input, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	goodOutput := []byte(fmt.Sprintf("\n%s\n--- PASS: %s (0.00s)\n", Proof(input), TestName))
	if !matches(goodOutput, input) {
		t.Fatal("matches rejected proof and PASS for exact request")
	}
	for _, output := range [][]byte{
		[]byte(fmt.Sprintf("\n%s\n", Proof(input))),
		[]byte(fmt.Sprintf("\n%s\n--- PASS: TestSomethingElse (0.00s)\n", Proof(input))),
	} {
		if matches(output, input) {
			t.Fatalf("matches accepted output without PASS of %s: %q", TestName, output)
		}
	}

	mutations := []struct {
		name string
		edit func(*Request)
	}{
		{"initial bytes", func(r *Request) { r.Initial[0] ^= 1 }},
		{"earlier edit bytes", func(r *Request) { r.Steps[0].Source[0] ^= 1 }},
		{"earlier edit coordinates", func(r *Request) { r.Steps[0].Edit.StartByte++ }},
		{"fresh route digest", func(r *Request) { r.Checks[0].Fresh.Digest += " changed" }},
		{"fresh route hash", func(r *Request) { r.Checks[0].Fresh.Hash++ }},
		{"fresh route rows", func(r *Request) { r.Checks[0].Fresh.Rows++ }},
		{"incremental route digest", func(r *Request) { r.Checks[0].Incremental.Digest += " changed" }},
		{"incremental route hash", func(r *Request) { r.Checks[0].Incremental.Hash++ }},
		{"incremental route rows", func(r *Request) { r.Checks[0].Incremental.Rows++ }},
		{"incremental route local", func(r *Request) { r.Checks[0].Incremental.Local = true }},
	}
	for _, tt := range mutations {
		t.Run(tt.name, func(t *testing.T) {
			altered := validRequest()
			tt.edit(&altered)
			alteredInput, err := json.Marshal(altered)
			if err != nil {
				t.Fatal(err)
			}
			if matches(goodOutput, alteredInput) {
				t.Fatal("matches accepted proof for different request bytes")
			}
		})
	}
}

func TestVerifyRequiresBinary(t *testing.T) {
	err := validRequest().Verify(context.Background(), "", "")
	if err == nil || !strings.Contains(err.Error(), "binary is required") {
		t.Fatalf("Verify with no binary = %v, want binary-required error", err)
	}
}

func TestUnverifiedFixtureFails(t *testing.T) {
	if err := validRequest().CheckFixture(); err == nil {
		t.Fatal("accepted an unrelated edit as a pinned C fixture")
	}
}

func TestTreeMatches(t *testing.T) {
	c := Tree{Digest: "a", Hash: 1, Rows: 2}
	for _, tt := range []struct {
		name string
		want Tree
		ok   bool
	}{
		{"same", c, true},
		{"other digest", Tree{Digest: "b", Hash: 1, Rows: 2}, false},
		{"other records", Tree{Digest: "a", Hash: 9, Rows: 2}, false},
		{"other records after a local reparse", Tree{Digest: "a", Hash: 9, Rows: 3, Local: true}, true},
		{"other digest after a local reparse", Tree{Digest: "b", Hash: 1, Rows: 2, Local: true}, false},
	} {
		if got := c.Matches(tt.want); got != tt.ok {
			t.Errorf("%s: Matches = %t, want %t", tt.name, got, tt.ok)
		}
	}
}
