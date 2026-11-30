//go:build linux && cgo && treesitter_c_parity

package cgoharness

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

// Check the legacy fallback on the same locked inputs as the counter ledger.
func TestLegacyScannerCliff(t *testing.T) {
	for _, fixture := range []cliffInput{
		{"nginx", "nginx", cliffSample, "testdata/real/nginx", 567, "e8ddc4ea41680f46f568076e7bccd2b03bd449d65d683b19de0cd9ed249cf526"},
		{"nim", "nim", cliffSample, "testdata/real/nim", 2049, "1876751edf1064b0175966d24964de34f3169369e977d73b61c342fadbe8eea1"},
	} {
		t.Run(fixture.Name, func(t *testing.T) {
			source := loadCliffInput(t, fixture)
			lang, oracle := ccoreLanguages(t, fixture.Grammar)
			c := measureCliffC(t, oracle, source)
			legacy := measureCliffGo(t, lang, func(parser *gts.Parser) (*gts.Tree, error) {
				return parser.Parse(source)
			}, false)
			if c.HasError || c.RootEnd != uint32(len(source)) {
				t.Fatalf("pinned C did not accept the entire input: error=%t end=%d", c.HasError, c.RootEnd)
			}
			if !legacy.Accepted || legacy.HasError || legacy.RootEnd != c.RootEnd || legacy.TreeSHA256 != c.TreeSHA256 {
				t.Fatalf("legacy tree differs from pinned C: stop=%s error=%t end=%d tree=%s, C tree=%s",
					legacy.Stop, legacy.HasError, legacy.RootEnd, legacy.TreeSHA256, c.TreeSHA256)
			}
			if !legacy.Frontier.Measured || legacy.Tokens == 0 {
				t.Fatal("legacy parser did not measure its frontier")
			}
			t.Logf("legacy share %.2f%%, pinned C share %.2f%%", 100*legacy.Frontier.MultiShare, 100*c.Frontier.MultiShare)
			if failures := benchfixtures.CliffFailures(legacy.Frontier, c.Frontier); len(failures) != 0 {
				t.Fatalf("legacy cliff failures: %v", failures)
			}
		})
	}
}
