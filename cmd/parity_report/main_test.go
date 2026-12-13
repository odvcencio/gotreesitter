package main

import (
	"reflect"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
)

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
