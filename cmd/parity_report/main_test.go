package main

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
)

func TestStrictFailureMessage(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []runStatus
		want     string
	}{
		{
			name:     "empty",
			statuses: nil,
			want:     "strict: the report has no grammars",
		},
		{
			name:     "empty slice",
			statuses: []runStatus{},
			want:     "strict: the report has no grammars",
		},
		{
			name: "ok",
			statuses: []runStatus{
				{name: "go", backend: grammars.ParseBackendDFA, parseOK: true},
			},
			want: "",
		},
		{
			name: "failures keep count prefix",
			statuses: []runStatus{
				{name: "go", backend: grammars.ParseBackendDFA, parseOK: true},
				{name: "rust", backend: grammars.ParseBackendDFAPartial, degraded: true},
				{name: "python", backend: grammars.ParseBackendDFA},
			},
			want: "parity_report -strict: 2 grammar(s) not ok: rust, python",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := strictFailureMessage(tc.statuses); got != tc.want {
				t.Fatalf("strictFailureMessage = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStrictFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []runStatus
		want     []string
	}{
		{
			name: "ok",
			statuses: []runStatus{
				{name: "go", backend: grammars.ParseBackendDFA, parseOK: true},
			},
			want: nil,
		},
		{
			name: "degraded",
			statuses: []runStatus{
				{name: "go", backend: grammars.ParseBackendDFAPartial, degraded: true},
			},
			want: []string{"go"},
		},
		{
			name: "fail",
			statuses: []runStatus{
				{name: "go", backend: grammars.ParseBackendDFA},
			},
			want: []string{"go"},
		},
		{
			name: "unsupported",
			statuses: []runStatus{
				{name: "go", backend: grammars.ParseBackendUnsupported},
			},
			want: []string{"go"},
		},
		{
			name: "mixed keeps only failures in order",
			statuses: []runStatus{
				{name: "go", backend: grammars.ParseBackendDFA, parseOK: true},
				{name: "rust", backend: grammars.ParseBackendDFAPartial, degraded: true},
				{name: "python", backend: grammars.ParseBackendDFA},
				{name: "c", backend: grammars.ParseBackendUnsupported},
				{name: "lua", backend: grammars.ParseBackendDFA, parseOK: true},
			},
			want: []string{"rust", "python", "c"},
		},
		{
			name:     "empty",
			statuses: nil,
			want:     []string{"strict: the report has no grammars"},
		},
		{
			name:     "empty slice",
			statuses: []runStatus{},
			want:     []string{"strict: the report has no grammars"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := strictFailures(tc.statuses); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("strictFailures = %v, want %v", got, tc.want)
			}
		})
	}
}

// NIT 4: the -strict failure line (including the empty-report line) must
// reach stderr as well as stdout, because CI redirects stdout to a log
// file and the job console would otherwise show nothing.
func TestWriteStrictFailureWritesBothStreams(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []runStatus
	}{
		{name: "empty report", statuses: nil},
		{
			name:     "failures",
			statuses: []runStatus{{name: "rust", backend: grammars.ParseBackendDFAPartial, degraded: true}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := strictFailureMessage(tc.statuses)
			if msg == "" {
				t.Fatal("strictFailureMessage = empty, want a failure line")
			}
			var stdout, stderr bytes.Buffer
			writeStrictFailure(&stdout, &stderr, msg)
			want := msg + "\n"
			if stdout.String() != want {
				t.Fatalf("stdout = %q, want %q", stdout.String(), want)
			}
			if stderr.String() != want {
				t.Fatalf("stderr = %q, want %q", stderr.String(), want)
			}
		})
	}
}
