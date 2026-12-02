package benchfixtures

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed w5_work_exemptions.json
var w5WorkExemptionsJSON []byte

// W5TokenExemption permits one exact failing token receipt until certificate
// v2 (universal-core PR 1.2). It never changes the work ceiling.
type W5TokenExemption struct {
	FixtureSHA256        string `json:"fixture_sha256"`
	Cell                 string `json:"cell"`
	Class                string `json:"class"`
	Value                uint64 `json:"value"`
	Ceiling              uint64 `json:"ceiling"`
	ExpiresAtCertificate int    `json:"expires_at_certificate"`
}

// W5CellKey identifies one concrete (fixture, cell, class) observation in a W5
// transient-error sweep.
type W5CellKey struct {
	FixtureSHA256 string
	Cell          string
	Class         string
}

func (e W5TokenExemption) key() W5CellKey {
	return W5CellKey{FixtureSHA256: e.FixtureSHA256, Cell: e.Cell, Class: e.Class}
}

const w5TypeScriptFixtureSHA256 = "4733779015d7c5d5e4c3cdcc588e84d726a936a96a07ba2ab00fd4920c44e507"

// The membership ratchet is empty at v1.0: all six legacy typescript/1MB
// transient-error receipts were retired once internal/ccore brought them well
// under ceiling. Additions, substitutions, changed values, and later expiry
// versions are forbidden.
var approvedW5TokenReceipts = map[W5CellKey]uint64{}

// RequiredW5SlowTierCells returns the six retired typescript/1MB transient-error
// cells that must still be observed and pass under ceiling during a full W5
// slow-tier sweep, so silently skipping or renaming them cannot pass Complete.
func RequiredW5SlowTierCells() []W5CellKey {
	return []W5CellKey{
		{FixtureSHA256: w5TypeScriptFixtureSHA256, Cell: "typescript/1MB/start", Class: "delete-transient-error"},
		{FixtureSHA256: w5TypeScriptFixtureSHA256, Cell: "typescript/1MB/middle", Class: "delete-transient-error"},
		{FixtureSHA256: w5TypeScriptFixtureSHA256, Cell: "typescript/1MB/end", Class: "delete-transient-error"},
		{FixtureSHA256: w5TypeScriptFixtureSHA256, Cell: "typescript/1MB/start", Class: "replace-transient-error"},
		{FixtureSHA256: w5TypeScriptFixtureSHA256, Cell: "typescript/1MB/middle", Class: "replace-transient-error"},
		{FixtureSHA256: w5TypeScriptFixtureSHA256, Cell: "typescript/1MB/end", Class: "replace-transient-error"},
	}
}

func W5TokenExemptions() ([]W5TokenExemption, error) {
	var entries []W5TokenExemption
	if err := json.Unmarshal(w5WorkExemptionsJSON, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

type W5WorkExemptions struct {
	entries  map[W5CellKey]W5TokenExemption
	seen     map[W5CellKey]bool
	observed map[W5CellKey]bool
}

func NewW5WorkExemptions(entries []W5TokenExemption, certificateVersion int) (*W5WorkExemptions, error) {
	g := &W5WorkExemptions{
		entries:  make(map[W5CellKey]W5TokenExemption),
		seen:     make(map[W5CellKey]bool),
		observed: make(map[W5CellKey]bool),
	}
	for _, e := range entries {
		key := e.key()
		value, approved := approvedW5TokenReceipts[key]
		if !approved || value != e.Value || e.Ceiling != 262400 || e.ExpiresAtCertificate != 2 {
			return nil, fmt.Errorf("unapproved W5 token exemption: %s/%s", e.Cell, e.Class)
		}
		if certificateVersion >= e.ExpiresAtCertificate {
			return nil, fmt.Errorf("expired W5 token exemption: %s/%s (certificate v%d)", e.Cell, e.Class, certificateVersion)
		}
		if _, duplicate := g.entries[key]; duplicate {
			return nil, fmt.Errorf("duplicate W5 token exemption: %s/%s", e.Cell, e.Class)
		}
		g.entries[key] = e
	}
	return g, nil
}

// Check also observes passing cells so an exemption cannot conceal an
// improvement or a different failing value, and so Complete can prove that
// required cells were actually exercised even when the exemption list is empty.
func (g *W5WorkExemptions) Check(fixture, cell, class string, value, ceiling uint64) error {
	key := W5CellKey{FixtureSHA256: fixture, Cell: cell, Class: class}
	g.observed[key] = true
	if e, ok := g.entries[key]; ok {
		if value != e.Value || ceiling != e.Ceiling || value <= ceiling {
			return fmt.Errorf("stale W5 token exemption: %s/%s got=%d ceiling=%d receipt=%d/%d", cell, class, value, ceiling, e.Value, e.Ceiling)
		}
		g.seen[key] = true
		return nil
	}
	if value > ceiling {
		return fmt.Errorf("%s/%s: tokensConsumed=%d exceeds deterministic linear-work ceiling %d", cell, class, value, ceiling)
	}
	return nil
}

// Complete fails closed unless:
//   - every active exemption entry matched a failing observation,
//   - every required cell key passed in was observed by Check, and
//   - at least one cell was observed (preventing a vacuous 0-cell pass).
func (g *W5WorkExemptions) Complete(required ...W5CellKey) error {
	for key := range g.entries {
		if !g.seen[key] {
			return fmt.Errorf("W5 token exemption has no matching failing cell: %s/%s", key.Cell, key.Class)
		}
	}
	for _, key := range required {
		if !g.observed[key] {
			return fmt.Errorf("required W5 cell was not observed: %s/%s (fixture=%s)", key.Cell, key.Class, key.FixtureSHA256)
		}
	}
	if len(g.observed) == 0 {
		return fmt.Errorf("W5 work-exemption sweep observed zero cells")
	}
	return nil
}
