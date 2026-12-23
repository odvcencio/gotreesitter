//go:build !grammar_subset || grammar_subset_toml

package grammars

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestParseTomlRealWorldSample(t *testing.T) {
	const srcText = `# This is a TOML document.

title = "TOML Example"

[owner]
name = "Tom Preston-Werner"
dob = 1979-05-27T07:32:00-08:00 # First class dates

[database]
server = "192.168.1.1"
ports = [ 8001, 8001, 8002 ]
connection_max = 5000
enabled = true

[servers]

  # Indentation (tabs and/or spaces) is allowed but not required
  [servers.alpha]
  ip = "10.0.0.1"
  dc = "eqdc10"

  [servers.beta]
  ip = "10.0.0.2"
  dc = "eqdc10"

[clients]
data = [ ["gamma", "delta"], [1, 2] ]

# Line breaks are OK when inside arrays
hosts = [
  "alpha",
  "omega"
]
`

	entry := DetectLanguage("fixture.toml")
	if entry == nil {
		t.Fatal("failed to detect toml entry")
	}

	src := []byte(srcText)
	lang := entry.Language()
	report := EvaluateParseSupport(*entry, lang)
	if report.Backend != ParseBackendDFA && report.Backend != ParseBackendDFAPartial {
		t.Fatalf("registered TOML backend = %q, want native lexer backend", report.Backend)
	}

	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if tree == nil || tree.RootNode() == nil {
		t.Fatal("Parse returned nil root")
	}

	root := tree.RootNode()
	rt := tree.ParseRuntime()
	if root.HasError() || root.EndByte() != uint32(len(src)) || rt.StopReason != gotreesitter.ParseStopAccepted || rt.Truncated {
		t.Fatalf("registered TOML parse failed: hasError=%v end=%d len=%d runtime=%s",
			root.HasError(), root.EndByte(), len(src), rt.Summary())
	}
}
