// Command grammardashboard builds the 206-grammar status dashboard from
// checked-in repository sources and checks that docs/grammar-dashboard.md
// stays current.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
)

const (
	defaultDashboardRelPath = "docs/grammar-dashboard.md"
	schemaVersion           = 1
)

var sourceFiles = []string{
	"grammars/grammar_blobs/*.bin",
	"testdata/ccore_certificates.json",
	"roottest/admission/testdata/route_reachability.golden",
	"cmd/ts2go/testdata/blob_freshness_allowlist.txt",
	"grammars/grammar_ownership.go",
	"grammars/update_tier1_top50.txt",
	"docs/v1-design.md",
	"docs/roadmap.md",
}

type modeSpec struct {
	bit  uint8
	name string
}

var modeSpecs = []modeSpec{
	{bit: certified.Fresh, name: "Fresh"},
	{bit: certified.Recover, name: "Recover"},
	{bit: certified.Incr, name: "Incr"},
	{bit: certified.Scan, name: "Scanner"},
	{bit: certified.Ranges, name: "Ranges"},
	{bit: certified.Forest, name: "Forest"},
	{bit: certified.ErrReuse, name: "ErrReuse"},
}

const knownModesMask = certified.Fresh | certified.Recover | certified.Scan |
	certified.Incr | certified.Ranges | certified.Forest | certified.ErrReuse

type certRecord struct {
	BlobSHA256   string   `json:"BlobSHA256"`
	Modes        uint8    `json:"Modes"`
	Shortcut     string   `json:"Shortcut"`
	Digest       string   `json:"Digest"`
	Scanner      string   `json:"Scanner"`
	Checked      []string `json:"Checked"`
	ConfigSHA256 string   `json:"ConfigSHA256"`
	Providers    []string `json:"Providers"`
}

type ownershipInfo struct {
	Tier             int
	MaintenanceClass string
}

// RouteCells holds per-grammar counts from route_reachability.golden.
type RouteCells struct {
	Core    int `json:"core"`
	Compact int `json:"compact,omitempty"`
	Legacy  int `json:"legacy"`
	Skip    int `json:"skip,omitempty"`
	Error   int `json:"error,omitempty"`
	Total   int `json:"total"`
}

// GrammarStatus holds the combined status of one bundled grammar.
type GrammarStatus struct {
	Name             string      `json:"name"`
	BlobSHA256       string      `json:"blob_sha256"`
	Cohort           string      `json:"cohort"`
	CohortRank       int         `json:"cohort_rank,omitempty"`
	OwnershipTier    int         `json:"ownership_tier,omitempty"`
	MaintenanceClass string      `json:"maintenance_class"`
	Certified        bool        `json:"certified"`
	Modes            []string    `json:"modes,omitempty"`
	ModesMask        uint8       `json:"modes_mask,omitempty"`
	Scanner          string      `json:"scanner,omitempty"`
	Shortcut         string      `json:"shortcut,omitempty"`
	Providers        []string    `json:"providers,omitempty"`
	RouteCells       *RouteCells `json:"route_cells,omitempty"`
	Freshness        string      `json:"freshness"`
	StaleReasons     []string    `json:"stale_reasons,omitempty"`
}

// Summary aggregates fleet-wide metrics across all bundled grammars.
type Summary struct {
	TotalGrammars        int            `json:"total_grammars"`
	CertifiedGrammars    int            `json:"certified_grammars"`
	LegacyOnlyGrammars   int            `json:"legacy_only_grammars"`
	Top50Total           int            `json:"top50_total"`
	Top50Certified       int            `json:"top50_certified"`
	Top50Uncertified     []string       `json:"top50_uncertified"`
	Top100Total          int            `json:"top100_total"`
	Top100Certified      int            `json:"top100_certified"`
	Top100Uncertified    []string       `json:"top100_uncertified"`
	TailTotal            int            `json:"tail_total"`
	TailCertified        int            `json:"tail_certified"`
	Tier1Total           int            `json:"tier1_total"`
	Tier1Certified       int            `json:"tier1_certified"`
	OwnershipOwn         int            `json:"ownership_own"`
	OwnershipLead        int            `json:"ownership_lead"`
	OwnershipMirror      int            `json:"ownership_mirror"`
	FreshTS2GoBlobs      int            `json:"fresh_ts2go_blobs"`
	OwnedGrammargenBlobs int            `json:"owned_grammargen_blobs"`
	StaleBlobs           int            `json:"stale_blobs"`
	ModeCounts           map[string]int `json:"mode_counts"`
	ShortcutCounts       map[string]int `json:"shortcut_counts"`
	ProviderCounts       map[string]int `json:"provider_counts"`
	RouteEntryPoints     int            `json:"route_entry_points"`
	RouteCellsCore       int            `json:"route_cells_core"`
	RouteCellsCompact    int            `json:"route_cells_compact"`
	RouteCellsLegacy     int            `json:"route_cells_legacy"`
	RouteCellsSkip       int            `json:"route_cells_skip"`
	RouteCellsError      int            `json:"route_cells_error"`
	RouteCellsTotal      int            `json:"route_cells_total"`
}

// Dashboard is the root machine-readable manifest.
type Dashboard struct {
	SchemaVersion int             `json:"schema_version"`
	Sources       []string        `json:"sources"`
	Summary       Summary         `json:"summary"`
	Grammars      []GrammarStatus `json:"grammars"`
}

type config struct {
	repoRoot  string
	writeMD   string
	writeJSON string
	check     bool
	checkMD   string
}

func main() {
	var cfg config
	flag.StringVar(&cfg.repoRoot, "repo-root", ".", "repository root containing checked-in sources")
	flag.StringVar(&cfg.writeMD, "write-md", "", "write the Markdown dashboard to this path")
	flag.StringVar(&cfg.writeJSON, "write-json", "", "write the machine-readable JSON manifest to this path")
	flag.BoolVar(&cfg.check, "check", false, "verify docs/grammar-dashboard.md matches the generated dashboard")
	flag.StringVar(&cfg.checkMD, "md", defaultDashboardRelPath, "Markdown dashboard path verified by -check (relative to -repo-root if not absolute)")
	flag.Parse()

	if err := run(cfg, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(cfg config, stdout io.Writer) error {
	if cfg.check && (cfg.writeMD != "" || cfg.writeJSON != "") {
		return errors.New("grammardashboard: -check cannot be combined with -write-md or -write-json")
	}

	dash, err := Build(cfg.repoRoot)
	if err != nil {
		return err
	}
	md := RenderMarkdown(dash)

	if cfg.check {
		target := cfg.checkMD
		if target == "" {
			target = defaultDashboardRelPath
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(cfg.repoRoot, target)
		}
		existing, err := os.ReadFile(target)
		if err != nil {
			return fmt.Errorf("grammardashboard -check: read %s: %w (run: go run ./cmd/grammardashboard -write-md %s)", target, err, defaultDashboardRelPath)
		}
		if !bytes.Equal(existing, []byte(md)) {
			return fmt.Errorf("grammardashboard -check: %s is out of date (%s); regenerate with: go run ./cmd/grammardashboard -write-md %s",
				target, firstDiffLine(existing, []byte(md)), defaultDashboardRelPath)
		}
		fmt.Fprintf(stdout, "ok - %s is current (%d grammars, %d certified, %d/%d top-50, %d/%d top-100)\n",
			target, dash.Summary.TotalGrammars, dash.Summary.CertifiedGrammars,
			dash.Summary.Top50Certified, dash.Summary.Top50Total,
			dash.Summary.Top100Certified, dash.Summary.Top100Total)
		return nil
	}

	wrote := false
	if cfg.writeMD != "" {
		if err := writeFileAtomically(cfg.writeMD, []byte(md)); err != nil {
			return fmt.Errorf("write markdown %s: %w", cfg.writeMD, err)
		}
		wrote = true
	}
	if cfg.writeJSON != "" {
		raw, err := RenderJSON(dash)
		if err != nil {
			return err
		}
		if err := writeFileAtomically(cfg.writeJSON, raw); err != nil {
			return fmt.Errorf("write json %s: %w", cfg.writeJSON, err)
		}
		wrote = true
	}
	if !wrote {
		_, err := io.WriteString(stdout, md)
		return err
	}
	return nil
}

func writeFileAtomically(path string, data []byte) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, ".grammardashboard-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func firstDiffLine(got, want []byte) string {
	gLines := strings.Split(string(got), "\n")
	wLines := strings.Split(string(want), "\n")
	maxN := len(gLines)
	if len(wLines) > maxN {
		maxN = len(wLines)
	}
	for i := 0; i < maxN; i++ {
		var gl, wl string
		if i < len(gLines) {
			gl = gLines[i]
		}
		if i < len(wLines) {
			wl = wLines[i]
		}
		if gl != wl {
			return fmt.Sprintf("first diff at line %d", i+1)
		}
	}
	return fmt.Sprintf("length got=%d want=%d", len(got), len(want))
}

// Build reads all checked-in sources under repoRoot and builds a Dashboard.
func Build(repoRoot string) (*Dashboard, error) {
	blobs, shaToName, err := loadBlobs(filepath.Join(repoRoot, "grammars", "grammar_blobs"))
	if err != nil {
		return nil, err
	}
	certs, err := loadCertificates(filepath.Join(repoRoot, "testdata", "ccore_certificates.json"))
	if err != nil {
		return nil, err
	}
	certByName := make(map[string]certRecord, len(certs))
	for _, rec := range certs {
		sha := strings.ToLower(strings.TrimSpace(rec.BlobSHA256))
		name, ok := shaToName[sha]
		if !ok {
			return nil, fmt.Errorf("certificate blob %s matches no file in grammars/grammar_blobs", rec.BlobSHA256)
		}
		if _, dup := certByName[name]; dup {
			return nil, fmt.Errorf("duplicate certificate for grammar %q (%s)", name, sha)
		}
		if rec.Modes&^knownModesMask != 0 {
			return nil, fmt.Errorf("certificate for %q has unknown mode bits 0x%x", name, rec.Modes&^knownModesMask)
		}
		certByName[name] = rec
	}

	routeByName, routeEntryPoints, err := loadRouteReachability(filepath.Join(repoRoot, "roottest", "admission", "testdata", "route_reachability.golden"))
	if err != nil {
		return nil, err
	}
	for name := range routeByName {
		if _, ok := blobs[name]; !ok {
			return nil, fmt.Errorf("route_reachability.golden names unknown grammar %q", name)
		}
		if _, ok := certByName[name]; !ok {
			return nil, fmt.Errorf("route_reachability.golden names uncertified grammar %q", name)
		}
	}
	for name := range certByName {
		if _, ok := routeByName[name]; !ok {
			return nil, fmt.Errorf("certified grammar %q missing from route_reachability.golden", name)
		}
	}

	staleByName, err := loadBlobFreshnessAllowlist(filepath.Join(repoRoot, "cmd", "ts2go", "testdata", "blob_freshness_allowlist.txt"))
	if err != nil {
		return nil, err
	}
	for name := range staleByName {
		if _, ok := blobs[name]; !ok {
			return nil, fmt.Errorf("blob_freshness_allowlist.txt names unknown grammar %q", name)
		}
	}

	ownershipByName, err := loadOwnership(filepath.Join(repoRoot, "grammars", "grammar_ownership.go"))
	if err != nil {
		return nil, err
	}
	for name := range ownershipByName {
		if _, ok := blobs[name]; !ok {
			return nil, fmt.Errorf("grammar_ownership.go names unknown grammar %q", name)
		}
	}

	top50, top100, err := loadCohorts(
		filepath.Join(repoRoot, "grammars", "update_tier1_top50.txt"),
		filepath.Join(repoRoot, "docs", "v1-design.md"),
		filepath.Join(repoRoot, "docs", "roadmap.md"),
		blobs,
	)
	if err != nil {
		return nil, err
	}
	cohortRank := make(map[string]int, len(top100))
	for i, name := range top100 {
		cohortRank[name] = i + 1
	}

	names := make([]string, 0, len(blobs))
	for name := range blobs {
		names = append(names, name)
	}
	sort.Strings(names)

	summary := Summary{
		TotalGrammars:     len(names),
		Top50Total:        len(top50),
		Top100Total:       len(top100),
		TailTotal:         len(names) - len(top100),
		Top50Uncertified:  []string{},
		Top100Uncertified: []string{},
		ModeCounts:        make(map[string]int, len(modeSpecs)),
		ShortcutCounts:    map[string]int{"default": 0, "ordinary": 0, "token-stable": 0},
		ProviderCounts:    map[string]int{},
		RouteEntryPoints:  routeEntryPoints,
	}
	for _, m := range modeSpecs {
		summary.ModeCounts[m.name] = 0
	}

	grammars := make([]GrammarStatus, 0, len(names))
	for _, name := range names {
		rank := cohortRank[name]
		cohort := "tail"
		if rank >= 1 && rank <= len(top50) {
			cohort = "top50"
		} else if rank > len(top50) && rank <= len(top100) {
			cohort = "top100"
		}

		own, hasOwn := ownershipByName[name]
		maint := "mirror"
		tier := 0
		if hasOwn {
			maint = own.MaintenanceClass
			tier = own.Tier
		}
		if tier == 1 {
			summary.Tier1Total++
		}
		switch maint {
		case "own":
			summary.OwnershipOwn++
		case "lead":
			summary.OwnershipLead++
		default:
			summary.OwnershipMirror++
		}

		st := GrammarStatus{
			Name:             name,
			BlobSHA256:       blobs[name],
			Cohort:           cohort,
			CohortRank:       rank,
			OwnershipTier:    tier,
			MaintenanceClass: maint,
		}

		if rec, ok := certByName[name]; ok {
			st.Certified = true
			st.ModesMask = rec.Modes
			st.Modes = decodeModes(rec.Modes)
			st.Scanner = rec.Scanner
			sc := rec.Shortcut
			if sc == "" {
				sc = "default"
			}
			st.Shortcut = sc
			summary.ShortcutCounts[sc]++
			if len(rec.Providers) > 0 {
				provs := append([]string(nil), rec.Providers...)
				sort.Strings(provs)
				st.Providers = provs
				for _, p := range provs {
					summary.ProviderCounts[p]++
				}
			}
			for _, m := range st.Modes {
				summary.ModeCounts[m]++
			}
			summary.CertifiedGrammars++
			if tier == 1 {
				summary.Tier1Certified++
			}
			switch cohort {
			case "top50":
				summary.Top50Certified++
				summary.Top100Certified++
			case "top100":
				summary.Top100Certified++
			default:
				summary.TailCertified++
			}
		} else {
			summary.LegacyOnlyGrammars++
		}

		if rc, ok := routeByName[name]; ok {
			cp := *rc
			st.RouteCells = &cp
			summary.RouteCellsCore += rc.Core
			summary.RouteCellsCompact += rc.Compact
			summary.RouteCellsLegacy += rc.Legacy
			summary.RouteCellsSkip += rc.Skip
			summary.RouteCellsError += rc.Error
			summary.RouteCellsTotal += rc.Total
		}

		if reasons, isStale := staleByName[name]; isStale {
			st.Freshness = "stale"
			st.StaleReasons = reasons
			summary.StaleBlobs++
		} else if maint == "own" {
			st.Freshness = "own"
			summary.OwnedGrammargenBlobs++
		} else {
			st.Freshness = "fresh"
			summary.FreshTS2GoBlobs++
		}

		grammars = append(grammars, st)
	}

	for _, name := range top50 {
		if _, ok := certByName[name]; !ok {
			summary.Top50Uncertified = append(summary.Top50Uncertified, name)
		}
	}
	for _, name := range top100 {
		if _, ok := certByName[name]; !ok {
			summary.Top100Uncertified = append(summary.Top100Uncertified, name)
		}
	}

	return &Dashboard{
		SchemaVersion: schemaVersion,
		Sources:       append([]string(nil), sourceFiles...),
		Summary:       summary,
		Grammars:      grammars,
	}, nil
}

func decodeModes(mask uint8) []string {
	var out []string
	for _, spec := range modeSpecs {
		if mask&spec.bit != 0 {
			out = append(out, spec.name)
		}
	}
	return out
}

func hashBlobFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func loadBlobs(dir string) (map[string]string, map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("read grammar blobs %s: %w", dir, err)
	}
	blobs := make(map[string]string)
	shaToName := make(map[string]string)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".bin") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".bin")
		hexSum, err := hashBlobFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, nil, fmt.Errorf("hash blob %s: %w", entry.Name(), err)
		}
		if prev, dup := shaToName[hexSum]; dup {
			return nil, nil, fmt.Errorf("duplicate blob sha256 %s for %q and %q", hexSum, prev, name)
		}
		blobs[name] = hexSum
		shaToName[hexSum] = name
	}
	if len(blobs) == 0 {
		return nil, nil, fmt.Errorf("no .bin blobs found in %s", dir)
	}
	return blobs, shaToName, nil
}

func loadCertificates(path string) ([]certRecord, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read certificates %s: %w", path, err)
	}
	var records []certRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, fmt.Errorf("parse certificates %s: %w", path, err)
	}
	return records, nil
}

func loadRouteReachability(path string) (map[string]*RouteCells, int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, fmt.Errorf("read route reachability %s: %w", path, err)
	}
	byName := make(map[string]*RouteCells)
	entryPoints := make(map[string]struct{})
	for lineNo, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			return nil, 0, fmt.Errorf("%s:%d: expected 3 tab-separated fields, got %d", path, lineNo+1, len(fields))
		}
		lang, ep, cell := fields[0], fields[1], fields[2]
		entryPoints[ep] = struct{}{}
		rc := byName[lang]
		if rc == nil {
			rc = &RouteCells{}
			byName[lang] = rc
		}
		engine := cell
		if idx := strings.IndexByte(cell, ':'); idx >= 0 {
			engine = cell[:idx]
		}
		switch engine {
		case "core":
			rc.Core++
		case "compact":
			rc.Compact++
		case "legacy":
			rc.Legacy++
		case "skip":
			rc.Skip++
		case "error":
			rc.Error++
		default:
			return nil, 0, fmt.Errorf("%s:%d: unknown route engine %q in cell %q", path, lineNo+1, engine, cell)
		}
		rc.Total++
	}
	return byName, len(entryPoints), nil
}

func loadBlobFreshnessAllowlist(path string) (map[string][]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read blob freshness allowlist %s: %w", path, err)
	}
	stale := make(map[string][]string)
	for lineNo, line := range strings.Split(string(raw), "\n") {
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 1 || len(fields) > 2 {
			return nil, fmt.Errorf("%s:%d: unexpected freshness entry %q", path, lineNo+1, line)
		}
		name := fields[0]
		if _, dup := stale[name]; dup {
			return nil, fmt.Errorf("%s:%d: duplicate entry %q", path, lineNo+1, name)
		}
		var reasons []string
		if len(fields) == 2 {
			for _, part := range strings.Split(fields[1], ",") {
				part = strings.TrimSpace(part)
				if part != "" {
					reasons = append(reasons, part)
				}
			}
			sort.Strings(reasons)
		}
		stale[name] = reasons
	}
	return stale, nil
}

func loadOwnership(path string) (map[string]ownershipInfo, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parse ownership %s: %w", path, err)
	}
	classMap := map[string]string{
		"GrammarMaintenanceMirror": "mirror",
		"GrammarMaintenanceLead":   "lead",
		"GrammarMaintenanceOwn":    "own",
	}
	out := make(map[string]ownershipInfo)
	found := false
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name != "grammarOwnershipManifest" || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.CompositeLit)
				if !ok {
					return nil, fmt.Errorf("%s: grammarOwnershipManifest is not a map literal", path)
				}
				found = true
				for _, elt := range lit.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						return nil, fmt.Errorf("%s: unexpected non-keyed element in grammarOwnershipManifest", path)
					}
					keyLit, ok := kv.Key.(*ast.BasicLit)
					if !ok || keyLit.Kind != token.STRING {
						return nil, fmt.Errorf("%s: non-string key in grammarOwnershipManifest", path)
					}
					name, err := strconv.Unquote(keyLit.Value)
					if err != nil {
						return nil, fmt.Errorf("%s: unquote key %s: %w", path, keyLit.Value, err)
					}
					valLit, ok := kv.Value.(*ast.CompositeLit)
					if !ok {
						return nil, fmt.Errorf("%s: entry %q is not a struct literal", path, name)
					}
					info := ownershipInfo{MaintenanceClass: "mirror"}
					for _, field := range valLit.Elts {
						fkv, ok := field.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						fname, ok := fkv.Key.(*ast.Ident)
						if !ok {
							continue
						}
						switch fname.Name {
						case "Tier":
							numLit, ok := fkv.Value.(*ast.BasicLit)
							if !ok || numLit.Kind != token.INT {
								return nil, fmt.Errorf("%s: entry %q has non-integer Tier", path, name)
							}
							tier, err := strconv.Atoi(numLit.Value)
							if err != nil {
								return nil, fmt.Errorf("%s: entry %q Tier: %w", path, name, err)
							}
							info.Tier = tier
						case "MaintenanceClass":
							id, ok := fkv.Value.(*ast.Ident)
							if !ok {
								return nil, fmt.Errorf("%s: entry %q MaintenanceClass is not an identifier", path, name)
							}
							cls, ok := classMap[id.Name]
							if !ok {
								return nil, fmt.Errorf("%s: entry %q unknown MaintenanceClass %q", path, name, id.Name)
							}
							info.MaintenanceClass = cls
						}
					}
					out[strings.ToLower(strings.TrimSpace(name))] = info
				}
			}
		}
	}
	if !found || len(out) == 0 {
		return nil, fmt.Errorf("%s: grammarOwnershipManifest not found or empty", path)
	}
	return out, nil
}

func loadCohorts(tier1Path, v1DesignPath, roadmapPath string, blobs map[string]string) (top50 []string, top100 []string, err error) {
	base50, err := loadLineList(tier1Path)
	if err != nil {
		return nil, nil, err
	}
	added, replaced, err := parseTop50Replacements(v1DesignPath)
	if err != nil {
		return nil, nil, err
	}
	if len(added) != len(replaced) {
		return nil, nil, fmt.Errorf("%s: replacement count mismatch (%d vs %d)", v1DesignPath, len(added), len(replaced))
	}
	replMap := make(map[string]string, len(replaced))
	for i := range replaced {
		replMap[replaced[i]] = added[i]
	}

	top50 = make([]string, 0, len(base50))
	seen50 := make(map[string]bool, len(base50))
	for _, name := range base50 {
		if target, ok := replMap[name]; ok {
			name = target
		}
		if _, exists := blobs[name]; !exists {
			return nil, nil, fmt.Errorf("top-50 grammar %q has no blob", name)
		}
		if seen50[name] {
			return nil, nil, fmt.Errorf("duplicate top-50 grammar %q", name)
		}
		seen50[name] = true
		top50 = append(top50, name)
	}
	if len(top50) != 50 {
		return nil, nil, fmt.Errorf("expected 50 v1 top-50 grammars, got %d", len(top50))
	}

	pos57to100, err := parseRoadmapTop100Tail(roadmapPath)
	if err != nil {
		return nil, nil, err
	}

	top100 = make([]string, 0, len(top50)+len(replaced)+len(pos57to100))
	seen100 := make(map[string]bool, 100)
	addUnique := func(list []string, label string) error {
		for _, name := range list {
			if _, exists := blobs[name]; !exists {
				return fmt.Errorf("%s grammar %q has no blob", label, name)
			}
			if seen100[name] {
				return fmt.Errorf("duplicate top-100 grammar %q", name)
			}
			seen100[name] = true
			top100 = append(top100, name)
		}
		return nil
	}
	if err := addUnique(top50, "top-50"); err != nil {
		return nil, nil, err
	}
	if err := addUnique(replaced, "positions 51-56"); err != nil {
		return nil, nil, err
	}
	if err := addUnique(pos57to100, "positions 57-100"); err != nil {
		return nil, nil, err
	}
	if len(top100) != 100 {
		return nil, nil, fmt.Errorf("expected 100 top-100 grammars, got %d", len(top100))
	}
	return top50, top100, nil
}

func loadLineList(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out, nil
}

var displayNameAliases = map[string]string{
	"protobuf": "proto",
}

func canonicalGrammarName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "and ")
	s = strings.Trim(s, " `.,;:")
	if alias, ok := displayNameAliases[s]; ok {
		return alias
	}
	return s
}

func parseCommaList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name := canonicalGrammarName(part)
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

func parseTop50Replacements(path string) (added, replaced []string, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	text := string(raw)
	idx := strings.Index(text, "### Top-50 membership")
	if idx < 0 {
		return nil, nil, fmt.Errorf("%s: missing '### Top-50 membership' section", path)
	}
	section := text[idx:]
	if next := strings.Index(section[len("### Top-50 membership"):], "\n##"); next >= 0 {
		section = section[:len("### Top-50 membership")+next]
	}
	for _, line := range strings.Split(section, "\n") {
		line = strings.TrimSpace(line)
		rIdx := strings.Index(line, " replace ")
		if rIdx < 0 {
			continue
		}
		left := line[:rIdx]
		right := line[rIdx+len(" replace "):]
		if wIdx := strings.Index(right, ", which "); wIdx >= 0 {
			right = right[:wIdx]
		}
		added = parseCommaList(left)
		replaced = parseCommaList(right)
		if len(added) > 0 && len(added) == len(replaced) {
			return added, replaced, nil
		}
	}
	return nil, nil, fmt.Errorf("%s: could not parse top-50 replacement rule under '### Top-50 membership'", path)
}

func parseRoadmapTop100Tail(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	text := string(raw)
	header := "### The top 100 for the next minor release"
	idx := strings.Index(text, header)
	if idx < 0 {
		return nil, fmt.Errorf("%s: missing %q section", path, header)
	}
	section := text[idx+len(header):]
	openFence := strings.Index(section, "```text\n")
	if openFence < 0 {
		return nil, fmt.Errorf("%s: missing ```text block under %q", path, header)
	}
	body := section[openFence+len("```text\n"):]
	closeFence := strings.Index(body, "```")
	if closeFence < 0 {
		return nil, fmt.Errorf("%s: unclosed ```text block under %q", path, header)
	}
	names := strings.Fields(body[:closeFence])
	if len(names) == 0 {
		return nil, fmt.Errorf("%s: empty top-100 list under %q", path, header)
	}
	return names, nil
}

// RenderJSON encodes the dashboard as deterministic, indented JSON.
func RenderJSON(dash *Dashboard) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(dash); err != nil {
		return nil, fmt.Errorf("encode dashboard json: %w", err)
	}
	return buf.Bytes(), nil
}

func pct(part, total int) string {
	if total == 0 {
		return "0.0%"
	}
	return fmt.Sprintf("%.1f%%", float64(part)*100/float64(total))
}

// RenderMarkdown renders the checked-in docs/grammar-dashboard.md page.
func RenderMarkdown(dash *Dashboard) string {
	s := dash.Summary
	var b strings.Builder

	b.WriteString("# Grammar status dashboard\n\n")
	b.WriteString("<!-- Code generated by go run ./cmd/grammardashboard -write-md docs/grammar-dashboard.md; DO NOT EDIT. -->\n\n")
	b.WriteString("Generated deterministically from checked-in repository sources by `cmd/grammardashboard`.\n")
	b.WriteString("Verify freshness with `go run ./cmd/grammardashboard -check`, regenerate with\n")
	b.WriteString("`go run ./cmd/grammardashboard -write-md docs/grammar-dashboard.md`, or emit machine-readable JSON with\n")
	b.WriteString("`go run ./cmd/grammardashboard -write-json <path>`.\n\n")

	b.WriteString("## Summary\n\n")
	b.WriteString("| Measure | Value | Share | Source |\n")
	b.WriteString("| --- | --- | --- | --- |\n")
	fmt.Fprintf(&b, "| Certified grammars (`internal/ccore`) | %d / %d | %s | [`testdata/ccore_certificates.json`](../testdata/ccore_certificates.json) |\n",
		s.CertifiedGrammars, s.TotalGrammars, pct(s.CertifiedGrammars, s.TotalGrammars))
	fmt.Fprintf(&b, "| Certified v1 top-50 | %d / %d | %s | [`grammars/update_tier1_top50.txt`](../grammars/update_tier1_top50.txt) + [v1-design.md](v1-design.md#top-50-membership) |\n",
		s.Top50Certified, s.Top50Total, pct(s.Top50Certified, s.Top50Total))
	fmt.Fprintf(&b, "| Certified top-100 (minor-release cohort) | %d / %d | %s | [roadmap.md](roadmap.md#the-top-100-for-the-next-minor-release) |\n",
		s.Top100Certified, s.Top100Total, pct(s.Top100Certified, s.Top100Total))
	fmt.Fprintf(&b, "| Certified long-tail (101–%d) | %d / %d | %s | `grammars/grammar_blobs/*.bin` |\n",
		s.TotalGrammars, s.TailCertified, s.TailTotal, pct(s.TailCertified, s.TailTotal))
	fmt.Fprintf(&b, "| Certified Tier 1 ownership set | %d / %d | %s | [`grammars/grammar_ownership.go`](../grammars/grammar_ownership.go) |\n",
		s.Tier1Certified, s.Tier1Total, pct(s.Tier1Certified, s.Tier1Total))
	fmt.Fprintf(&b, "| Legacy-only grammars | %d / %d | %s | uncertified blobs |\n",
		s.LegacyOnlyGrammars, s.TotalGrammars, pct(s.LegacyOnlyGrammars, s.TotalGrammars))
	fmt.Fprintf(&b, "| Blob freshness | %d fresh ts2go, %d own, %d stale | %s not stale | [`cmd/ts2go/testdata/blob_freshness_allowlist.txt`](../cmd/ts2go/testdata/blob_freshness_allowlist.txt) |\n",
		s.FreshTS2GoBlobs, s.OwnedGrammargenBlobs, s.StaleBlobs, pct(s.FreshTS2GoBlobs+s.OwnedGrammargenBlobs, s.TotalGrammars))
	fmt.Fprintf(&b, "| Ownership custody | %d own, %d lead, %d mirror | %d Tier 1 | [`grammars/grammar_ownership.go`](../grammars/grammar_ownership.go) |\n",
		s.OwnershipOwn, s.OwnershipLead, s.OwnershipMirror, s.Tier1Total)
	fmt.Fprintf(&b, "| Certified route reachability (%d entry points) | %d core, %d legacy, %d skip | %s core | [`roottest/admission/testdata/route_reachability.golden`](../roottest/admission/testdata/route_reachability.golden) |\n",
		s.RouteEntryPoints, s.RouteCellsCore, s.RouteCellsLegacy, s.RouteCellsSkip, pct(s.RouteCellsCore, s.RouteCellsTotal))

	b.WriteString("\n## Certified modes, shortcuts, and providers\n\n")
	b.WriteString("| Capability | Certified grammars | Share of certified |\n")
	b.WriteString("| --- | --- | --- |\n")
	for _, spec := range modeSpecs {
		n := s.ModeCounts[spec.name]
		fmt.Fprintf(&b, "| Mode `%s` | %d | %s |\n", spec.name, n, pct(n, s.CertifiedGrammars))
	}
	seenShortcuts := make(map[string]bool, len(s.ShortcutCounts))
	shortcuts := []string{"default", "ordinary", "token-stable"}
	var extraShortcuts []string
	for sc := range s.ShortcutCounts {
		if sc != "default" && sc != "ordinary" && sc != "token-stable" {
			extraShortcuts = append(extraShortcuts, sc)
		}
	}
	sort.Strings(extraShortcuts)
	shortcuts = append(shortcuts, extraShortcuts...)
	for _, sc := range shortcuts {
		if seenShortcuts[sc] {
			continue
		}
		seenShortcuts[sc] = true
		n := s.ShortcutCounts[sc]
		fmt.Fprintf(&b, "| Shortcut `%s` | %d | %s |\n", sc, n, pct(n, s.CertifiedGrammars))
	}
	provNames := make([]string, 0, len(s.ProviderCounts))
	for p := range s.ProviderCounts {
		provNames = append(provNames, p)
	}
	sort.Strings(provNames)
	for _, p := range provNames {
		n := s.ProviderCounts[p]
		fmt.Fprintf(&b, "| Provider `%s` | %d | %s |\n", p, n, pct(n, s.CertifiedGrammars))
	}

	b.WriteString("\n## Uncertified cohort backlog\n\n")
	fmt.Fprintf(&b, "- **v1 top-50 remaining (%d):** %s\n", len(s.Top50Uncertified), formatCodeList(s.Top50Uncertified))
	var pos51to100Uncert []string
	top50UncertSet := make(map[string]bool, len(s.Top50Uncertified))
	for _, n := range s.Top50Uncertified {
		top50UncertSet[n] = true
	}
	for _, n := range s.Top100Uncertified {
		if !top50UncertSet[n] {
			pos51to100Uncert = append(pos51to100Uncert, n)
		}
	}
	fmt.Fprintf(&b, "- **Top-100 positions 51–100 remaining (%d):** %s\n", len(pos51to100Uncert), formatCodeList(pos51to100Uncert))

	fmt.Fprintf(&b, "\n## All %d grammars\n\n", s.TotalGrammars)
	b.WriteString("Columns: `Route cells` reports `core/legacy/skip` cells from `route_reachability.golden` (`-` for legacy-only grammars). `Blob SHA-256` shows the first 12 hex characters (full hashes are in the `-write-json` manifest).\n\n")
	b.WriteString("| Grammar | Cohort | Custody | Engine | Modes | Shortcut | Providers | Route cells | Freshness | Blob SHA-256 |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, g := range dash.Grammars {
		cohort := "tail"
		switch g.Cohort {
		case "top50":
			cohort = fmt.Sprintf("top-50 (#%d)", g.CohortRank)
		case "top100":
			cohort = fmt.Sprintf("top-100 (#%d)", g.CohortRank)
		}
		custody := g.MaintenanceClass
		if g.OwnershipTier > 0 {
			custody = fmt.Sprintf("T%d %s", g.OwnershipTier, g.MaintenanceClass)
		}
		engine := "legacy"
		modes := "-"
		shortcut := "-"
		providers := "-"
		if g.Certified {
			engine = "ccore"
			modes = strings.Join(g.Modes, ", ")
			shortcut = g.Shortcut
			if len(g.Providers) > 0 {
				providers = strings.Join(g.Providers, ", ")
			}
		}
		route := "-"
		if g.RouteCells != nil {
			route = fmt.Sprintf("%d/%d/%d", g.RouteCells.Core, g.RouteCells.Legacy, g.RouteCells.Skip)
		}
		fresh := g.Freshness
		if g.Freshness == "stale" && len(g.StaleReasons) > 0 {
			fresh = "stale: " + strings.Join(g.StaleReasons, ",")
		}
		shortSHA := g.BlobSHA256
		if len(shortSHA) > 12 {
			shortSHA = shortSHA[:12]
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s | %s | %s | %s | `%s` |\n",
			g.Name, cohort, custody, engine, modes, shortcut, providers, route, fresh, shortSHA)
	}

	return b.String()
}

func formatCodeList(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	parts := make([]string, len(items))
	for i, item := range items {
		parts[i] = "`" + item + "`"
	}
	return strings.Join(parts, ", ")
}
