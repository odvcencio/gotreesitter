//go:build !grammar_subset

package grammars

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// failedScanCheck is a scanner that compares its payload after each failed scan with one that was
// restored to the state before the scan.
type failedScanCheck struct {
	gotreesitter.ExternalScanner
	scans  int
	differ string // the first difference
}

type failedScanPayload struct {
	used, restored any
	state          []byte
}

func (c *failedScanCheck) Create() any {
	return &failedScanPayload{used: c.ExternalScanner.Create(), restored: c.ExternalScanner.Create()}
}

func (c *failedScanCheck) Destroy(payload any) {
	c.ExternalScanner.Destroy(payload.(*failedScanPayload).used)
	c.ExternalScanner.Destroy(payload.(*failedScanPayload).restored)
}

func (c *failedScanCheck) Serialize(payload any, buf []byte) int {
	return c.ExternalScanner.Serialize(payload.(*failedScanPayload).used, buf)
}

func (c *failedScanCheck) Deserialize(payload any, buf []byte) {
	p := payload.(*failedScanPayload)
	p.state = append(p.state[:0], buf...)
	c.ExternalScanner.Deserialize(p.used, buf)
}

func (c *failedScanCheck) Scan(payload any, lexer *gotreesitter.ExternalLexer, valid []bool) bool {
	p := payload.(*failedScanPayload)
	if c.ExternalScanner.Scan(p.used, lexer, valid) {
		return true
	}
	c.scans++
	c.ExternalScanner.Deserialize(p.restored, p.state)
	if used, restored := c.show(p.used), c.show(p.restored); used != restored && c.differ == "" {
		c.differ = fmt.Sprintf("after the scan %s, before it %s", used, restored)
	}
	return false
}

// show returns the state that the scanner saves of a payload, and all fields of the payload. It
// saves first, because some payloads note whether the last save held all of the state.
func (c *failedScanCheck) show(payload any) string {
	saved := make([]byte, 1024)
	saved = saved[:c.ExternalScanner.Serialize(payload, saved)]
	return fmt.Sprintf("%x %+v", saved, payload)
}

// TestFailedScansPreserveTheStateWhereDeclared: after a failed scan, the runtime does not restore the
// state of a scanner that declares PreservesStateOnScanFailure. So the scan must leave the payload as
// it was. The test parses the sample of each such language as it is and without each of its bytes.
func TestFailedScansPreserveTheStateWhereDeclared(t *testing.T) {
	declared := 0
	for _, entry := range AllLanguages() {
		scanner, ok := entry.Language().ExternalScanner.(interface{ PreservesStateOnScanFailure() bool })
		if !ok || !scanner.PreservesStateOnScanFailure() {
			continue
		}
		declared++
		lang, err := LoadLanguage(entry.Name, BlobByName(entry.Name)) // a copy of our own
		if err != nil {
			t.Fatal(err)
		}
		check := &failedScanCheck{ExternalScanner: lang.ExternalScanner}
		lang.ExternalScanner = check
		parser := gotreesitter.NewParser(lang)
		sample := []byte(ParseSmokeSample(entry.Name))
		for i := range len(sample) + 1 {
			tree, err := parser.Parse(slices.Delete(bytes.Clone(sample), min(i, len(sample)), min(i+1, len(sample))))
			if err != nil {
				t.Fatalf("%s: %v", entry.Name, err)
			}
			tree.Release()
		}
		if check.differ != "" {
			t.Errorf("%s: a failed scan changed the state: %s", entry.Name, check.differ)
		}
		if check.scans == 0 {
			t.Errorf("%s: no scan failed, so the test shows nothing", entry.Name)
		}
	}
	if declared < 41 {
		t.Errorf("%d scanners declare that they preserve their state, want at least 41", declared)
	}
}
