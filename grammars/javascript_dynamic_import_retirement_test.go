//go:build !grammar_subset

package grammars

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

const (
	javaScriptDynamicImportPositiveControlCommit = "143936b2a62b44eb779dda835b09abe0c26cc6d5"
	javaScriptDynamicImportProducerFixCommit     = "eee20b8a54a1608b47cce0ab7fb934651e204d66"
	javaScriptDynamicImportBlobSHA256            = "9070c7af938b4bf4d8728e081ea6423e3ab02e5bbb13bdbf85172d7f0d82e2d5"
)

func TestJavaScriptDynamicImportRetirementRoutes(t *testing.T) {
	tests := []struct {
		name       string
		source     []byte
		sha256     string
		deepDigest string
		baseSource []byte
	}{
		{
			name:       "call",
			source:     []byte("import(\"foo\");\n"),
			sha256:     "d8df58099982cfa08eb81abba34eeff697541da9a833e24201212a446c3dfc32",
			deepDigest: "b1901d0041baf9c91907ae0662130263192c1f4007152f176c0a14095b03a99c",
			baseSource: []byte("fetch(\"foo\");\n"),
		},
		{
			name:       "awaited_call",
			source:     []byte("async function f() {\n  const m = await import(\"foo\");\n  return m;\n}\n"),
			sha256:     "ce37afad67db99de9253674850fd9f8ae5819ac22171535ba282e097e61e03f8",
			deepDigest: "e48a5956112fb1cec0f0de5b5121beca17795ab99b29e8ad8b8c9548737bd24a",
			baseSource: []byte("async function f() {\n  const m = await fetch(\"foo\");\n  return m;\n}\n"),
		},
	}
	blob, err := os.ReadFile("grammar_blobs/javascript.bin")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(blob)); got != javaScriptDynamicImportBlobSHA256 {
		t.Fatalf("JavaScript blob digest = %s, want %s", got, javaScriptDynamicImportBlobSHA256)
	}
	language := JavascriptLanguage()
	for _, symbol := range language.ExternalSymbols {
		index := int(symbol)
		if index >= 0 && index < len(language.SymbolNames) && language.SymbolNames[index] == "import" {
			t.Fatalf("dynamic import uses external scanner symbol %d", symbol)
		}
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := fmt.Sprintf("%x", sha256.Sum256(test.source)); got != test.sha256 {
				t.Fatalf("source digest = %s, want %s", got, test.sha256)
			}
			productionParser := gotreesitter.NewParser(language)
			production, err := productionParser.Parse(test.source)
			if err != nil {
				t.Fatal(err)
			}
			defer production.Release()
			if got := requireJavaScriptDynamicImportRetirementTree(t, "production", production, language); got != test.deepDigest {
				t.Fatalf("production digest = %s, want %s", got, test.deepDigest)
			}

			incrementalParser := gotreesitter.NewParser(language)
			oldTree, err := incrementalParser.Parse(test.baseSource)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(oldTree.Release)
			start := bytes.Index(test.baseSource, []byte("fetch"))
			if start < 0 {
				t.Fatal("incremental base has no fetch token")
			}
			startPoint := pointAtByte(test.baseSource, start)
			oldEndPoint := pointAtByte(test.baseSource, start+len("fetch"))
			newEndPoint := startPoint
			newEndPoint.Column += uint32(len("import"))
			oldTree.Edit(gotreesitter.InputEdit{
				StartByte:   uint32(start),
				OldEndByte:  uint32(start + len("fetch")),
				NewEndByte:  uint32(start + len("import")),
				StartPoint:  startPoint,
				OldEndPoint: oldEndPoint,
				NewEndPoint: newEndPoint,
			})
			incremental, profile, err := incrementalParser.ParseIncrementalProfiled(test.source, oldTree)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(incremental.Release)
			if !profile.OldTreeReuseRoute || profile.ReuseUnsupported || profile.ReusedSubtrees == 0 || profile.ReusedBytes == 0 {
				t.Fatalf("incremental route did not reuse the old tree: %+v", profile)
			}
			if got := requireJavaScriptDynamicImportRetirementTree(t, "incremental", incremental, language); got != test.deepDigest {
				t.Fatalf("incremental digest = %s, want %s", got, test.deepDigest)
			}
		})
	}
}

func requireJavaScriptDynamicImportRetirementTree(t *testing.T, route string, tree *gotreesitter.Tree, language *gotreesitter.Language) string {
	t.Helper()
	if tree.RootNode().HasError() {
		t.Fatalf("%s tree has an error node", route)
	}
	inspection, err := benchfixtures.InspectGoTree(tree.RootNode(), language)
	if err != nil {
		t.Fatal(err)
	}
	imports := javaScriptDynamicImportNodes(tree.RootNode(), language)
	if len(imports) != 1 {
		t.Fatalf("%s dynamic import count = %d", route, len(imports))
	}
	if imports[0].ChildCount() != 1 {
		t.Fatalf("%s import children = %d, want 1", route, imports[0].ChildCount())
	}
	child := imports[0].Child(0)
	if child == nil || child.IsNamed() || child.Type(language) != "import" || child.StartByte() != imports[0].StartByte() || child.EndByte() != imports[0].EndByte() {
		t.Fatalf("%s import child is not the native anonymous full-span token: parent=%v child=%v", route, imports[0], child)
	}
	t.Logf("%s digest=%s import_children=%d", route, inspection.SHA256, imports[0].ChildCount())
	return inspection.SHA256
}

func javaScriptDynamicImportNodes(root *gotreesitter.Node, language *gotreesitter.Language) []*gotreesitter.Node {
	var nodes []*gotreesitter.Node
	gotreesitter.Walk(root, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if node.IsNamed() && node.Type(language) == "import" {
			nodes = append(nodes, node)
		}
		return gotreesitter.WalkContinue
	})
	return nodes
}
