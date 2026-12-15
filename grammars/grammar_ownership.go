package grammars

import "strings"

// GrammarMaintenanceClass describes gotreesitter's source custody for a
// built-in grammar.
type GrammarMaintenanceClass string

const (
	GrammarMaintenanceMirror GrammarMaintenanceClass = "mirror"
	GrammarMaintenanceLead   GrammarMaintenanceClass = "lead"
	GrammarMaintenanceOwn    GrammarMaintenanceClass = "own"
)

// GrammarOwnership records the priority tier and source custody for a grammar.
type GrammarOwnership struct {
	Tier             uint8
	MaintenanceClass GrammarMaintenanceClass
	UpstreamRepo     string
	UpstreamCommit   string
	UpstreamLicense  string
}

// grammarOwnershipManifest holds every Tier 1 grammar (see docs/grammar-
// ownership.md) plus a small number of Own grammars outside Tier 1, such as
// regex. Each Own entry must match the effective GrammarSource that
// grammars/registry_builtin_gen.go's Register call resolves for that
// grammar: TestGrammarOwnershipConsistency enforces the agreement. Register
// also upgrades the source of an Own entry: a GrammarSourceTS2GoBlob or
// GrammarSourceUnknown source becomes GrammarSourceGrammargenBlob
// (applyGrammarOwnership).
var grammarOwnershipManifest = map[string]GrammarOwnership{
	"bash":         {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"c":            {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"cobol":        {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/yutaro-sakamoto/tree-sitter-cobol", UpstreamCommit: "e99dbdc3d800d5fa2796476efd60af91f6b43d93", UpstreamLicense: "MIT"},
	"cpp":          {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"c_sharp":      {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"css":          {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"disassembly":  {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/ColinKennedy/tree-sitter-disassembly", UpstreamCommit: "0229c0211dba909c5d45129ac784a3f4d49c243a", UpstreamLicense: "GPL-3.0"},
	"dot":          {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/rydesun/tree-sitter-dot", UpstreamCommit: "80327abbba6f47530edeb0df9f11bd5d5c93c14d", UpstreamLicense: "MIT"},
	"earthfile":    {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/glehmann/tree-sitter-earthfile", UpstreamCommit: "5baef88717ad0156fd29a8b12d0d8245bb1096a8", UpstreamLicense: "MIT"},
	"elixir":       {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"fish":         {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/ram02z/tree-sitter-fish", UpstreamCommit: "fa2143f5d66a9eb6c007ba9173525ea7aaafe788", UpstreamLicense: "Unlicense"},
	"fsharp":       {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/ionide/tree-sitter-fsharp", UpstreamCommit: "b576ecf7ced09c0cd74a39618694512dcfc6c110", UpstreamLicense: "MIT"},
	"gn":           {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/tree-sitter-grammars/tree-sitter-gn", UpstreamCommit: "bc06955bc1e3c9ff8e9b2b2a55b38b94da923c05", UpstreamLicense: "MIT"},
	"go":           {Tier: 1, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/tree-sitter/tree-sitter-go", UpstreamCommit: "2346a3ab1bb3857b48b29d779a1ef9799a248cd7", UpstreamLicense: "MIT"},
	"graphql":      {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"hcl":          {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"heex":         {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/phoenixframework/tree-sitter-heex", UpstreamCommit: "b5a7cb5f74dc695a9ff5f04919f872ebc7a895e9", UpstreamLicense: "MIT"},
	"html":         {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"http":         {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/rest-nvim/tree-sitter-http", UpstreamCommit: "db8b4398de90b6d0b6c780aba96aaa2cd8e9202c", UpstreamLicense: "MIT"},
	"hurl":         {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/pfeiferj/tree-sitter-hurl", UpstreamCommit: "597efbd7ce9a814bb058f48eabd055b1d1e12145", UpstreamLicense: "Apache-2.0"},
	"java":         {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"javascript":   {Tier: 1, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/tree-sitter/tree-sitter-javascript", UpstreamCommit: "58404d8cf191d69f2674a8fd507bd5776f46cb11", UpstreamLicense: "MIT"},
	"jq":           {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/nverno/tree-sitter-jq", UpstreamCommit: "1e139eba1fd3a9c34a36f0f0f47ed8b73c9b4636", UpstreamLicense: "GPL-3.0"},
	"json":         {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"jsonnet":      {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/sourcegraph/tree-sitter-jsonnet", UpstreamCommit: "ddd075f1939aed8147b7aa67f042eda3fce22790", UpstreamLicense: "MIT"},
	"kotlin":       {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"liquid":       {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/hankthetank27/tree-sitter-liquid", UpstreamCommit: "fa11c7ba45038b61e03a8a00ad667fb5f3d72088", UpstreamLicense: "MIT"},
	"lua":          {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"markdown":     {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"nickel":       {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/nickel-lang/tree-sitter-nickel", UpstreamCommit: "b5b6cc3bc7b9ea19f78fed264190685419cd17a8", UpstreamLicense: "MIT"},
	"nix":          {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"php":          {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"properties":   {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/tree-sitter-grammars/tree-sitter-properties", UpstreamCommit: "6310671b24d4e04b803577b1c675d765cbd5773b", UpstreamLicense: "MIT"},
	"python":       {Tier: 1, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/tree-sitter/tree-sitter-python", UpstreamCommit: "26855eabccb19c6abf499fbc5b8dc7cc9ab8bc64", UpstreamLicense: "MIT"},
	"regex":        {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/tree-sitter/tree-sitter-regex", UpstreamCommit: "b2ac15e27fce703d2f37a79ccd94a5c0cbe9720b", UpstreamLicense: "MIT"},
	"requirements": {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/tree-sitter-grammars/tree-sitter-requirements", UpstreamCommit: "caeb2ba854dea55931f76034978de1fd79362939", UpstreamLicense: "MIT"},
	"robot":        {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/Hubro/tree-sitter-robot", UpstreamCommit: "278958ff2fc44732833f717ee864c9fe4dae6e11", UpstreamLicense: "ISC"},
	"rst":          {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/stsewd/tree-sitter-rst", UpstreamCommit: "4e562e1598b95b93db4f3f64fe40ddefbc677a15", UpstreamLicense: "MIT"},
	"ruby":         {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"rust":         {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"scala":        {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"sql":          {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"squirrel":     {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/amaanq/tree-sitter-squirrel", UpstreamCommit: "072c969749e66f000dba35a33c387650e203e96e", UpstreamLicense: "MIT"},
	"swift":        {Tier: 1, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/alex-pinkus/tree-sitter-swift", UpstreamCommit: "171fa3bc343233fe07f5e17205aaada33d778825", UpstreamLicense: "MIT"},
	"toml":         {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"tsx":          {Tier: 1, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/tree-sitter/tree-sitter-typescript", UpstreamCommit: "75b3874edb2dc714fb1fd77a32013d0f8699989f", UpstreamLicense: "MIT"},
	"typescript":   {Tier: 1, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/tree-sitter/tree-sitter-typescript", UpstreamCommit: "75b3874edb2dc714fb1fd77a32013d0f8699989f", UpstreamLicense: "MIT"},
	"uxntal":       {Tier: 2, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/amaanq/tree-sitter-uxntal", UpstreamCommit: "ad9b638b914095320de85d59c49ab271603af048", UpstreamLicense: "MIT"},
	"xml":          {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
	"yaml":         {Tier: 1, MaintenanceClass: GrammarMaintenanceOwn, UpstreamRepo: "https://github.com/tree-sitter-grammars/tree-sitter-yaml", UpstreamCommit: "a1c4812a73ec5e089de8e441fdea3a921e8d5079", UpstreamLicense: "MIT"},
	"zig":          {Tier: 1, MaintenanceClass: GrammarMaintenanceMirror},
}

// GrammarOwnershipFor returns the declared ownership of a built-in grammar.
func GrammarOwnershipFor(name string) (GrammarOwnership, bool) {
	ownership, ok := grammarOwnershipManifest[strings.ToLower(strings.TrimSpace(name))]
	return ownership, ok
}

func applyGrammarOwnership(entry *LangEntry) {
	if entry == nil {
		return
	}
	ownership, ok := GrammarOwnershipFor(entry.Name)
	if !ok || ownership.MaintenanceClass != GrammarMaintenanceOwn {
		return
	}
	if entry.GrammarSource == GrammarSourceUnknown || entry.GrammarSource == GrammarSourceTS2GoBlob {
		entry.GrammarSource = GrammarSourceGrammargenBlob
	}
}
