//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

const awkRecoveredSourceSHA = "f3dd8c811b2ad06c865fb1ad59ac0098fef57bdbb89377ac96ddb4e845f6bfba"

func awkRecoveredFixture(t *testing.T) []byte {
	t.Helper()
	encoded, err := os.ReadFile("../testdata/awk_recovered_rule_split/T.gawk.b64")
	if err != nil {
		t.Fatal(err)
	}
	source, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(encoded)), ""))
	if err != nil {
		t.Fatal(err)
	}
	if len(source) != 7392 || fmt.Sprintf("%x", sha256.Sum256(source)) != awkRecoveredSourceSHA {
		t.Fatal("tracked T.gawk fixture identity changed")
	}
	return source
}

func TestAWKRecoveredProductionMatchesLockedC(t *testing.T) {
	source := awkRecoveredFixture(t)
	language := grammars.AwkLanguage()
	cLanguage, err := COracleLanguage("awk")
	if err != nil {
		t.Fatal(err)
	}
	cTree := receiptCTree(t, cLanguage, source)
	defer cTree.Close()
	cDigest, err := COracleDeepDigest(cTree)
	if err != nil {
		t.Fatal(err)
	}
	parser := gotreesitter.NewParser(language)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	inspection, err := benchfixtures.InspectGoTree(tree.RootNode(), language)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.SHA256 != cDigest {
		t.Fatalf("Go digest = %s, locked C = %s", inspection.SHA256, cDigest)
	}
	if divergence := FirstDivergenceDumpV1(tree.RootNode(), language, cTree.RootNode()); divergence != nil {
		t.Fatalf("locked-C tree divergence: %+v", divergence)
	}
}
