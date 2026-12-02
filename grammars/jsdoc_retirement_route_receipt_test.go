//go:build !grammar_subset

package grammars

import (
	"crypto/sha256"
	"fmt"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

const (
	jsdocProducerTrigger       = "/**\n * @param {string} name\n * @returns {number}\n */\n"
	jsdocProducerControl       = "/**\n * @param {string} name\n */\n"
	jsdocProducerTriggerSHA256 = "8a1683a43035994f3abf03f2f9556b96514a745018c5373ff77d3127fb27d201"
	jsdocProducerControlSHA256 = "0f4dbe6ca5d62b8c033c09ac26689c787a66298540c46b3af7a9760a7240b5ce"
	jsdocRetiredCompactRoute   = "fallback:compact candidate route retired (compiled out)"
)

func TestJsdocLexerSkipProvenanceRoutes(t *testing.T) {
	t.Setenv("GTS_DISPATCHER_CENSUS", "1")
	language := JsdocLanguage()
	for _, test := range []struct {
		name             string
		source           []byte
		sha256           string
		compactRoute     string
		forestRoute      string
		incrementalRoute string
	}{
		{
			name:             "multi_tag_trigger",
			source:           []byte(jsdocProducerTrigger),
			sha256:           jsdocProducerTriggerSHA256,
			compactRoute:     jsdocRetiredCompactRoute,
			forestRoute:      "fallback:51:22:dead_end",
			incrementalRoute: "fallback:external_scanner_unsupported",
		},
		{
			name:             "single_tag_control",
			source:           []byte(jsdocProducerControl),
			sha256:           jsdocProducerControlSHA256,
			compactRoute:     jsdocRetiredCompactRoute,
			forestRoute:      "fallback:32:0:eof_no_root",
			incrementalRoute: "fallback:external_scanner_unsupported",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := fmt.Sprintf("%x", sha256.Sum256(test.source)); got != test.sha256 {
				t.Fatalf("source SHA-256 = %s, want %s", got, test.sha256)
			}

			rawParser := gotreesitter.NewParser(language)
			rawParser.SetAdmissionCandidateRoute(false)
			raw, err := rawParser.ParseNoResultCompatibilityBenchmarkOnly(test.source)
			if err != nil {
				t.Fatalf("raw parse: %v", err)
			}
			t.Cleanup(raw.Release)

			productionParser := gotreesitter.NewParser(language)
			productionParser.SetAdmissionCandidateRoute(false)
			production, err := productionParser.Parse(test.source)
			if err != nil {
				t.Fatalf("production parse: %v", err)
			}
			t.Cleanup(production.Release)

			rawDigest := jsdocTreeDigest(t, raw, language)
			productionDigest := jsdocTreeDigest(t, production, language)
			jsdocRequireNoDispatchRewrites(t, raw, "raw")
			jsdocRequireNoDispatchRewrites(t, production, "production")
			if rawDigest != productionDigest {
				t.Fatalf("raw digest=%s production digest=%s", rawDigest, productionDigest)
			}
			t.Logf("witness=%s bytes=%d source_sha256=%s raw_digest=%s production_digest=%s raw_rewrites=%d production_rewrites=%d", test.name, len(test.source), test.sha256, rawDigest, productionDigest, raw.ParseRuntime().NormalizationNodesRewritten, production.ParseRuntime().NormalizationNodesRewritten)

			incrementalRoute, incrementalDigest := jsdocIncrementalRoute(t, language, test.source, productionDigest)
			if incrementalRoute != test.incrementalRoute {
				t.Fatalf("incremental route=%q, want %q", incrementalRoute, test.incrementalRoute)
			}
			t.Logf("incremental route=%s digest=%s", incrementalRoute, incrementalDigest)
		})
	}
}

func jsdocTreeDigest(t *testing.T, tree *gotreesitter.Tree, language *gotreesitter.Language) string {
	t.Helper()
	inspection, err := benchfixtures.InspectGoTree(tree.RootNode(), language)
	if err != nil {
		t.Fatal(err)
	}
	return inspection.SHA256
}

func jsdocRequireNoDispatchRewrites(t *testing.T, tree *gotreesitter.Tree, route string) {
	t.Helper()
	runtime := tree.ParseRuntime()
	if runtime.NormalizationNodesRewritten != 0 {
		t.Fatalf("%s route rewrote %d JSDoc nodes", route, runtime.NormalizationNodesRewritten)
	}
	if runtime.NormalizationPasses != nil {
		for _, pass := range *runtime.NormalizationPasses {
			if pass.Name == "dispatch.jsdoc" {
				t.Fatalf("%s route unexpectedly recorded retired dispatch.jsdoc: %+v", route, pass)
			}
		}
	}
}

func jsdocRequireDirectBypass(t *testing.T, tree *gotreesitter.Tree, route string) {
	t.Helper()
	runtime := tree.ParseRuntime()
	if runtime.NormalizationPassesRun != 0 || runtime.NormalizationNodesRewritten != 0 {
		t.Fatalf("%s route ran normalization: passes=%d rewrites=%d", route, runtime.NormalizationPassesRun, runtime.NormalizationNodesRewritten)
	}
	if runtime.NormalizationPasses != nil {
		for _, pass := range *runtime.NormalizationPasses {
			if pass.Name == "dispatch.jsdoc" {
				t.Fatalf("%s route unexpectedly recorded dispatch.jsdoc: %+v", route, pass)
			}
		}
	}
}

func jsdocRequireNoDispatchRewritesOrBypass(t *testing.T, tree *gotreesitter.Tree, route string) {
	t.Helper()
	jsdocRequireNoDispatchRewrites(t, tree, route)
}

func jsdocIncrementalRoute(t *testing.T, language *gotreesitter.Language, source []byte, wantDigest string) (string, string) {
	t.Helper()
	parser := gotreesitter.NewParser(language)
	parser.SetAdmissionCandidateRoute(false)
	variant := append(append([]byte(nil), source...), ' ')
	oldTree, err := parser.Parse(variant)
	if err != nil {
		t.Fatalf("incremental variant base parse: %v", err)
	}
	t.Cleanup(oldTree.Release)
	startPoint := pointAtByte(source, len(source))
	oldEndPoint := pointAtByte(variant, len(variant))
	oldTree.Edit(gotreesitter.InputEdit{
		StartByte:   uint32(len(source)),
		OldEndByte:  uint32(len(variant)),
		NewEndByte:  uint32(len(source)),
		StartPoint:  startPoint,
		OldEndPoint: oldEndPoint,
		NewEndPoint: startPoint,
	})
	tree, profile, err := parser.ParseIncrementalProfiled(source, oldTree)
	if err != nil {
		t.Fatalf("incremental parse: %v", err)
	}
	t.Cleanup(tree.Release)
	digest := jsdocTreeDigest(t, tree, language)
	if digest != wantDigest {
		t.Fatalf("incremental digest=%s production digest=%s profile=%+v", digest, wantDigest, profile)
	}
	if profile.ReuseUnsupported {
		if profile.ReuseUnsupportedReason == "" {
			t.Fatalf("incremental fallback has no reason: %+v", profile)
		}
		jsdocRequireNoDispatchRewrites(t, tree, "incremental fallback")
		return "fallback:" + profile.ReuseUnsupportedReason, digest
	}
	jsdocRequireDirectBypass(t, tree, "incremental reuse")
	if !profile.OldTreeReuseRoute || profile.ReusedSubtrees == 0 || profile.ReusedBytes == 0 {
		t.Fatalf("incremental route did not reuse the old tree: %+v", profile)
	}
	return fmt.Sprintf("reuse:%d:%d", profile.ReusedSubtrees, profile.ReusedBytes), digest
}
