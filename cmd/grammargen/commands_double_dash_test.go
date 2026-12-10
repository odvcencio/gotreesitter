package main

import (
	"flag"
	"reflect"
	"testing"
)

func TestNormalizeSubcommandArgsKeepsDoubleDash_Scenario(t *testing.T) {
	got := normalizeSubcommandArgs([]string{"--out", "x", "--", "-example"})
	want := []string{"--out", "x", "--", "-example"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeSubcommandArgs() = %#v, want %#v", got, want)
	}

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	outFlag := fs.String("out", "", "output")
	if err := fs.Parse(got); err != nil {
		t.Fatalf("flag parse of normalized args: %v", err)
	}
	if *outFlag != "x" {
		t.Fatalf("out = %q, want %q", *outFlag, "x")
	}
	if fs.NArg() != 1 || fs.Arg(0) != "-example" {
		t.Fatalf("positional args = %q, want [%q]", fs.Args(), "-example")
	}
}
