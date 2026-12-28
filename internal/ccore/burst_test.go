package ccore_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// NewTableScan runs the original Go DFA and prevents both Kuda dispatches.
// Run this test on amd64 and with -tags purego to check both generated paths.
func TestKudaParseDifferential(t *testing.T) {
	for _, tc := range []struct{ name, header, format string }{
		{"go", "package main\n\n", "func f%d() int { v := %d; return v }\n"},
		{"typescript", "", "export function f%d(): number { const v = %d; return v }\n"},
		{"python", "", "def f%d():\n    v = %d\n    return v\n\n"},
		{"c", "", "int f%d(void) {\n\n  return %d;\n}\n"},
		{"cpp", "", "int f%d() {\n  return %d;\n}\n"},
		{"rust", "", "fn f%d() -> i32 {\n  %d\n}\n"},
		{"javascript", "", "function f%d() {\n  return %d;\n}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lang := grammars.DetectLanguageByName(tc.name).Language()
			cfg, err := bind.Config(lang)
			if err != nil {
				t.Fatal(err)
			}
			p, err := ccore.NewParser(cfg)
			if err != nil {
				t.Fatal(err)
			}
			ref, err := bind.New(lang)
			if err != nil {
				t.Fatal(err)
			}
			p.SetLocal(true)
			ref.SetLocal(true)
			real, err := os.ReadFile(filepath.Join("..", "benchfixtures", "testdata", "real", tc.name))
			if err != nil || len(real) == 0 {
				t.Fatalf("real sample: %v (%d bytes)", err, len(real))
			}
			// Same default inputs as roottest/bench, large enough to cross
			// both record and child page boundaries many times.
			var b strings.Builder
			b.WriteString(tc.header)
			for i := 0; i < 500; i++ {
				fmt.Fprintf(&b, tc.format, i, i)
			}
			full := []byte(b.String())
			cases := [][]byte{nil, real, full, []byte(strings.TrimRight(b.String(), "\n")),
				append([]byte("\xef\xbb\xbf"), real...), []byte(tc.header + "forbidden returnx é\xff"),
				[]byte(tc.header + strings.Repeat("a", 256) + "()")}
			for _, gap := range []string{"\n\n\t ", "\r\n \n ", strings.Repeat("\n", 16), strings.Repeat(" ", 255), strings.Repeat(" \n", 510)} {
				cases = append(cases, []byte(tc.header+gap+fmt.Sprintf(tc.format, 1, 2)+gap+strings.TrimRight(fmt.Sprintf(tc.format, 2, 3), "\n")))
			}
			for i := 0; i < 32; i++ {
				k := (37*i + 1) % len(real)
				part := append([]byte(nil), real[:k]...)
				part = append(part, byte(i*17))
				cases = append(cases, append(part, real[k+1:]...))
			}
			calls := 0
			for i, src := range cases {
				scan := ccore.NewTableScan(cfg.Tables, src)
				got, stop := p.Parse(src)
				want, why := ref.ParseWithScan(src, nil, scan)
				calls += scan.Calls()
				if got == nil || want == nil || stop != "" || why != "" {
					t.Fatalf("case %d stopped: %q / %q", i, stop, why)
				}
				gh, gn := p.Records(got, nil)
				wh, wn := ref.Records(want, nil)
				if gh != wh || gn != wn || gn == 0 || p.Digest(got) != ref.Digest(want) || p.ArenaDigest(got) != ref.ArenaDigest(want) ||
					p.Stats() != ref.Stats() || p.Operations() != ref.Operations() || p.FastReductions() != ref.FastReductions() {
					t.Fatalf("case %d (%d bytes): records %x/%d vs %x/%d, stats %+v vs %+v", i, len(src), gh, gn, wh, wn, p.Stats(), ref.Stats())
				}
				got.Release()
				want.Release()
			}
			if calls == 0 {
				t.Fatal("no reference scans")
			}
			t.Logf("%s: %d inputs, %d Go reference scans", ccore.BackendMode(), len(cases), calls)
		})
	}
}
