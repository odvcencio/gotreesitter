// Package grammars provides built-in and extension tree-sitter grammars with
// lazy loading. Most built-in grammars are currently shipped as compressed
// ts2go blobs, while extension grammars can come from grammargen-generated
// loaders. Use AllLanguages to enumerate available grammars, DetectLanguage to
// match by file extension or shebang, or call individual language functions
// (e.g. GoLanguage()) for direct access.
package grammars

import (
	"path"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/internal/standaloneregistry"
)

// GrammarSource describes where a LangEntry's language loader comes from.
type GrammarSource string

const (
	GrammarSourceUnknown GrammarSource = "unknown"
	// GrammarSourceTS2GoBlob marks an embedded .bin blob compiled by the
	// ts2go pipeline from upstream C parser tables.
	GrammarSourceTS2GoBlob GrammarSource = "ts2go_blob"
	// GrammarSourceGrammargen marks a language generated at runtime by
	// grammargen (extension grammars registered via RegisterExtension);
	// these have no embedded blob.
	GrammarSourceGrammargen GrammarSource = "grammargen"
	// GrammarSourceGrammargenBlob marks an embedded .bin blob compiled by
	// grammargen (cmd/grammargen -lr-split -bin ...), e.g. go.bin.
	GrammarSourceGrammargenBlob GrammarSource = "grammargen_blob"
)

// LangEntry holds a registered language with its grammar, extensions, and highlight query.
//
// A LangEntry returned by DetectLanguage, DetectLanguageByName or
// DetectLanguageByShebang is the shared stored entry and is read-only:
// do not change its fields. To change a language, copy the entry,
// change the copy and call Register with it. When changing
// Extensions or Shebangs, replace the slice with a new slice; do
// not write its elements, because a value copy shares them with the
// stored entry. An entry obtained before a later Register of the
// same name keeps the old registration.
type LangEntry struct {
	Name               string
	Extensions         []string                      // e.g. [".go", ".mod"]
	Shebangs           []string                      // e.g. ["#!/usr/bin/env python"]
	Language           func() *gotreesitter.Language // lazy loader
	GrammarSource      GrammarSource                 // e.g. ts2go blob or grammargen
	HighlightQuery     string
	InheritHighlights  string                                                                 // language name to inherit highlight queries from (e.g. "javascript" for TypeScript)
	TagsQuery          string                                                                 // tree-sitter tags.scm query for symbol extraction
	TokenSourceFactory func(src []byte, lang *gotreesitter.Language) gotreesitter.TokenSource // nil = use DFA
	Quality            ParseQuality                                                           // populated by AuditParseSupport

	// rawHighlightQuery preserves the entry's pre-composition highlight query
	// so re-running inheritance resolution (any Register call resets it) stays
	// idempotent instead of prepending parent queries a second time.
	rawHighlightQuery      string
	resolvedHighlightQuery string
	highlightRawCaptured   bool

	// gen is the registration generation stamped by Register from the
	// package counter registryGeneration (under registryMu): every
	// Register call gets a fresh non-zero value, and every entry the
	// registry hands out carries it: AllLanguages hands out value
	// copies, while DetectLanguage, DetectLanguageByName and
	// DetectLanguageByShebang hand out the shared stored entry. An
	// entry that was never registered has gen 0. The name-keyed caches
	// in tags_query_infer.go and outline_owner.go key validity on gen
	// instead of retaining a *Language, so a cached value cannot keep a
	// grammar alive after the loader evicts it, and an entry obtained
	// before a re-registration (or a value copy of it) carries the old
	// gen, so it is never served the new result: a hit
	// requires the cached gen to equal the entry's. A store checks that
	// the gen is current when it stores, but a registration between that
	// check and the store can leave an older generation's value in the
	// cache; such a value is never returned for the current registration,
	// and the next lookup through the current registration replaces it.
	gen uint64
}

// registry holds the stored entries. Each published entry is
// read-only: updates (Register, highlight inheritance resolution and
// the token-source factory fill in ensureReady) store a copy's
// pointer instead of writing through a pointer a reader may hold, so
// an entry obtained earlier keeps the registration it came from.
var registry []*LangEntry
var highlightInheritanceResolved bool

// registryGeneration stamps LangEntry.gen on each Register call. Guarded
// by registryMu; only ever incremented (wrapping past 0 is skipped in
// Register so a stamped gen is never 0).
var registryGeneration uint64

// registryMu guards registry, registryGeneration,
// highlightInheritanceResolved, extIndex, and
// extensionAliases. Writers hold Lock(); readers hold RLock(). Never acquire
// registryMu while calling ensureBuiltinLanguagesRegistered — Register itself
// acquires the write lock, which would cause a deadlock.
var registryMu sync.RWMutex

// extIndex caches a suffix→LangEntry map for O(1) extension lookups in DetectLanguage.
// nameIndex caches name→LangEntry alongside extIndex and is only consulted when extIndex != nil.
// Invalidated (set to nil) whenever Register is called.
var extIndex map[string]*LangEntry
var nameIndex map[string]*LangEntry

// builtinIndex maps name→registry index strictly during registerBuiltinLanguages().
// Guarded by registryMu and cleared to nil before builtinRegistryBusy becomes false.
var builtinIndex map[string]int

var (
	builtinRegistryOnce sync.Once
	builtinRegistryBusy atomic.Bool
)

func ensureBuiltinLanguagesRegistered() {
	builtinRegistryOnce.Do(func() {
		builtinRegistryBusy.Store(true)
		registryMu.Lock()
		if len(registry) == 0 {
			registry = make([]*LangEntry, 0, 256)
		}
		builtinIndex = make(map[string]int, 256)
		for i := range registry {
			builtinIndex[registry[i].Name] = i
		}
		registryMu.Unlock()
		defer func() {
			registryMu.Lock()
			builtinIndex = nil
			registryMu.Unlock()
			builtinRegistryBusy.Store(false)
		}()
		registerBuiltinLanguages()
	})
}

// ensureReady guarantees that builtin languages are registered and the lazy
// metadata (highlight inheritance, extIndex) are up to date. Callers MUST NOT
// hold registryMu when calling this — ensureBuiltinLanguagesRegistered calls
// Register, which acquires the write lock.
func ensureReady() {
	ensureBuiltinLanguagesRegistered()
	syncStandaloneExtensions()

	registryMu.RLock()
	ready := highlightInheritanceResolved && extIndex != nil
	registryMu.RUnlock()

	if ready {
		return
	}

	// Slow path: acquire write lock and (re-)check before doing the work.
	registryMu.Lock()
	defer registryMu.Unlock()
	if !highlightInheritanceResolved {
		resolveHighlightInheritance()
	}
	if extIndex == nil {
		for i := range registry {
			if registry[i].TokenSourceFactory == nil {
				if f := defaultTokenSourceFactory(registry[i].Name); f != nil {
					copied := *registry[i]
					copied.TokenSourceFactory = f
					registry[i] = &copied
				}
			}
		}
		buildExtIndex()
	}
}

var (
	standaloneExtensionSyncMu     sync.Mutex
	standaloneExtensionGeneration atomic.Uint64
)

func syncStandaloneExtensions() {
	if standaloneregistry.Generation() == standaloneExtensionGeneration.Load() {
		return
	}
	standaloneExtensionSyncMu.Lock()
	defer standaloneExtensionSyncMu.Unlock()
	entries, generation := standaloneregistry.Snapshot()
	if generation == standaloneExtensionGeneration.Load() {
		return
	}
	for _, entry := range entries {
		RegisterExtension(ExtensionEntry{
			Name: entry.Name, Extensions: entry.Extensions, Aliases: entry.Aliases,
			GenerateLanguage: entry.GenerateLanguage, GrammarSource: GrammarSource(entry.GrammarSource),
			HighlightQuery: entry.HighlightQuery, InheritHighlights: entry.InheritHighlights, TagsQuery: entry.TagsQuery,
		})
	}
	standaloneExtensionGeneration.Store(generation)
}

// Register adds a language to the registry. If an entry with the same name
// already exists, it is replaced so that grammar updates take effect.
// The passed entry is copied, including its Extensions and Shebangs
// slices, before it is stored; entries obtained earlier keep the old
// registration.
func Register(entry LangEntry) {
	registerEntry(entry, nil, false)
}

// registerEntry publishes a language and, for extension registrations, its
// replacement alias set together under registryMu.
func registerEntry(entry LangEntry, aliases []string, replaceAliases bool) {
	if !builtinRegistryBusy.Load() {
		ensureBuiltinLanguagesRegistered()
	}
	if !languageEnabled(entry.Name) {
		return
	}
	if entry.GrammarSource == "" {
		entry.GrammarSource = GrammarSourceUnknown
	}
	applyGrammarOwnership(&entry)
	applyHighlightQueryFile(&entry)
	if entry.TokenSourceFactory == nil {
		entry.TokenSourceFactory = defaultTokenSourceFactory(entry.Name)
	}
	if entry.Language == nil {
		// Registered entries must always carry a callable loader so callers
		// (AuditParseSupport, ParseFilePooled, fence resolution) never panic
		// on a nil func. A loader returning nil marks the language
		// unavailable, mirroring a GenerateLanguage failure. Callers that
		// must report the absent-loader case test the loader's result for
		// nil instead of a sticky flag: an entry retrieved from the
		// registry, given a real loader, and re-registered must work.
		entry.Language = func() *gotreesitter.Language { return nil }
	}
	// Publish a copy whose slices no caller can reach: the stored
	// Extensions and Shebangs are never written after publication.
	entry.Extensions = append([]string(nil), entry.Extensions...)
	entry.Shebangs = append([]string(nil), entry.Shebangs...)

	registryMu.Lock()
	defer registryMu.Unlock()
	registryGeneration++
	if registryGeneration == 0 {
		registryGeneration++
	}
	entry.gen = registryGeneration
	if replaceAliases {
		replaceExtensionAliasesLocked(entry.Name, aliases)
	}
	if builtinIndex != nil {
		if i, ok := builtinIndex[entry.Name]; ok {
			outlineOwnerRuleCache.Delete(strings.TrimSpace(entry.Name))
			inferredTagsQueryCache.Delete(strings.TrimSpace(entry.Name))
			if entry.highlightRawCaptured && entry.HighlightQuery == registry[i].resolvedHighlightQuery {
				entry.rawHighlightQuery = registry[i].rawHighlightQuery
			} else {
				entry.rawHighlightQuery = entry.HighlightQuery
				entry.highlightRawCaptured = true
			}
			entry.resolvedHighlightQuery = ""
			stored := entry
			registry[i] = &stored
			highlightInheritanceResolved = false
			extIndex = nil
			return
		}
		entry.rawHighlightQuery = entry.HighlightQuery
		entry.resolvedHighlightQuery = entry.HighlightQuery
		entry.highlightRawCaptured = true
		stored := entry
		builtinIndex[entry.Name] = len(registry)
		registry = append(registry, &stored)
		highlightInheritanceResolved = false
		extIndex = nil
		return
	}
	// A replacement entry takes effect immediately (see Register's
	// contract), so drop any cached outline-owner rules and any cached
	// inferred tags query for this name: they were gated against the
	// previous registration's grammar, if any. Register previously
	// invalidated only extIndex and highlight inheritance, leaving
	// outlineOwnerRuleCache and inferredTagsQueryCache untouched.
	outlineOwnerRuleCache.Delete(strings.TrimSpace(entry.Name))
	inferredTagsQueryCache.Delete(strings.TrimSpace(entry.Name))
	for i := range registry {
		if registry[i].Name == entry.Name {
			// A value copy of a returned entry (an AllLanguages
			// element, or a dereferenced DetectLanguageByName
			// result) retains the private raw-query metadata.
			// Preserve that metadata when callers re-register an
			// otherwise unchanged composed query, but recapture a
			// deliberately replaced public query as the new raw
			// child query.
			if entry.highlightRawCaptured && entry.HighlightQuery == registry[i].resolvedHighlightQuery {
				entry.rawHighlightQuery = registry[i].rawHighlightQuery
			} else {
				entry.rawHighlightQuery = entry.HighlightQuery
				entry.highlightRawCaptured = true
			}
			entry.resolvedHighlightQuery = ""
			stored := entry
			registry[i] = &stored
			highlightInheritanceResolved = false
			extIndex = nil
			return
		}
	}
	entry.rawHighlightQuery = entry.HighlightQuery
	entry.resolvedHighlightQuery = entry.HighlightQuery
	entry.highlightRawCaptured = true
	stored := entry
	registry = append(registry, &stored)
	highlightInheritanceResolved = false
	extIndex = nil
}

func replaceExtensionAliasesLocked(name string, aliases []string) {
	for alias, owner := range extensionAliases {
		if owner == name {
			delete(extensionAliases, alias)
		}
	}
	nameKey := normalizeLinguistKey(name)
	for _, alias := range aliases {
		if key := normalizeLinguistKey(alias); key != "" && key != nameKey {
			extensionAliases[key] = name
		}
	}
}

// RegisterExtension registers a grammar extension with the language registry.
// This enables file detection, fence highlighting, tags, and LSP support. The
// callback runs lazily on first access. Its result and error are cached.
// GrammarSource defaults to GrammarSourceGrammargen.
//
// Usage from an extension package:
//
//	func init() {
//	    grammars.RegisterExtension(grammars.ExtensionEntry{
//	        Name:           "danmuji",
//	        Extensions:     []string{".dmj"},
//	        Aliases:        []string{"dmj"},
//	        GenerateLanguage: func() (*gotreesitter.Language, error) {
//	            return grammargen.GenerateLanguage(danmuji.Grammar())
//	        },
//	        HighlightQuery: danmuji.HighlightQueries(),
//	    })
//	}
type ExtensionEntry struct {
	Name              string
	Extensions        []string // file extensions: [".dmj", ".dingo", ".fw"]
	Aliases           []string // markdown fence aliases: ["dmj", "danmuji"]
	GenerateLanguage  func() (*gotreesitter.Language, error)
	GrammarSource     GrammarSource // empty defaults to GrammarSourceGrammargen
	HighlightQuery    string
	InheritHighlights string // parent language for highlight query composition (e.g. "go")
	TagsQuery         string // tree-sitter tags query for symbol extraction
}

// RegisterExtension registers a grammar extension for file detection and
// markdown code fence highlighting. Re-registering an extension replaces
// only its currently owned aliases. Aliases claimed later by another grammar
// remain with that newer owner. Aliases are normalized case-insensitively.
func RegisterExtension(ext ExtensionEntry) {
	grammarSource := ext.GrammarSource
	if grammarSource == "" {
		grammarSource = GrammarSourceGrammargen
	}
	var (
		generateOnce sync.Once
		cached       *gotreesitter.Language
		cachedErr    error
	)
	loader := func() *gotreesitter.Language {
		generateOnce.Do(func() {
			if ext.GenerateLanguage == nil {
				return
			}
			cached, cachedErr = ext.GenerateLanguage()
		})
		if cachedErr != nil {
			return nil
		}
		return cached
	}

	registerEntry(LangEntry{
		Name:              ext.Name,
		Extensions:        ext.Extensions,
		Language:          loader,
		GrammarSource:     grammarSource,
		HighlightQuery:    ext.HighlightQuery,
		InheritHighlights: ext.InheritHighlights,
		TagsQuery:         ext.TagsQuery,
	}, ext.Aliases, true)
}

// extensionAliases maps markdown fence aliases to canonical names.
// Protected by registryMu.
var extensionAliases = map[string]string{}

// defaultHighlightInherits records the upstream tree-sitter highlight
// inheritance convention for grammars whose queries carry no "; inherits:"
// directive: their bundled highlights.scm contains only language-specific
// additions and expects the parent's query ahead of it. A directive on the
// first line of a query, or an entry's explicit InheritHighlights, takes
// priority (see highlightParents).
var defaultHighlightInherits = map[string]string{
	"cpp":        "c",
	"tsx":        "typescript",
	"typescript": "javascript",
}

// highlightInheritDropNodes lists, per child language, node types that the
// child's locked grammar lacks but the parent's query uses. Composition drops
// the parent content that names them (see dropQueryPatterns). The locked CUDA
// grammar lacks the C++20 module syntax: the module_name node, which stops the
// C++ "(module_name ...)" pattern from compiling, and the "import", "export"
// and "module" tokens, which the C reference compiler rejects.
var highlightInheritDropNodes = map[string][]string{
	"cuda": {"module_name", `"import"`, `"export"`, `"module"`},
}

// resolveHighlightInheritance composes highlight queries for languages that
// inherit from a parent, walking multi-level chains (tsx -> typescript ->
// javascript) regardless of registration order and guarding against cycles.
// Parents come from highlightParents. A parent with no registry entry (for
// example nvim's html_tags) is skipped. MUST be called with registryMu
// .Lock() held. Callers are responsible for ensuring builtins are registered
// first.
func resolveHighlightInheritance() {
	if highlightInheritanceResolved {
		return
	}
	highlightInheritanceResolved = true

	var dirty []int
	for i := range registry {
		stored := registry[i]
		raw := stored.rawHighlightQuery
		if !stored.highlightRawCaptured {
			raw = stored.HighlightQuery
		}
		if !stored.highlightRawCaptured || stored.HighlightQuery != raw ||
			stored.resolvedHighlightQuery != raw ||
			len(highlightParents(stored.Name, stored.InheritHighlights, raw)) > 0 {
			dirty = append(dirty, i)
		}
	}
	if len(dirty) == 0 {
		return
	}

	index := make(map[string]int, len(registry))
	for i := range registry {
		index[registry[i].Name] = i
	}
	// The raw-query capture below is folded into the replacement
	// copies stored at the end, so no stored entry is written.
	const (
		resolveVisiting uint8 = iota + 1
		resolveDone
	)
	state := make(map[string]uint8, len(dirty)*2)
	composed := make(map[string]string, len(dirty)*2)
	cyclic := make(map[string]bool)

	var resolve func(name string) (string, bool)
	resolve = func(name string) (string, bool) {
		switch state[name] {
		case resolveVisiting:
			return "", true
		case resolveDone:
			return composed[name], cyclic[name]
		}
		i, ok := index[name]
		if !ok {
			return "", false
		}
		state[name] = resolveVisiting
		stored := registry[i]
		query := stored.rawHighlightQuery
		if !stored.highlightRawCaptured {
			query = stored.HighlightQuery
		}
		var layers []string
		for _, parent := range highlightParents(name, registry[i].InheritHighlights, query) {
			parentQuery, parentCyclic := resolve(parent)
			if parentCyclic {
				// Fail closed for the entire invalid inheritance chain. Every
				// affected language keeps exactly its own raw query.
				cyclic[name] = true
				layers = nil
				break
			}
			parentQuery = dropQueryPatterns(parentQuery, highlightInheritDropNodes[name])
			if strings.TrimSpace(parentQuery) != "" {
				layers = append(layers, parentQuery)
			}
		}
		if len(layers) > 0 {
			// Parents go first so child overrides win (last match wins in tree-sitter).
			if strings.TrimSpace(query) != "" {
				layers = append(layers, query)
			}
			query = strings.Join(layers, "\n")
		}
		composed[name] = query
		state[name] = resolveDone
		return query, cyclic[name]
	}

	for _, i := range dirty {
		stored := registry[i]
		composedQuery, _ := resolve(stored.Name)
		if stored.highlightRawCaptured && stored.HighlightQuery == composedQuery &&
			stored.resolvedHighlightQuery == composedQuery {
			continue
		}
		rawQuery := stored.rawHighlightQuery
		if !stored.highlightRawCaptured {
			rawQuery = stored.HighlightQuery
		}
		copied := *stored
		copied.rawHighlightQuery = rawQuery
		copied.highlightRawCaptured = true
		copied.HighlightQuery = composedQuery
		copied.resolvedHighlightQuery = composedQuery
		registry[i] = &copied
		if extIndex != nil {
			extIndex = nil
		}
	}
}

// buildExtIndex builds a suffix→LangEntry map and name→LangEntry map from the current registry.
// MUST be called with registryMu.Lock() held.
func buildExtIndex() {
	idx := make(map[string]*LangEntry, len(registry)*2)
	names := make(map[string]*LangEntry, len(registry))
	for i := range registry {
		entry := registry[i]
		if _, exists := names[entry.Name]; !exists {
			names[entry.Name] = entry
		}
		for _, ext := range entry.Extensions {
			// First registration wins; mirrors the O(n²) loop behaviour.
			if _, exists := idx[ext]; !exists {
				idx[ext] = entry
			}
		}
	}
	extIndex = idx
	nameIndex = names
}

// DetectLanguage returns the LangEntry for a filename, or nil if unknown.
// The returned entry is the shared stored entry and is read-only: to
// change a language, copy the entry, change the copy and call Register.
// When changing Extensions or Shebangs, replace the slice with a new
// slice; do not write its elements, because a value copy shares them
// with the stored entry. An entry obtained before a later Register of
// the same name keeps the old registration.
// Checks in order: exact filename match (linguist), registry extensions,
// then linguist extended extensions. Exact filenames take priority over
// suffix matching so that e.g. ".tmux.conf" resolves to bash rather than
// matching the generic ".conf" extension.
func DetectLanguage(filename string) *LangEntry {
	ensureReady()
	registryMu.RLock()
	defer registryMu.RUnlock()
	return detectLanguageLocked(filename)
}

// lookupExtLocked resolves a dot-suffix to a registry entry. It uses extIndex
// when present. A concurrent Register can reset extIndex to nil between
// ensureReady and the read lock in DetectLanguage, so it falls back to a scan
// in registry order with first registration winning, exactly like
// buildExtIndex. MUST be called with registryMu held (read or write).
func lookupExtLocked(suffix string) *LangEntry {
	if extIndex != nil {
		return extIndex[suffix]
	}
	for i := range registry {
		for _, ext := range registry[i].Extensions {
			if ext == suffix {
				return registry[i]
			}
		}
	}
	return nil
}

// detectLanguageLocked is the body of DetectLanguage.
// MUST be called with registryMu held (read or write).
func detectLanguageLocked(filename string) *LangEntry {
	// 1. Exact filename match (e.g., "Makefile", "Dockerfile", ".bashrc",
	//    "nginx.conf"). Most specific, so checked first.
	base := path.Base(filename)
	if grammarName, ok := linguistFilenames[base]; ok {
		return lookupByName(grammarName)
	}

	// 2. Match by registry extensions — O(1) map lookup.
	// Collect up to 4 dot-suffixes from longest to shortest using a stack
	// array to avoid heap allocation (e.g. ".blade.php" before ".php").
	var suffixes [4]string
	nsuf := 0
	for i := len(base) - 1; i > 0 && nsuf < len(suffixes); i-- {
		if base[i] == '.' {
			suffixes[nsuf] = base[i:]
			nsuf++
		}
	}
	// suffixes[0] is shortest; check longest (highest index) first.
	for i := nsuf - 1; i >= 0; i-- {
		if entry := lookupExtLocked(suffixes[i]); entry != nil {
			return entry
		}
	}

	// 3. Linguist extended extensions (e.g., ".mk" for make, ".rake" for ruby).
	// Check the collected suffixes longest-first so multi-dot entries
	// (e.g. ".blade.php", ".app.src", ".erb.deface") are reachable, not
	// just the final component.
	if nsuf > 0 {
		for i := nsuf - 1; i >= 0; i-- {
			if grammarName, ok := linguistExtensions[strings.ToLower(suffixes[i])]; ok {
				return lookupByName(grammarName)
			}
		}
	} else if ext := strings.ToLower(path.Ext(filename)); ext != "" {
		if grammarName, ok := linguistExtensions[ext]; ok {
			return lookupByName(grammarName)
		}
	}

	return nil
}

// DetectLanguageByShebang checks the first line of content for shebang matches.
// Handles both "#!/usr/bin/env python3" and "#!/usr/bin/python3" forms.
// The returned entry is the shared stored entry and is read-only: to
// change a language, copy the entry, change the copy and call Register.
// When changing Extensions or Shebangs, replace the slice with a new
// slice; do not write its elements, because a value copy shares them
// with the stored entry. An entry obtained before a later Register of
// the same name keeps the old registration.
func DetectLanguageByShebang(firstLine string) *LangEntry {
	ensureReady()
	registryMu.RLock()
	defer registryMu.RUnlock()

	// 1. Registry shebangs (boundary-checked prefix match).
	for i := range registry {
		for _, shebang := range registry[i].Shebangs {
			if shebangPrefixMatches(firstLine, shebang) {
				return registry[i]
			}
		}
	}

	// 2. Extract interpreter from shebang and look up in linguist map.
	interp := extractInterpreter(firstLine)
	if interp != "" {
		if grammarName, ok := linguistInterpreters[interp]; ok {
			return lookupByName(grammarName)
		}
	}

	return nil
}

// shebangPrefixMatches reports whether firstLine matches the registry
// shebang at a token boundary: a plain prefix match that either consumes
// the whole line, ends with a space, tab or slash in the shebang itself,
// or is followed by whitespace in firstLine. This prevents
// "#!/usr/bin/env python" from prefix-matching "#!/usr/bin/env python3"
// when a more specific entry or interpreter exists.
func shebangPrefixMatches(firstLine, shebang string) bool {
	if shebang == "" || !strings.HasPrefix(firstLine, shebang) {
		return false
	}
	if len(firstLine) == len(shebang) {
		return true
	}
	switch shebang[len(shebang)-1] {
	case ' ', '\t', '/':
		return true
	}
	switch firstLine[len(shebang)] {
	case ' ', '\t', '\r', '\n':
		return true
	}
	return false
}

// extractInterpreter parses a shebang line and returns the interpreter name.
// Handles "#!/usr/bin/env python3" → "python3" and "#!/usr/bin/python3" → "python3".
func extractInterpreter(line string) string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "#!") {
		return ""
	}
	line = line[2:]
	line = strings.TrimSpace(line)

	// Split into path and args.
	parts := strings.Fields(line)
	if len(parts) == 0 {
		return ""
	}

	// Get the binary name from the path.
	binary := path.Base(parts[0])

	// If it's "env", the interpreter is the next non-flag, non-VAR=val argument.
	if binary == "env" {
		for i := 1; i < len(parts); i++ {
			arg := parts[i]
			if strings.HasPrefix(arg, "-") {
				// Skip flags like -S; a flag that takes a separate
				// value (-u, --unset, -C, --chdir) also skips its value.
				if name, _, hasEq := strings.Cut(arg, "="); !hasEq {
					switch name {
					case "-u", "--unset", "-C", "--chdir":
						i++
					}
				}
				continue
			}
			if strings.Contains(arg, "=") {
				continue // skip VAR=value env assignments
			}
			return strings.ToLower(arg)
		}
		return ""
	}

	return strings.ToLower(binary)
}

// AllLanguages returns all registered languages. This is a metadata-only
// operation — it does NOT load grammar parse tables or decompress blobs.
// Returned entries are value copies of the stored entries (whose
// Extensions and Shebangs slices are never written after registration);
// to change a language, change a copy and call Register. When
// changing Extensions or Shebangs, replace the slice with a new
// slice; do not write its elements, because a value copy shares
// them with the stored entry.
// Languages that lack an explicit TagsQuery will have an empty TagsQuery
// field; call [ResolveTagsQuery] when you actually need the inferred query.
func AllLanguages() []LangEntry {
	ensureReady()
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]LangEntry, len(registry))
	for i := range registry {
		out[i] = *registry[i]
	}
	return out
}

// ResolveTagsQuery returns the tags query for a LangEntry, computing an
// inferred query from grammar symbols on first call if the entry lacks an
// explicit TagsQuery. The inferred result is cached by language name
// together with the entry's registration generation (LangEntry.gen). A
// store checks that the generation is current when it stores
// (generationIsCurrent): a hit requires a non-zero gen matching the
// cached gen, so it makes no loader call. An entry that never went
// through Register (gen 0) is therefore neither served from nor
// stored in the cache and is recomputed on each call, and a stale
// copy taken before a re-registration is not served the new
// result: it hits only a value for its own generation, or
// recomputes against its own loader. A registration that happens
// between that check and the store can leave a value from the older generation
// in the cache; such a value is never returned for the current registration
// (a hit needs the cached generation to equal the caller's), and
// the next lookup through the current registration replaces it.
// A missing language is not cached either. This may trigger grammar loading
// for languages without an explicit TagsQuery.
func ResolveTagsQuery(entry LangEntry) string {
	if q := strings.TrimSpace(entry.TagsQuery); q != "" {
		return entry.TagsQuery
	}
	return inferredTagsQuery(entry)
}

// lookupByName returns the shared stored LangEntry with the given
// grammar name, or nil. The stored entry is read-only; to change it,
// copy it, change the copy and call Register.
// MUST be called with registryMu.RLock() or Lock() held.
func lookupByName(name string) *LangEntry {
	if extIndex != nil && nameIndex != nil {
		return nameIndex[name]
	}
	for i := range registry {
		if registry[i].Name == name {
			return registry[i]
		}
	}
	return nil
}

// lookupByNormalizedName resolves a pre-normalized key against registered
// grammar names, preferring an exact match before falling back to
// normalizeLinguistKey equality so mixed-case RegisterExtension names remain
// discoverable through DetectLanguageByName.
// MUST be called with registryMu.RLock() or Lock() held.
func lookupByNormalizedName(key string) *LangEntry {
	if entry := lookupByName(key); entry != nil {
		return entry
	}
	for i := range registry {
		if normalizeLinguistKey(registry[i].Name) == key {
			return registry[i]
		}
	}
	return nil
}

// currentRegisteredGen returns the generation currently registered for
// name, or 0 if no entry with that name is registered.
func currentRegisteredGen(name string) uint64 {
	registryMu.RLock()
	defer registryMu.RUnlock()
	for i := range registry {
		if strings.TrimSpace(registry[i].Name) == name {
			return registry[i].gen
		}
	}
	return 0
}

// generationIsCurrent reports whether gen is the generation currently
// registered for name. It is the store-side validity check for the
// gen-keyed tags-query and outline-owner caches: a store checks that
// the generation is current when it stores. A stale copy of a
// re-registered entry carries the old gen, so the check fails for it,
// and an entry that was never registered (gen 0) is computed but
// never cached. A registration between that check and the store can
// still leave an older generation's value in the cache, but a hit
// requires the cached generation to equal the entry's, so such a
// value is never returned for the current registration, and
// the next lookup through the current registration replaces it.
func generationIsCurrent(gen uint64, name string) bool {
	return gen != 0 && gen == currentRegisteredGen(name)
}

// normalizeLinguistKey lowercases and trims input, preserving special
// characters (+, #, etc.) so "C++" and "F#" map correctly.
func normalizeLinguistKey(name string) string {
	return strings.TrimSpace(strings.ToLower(name))
}

// DetectLanguageByName returns the LangEntry for any linguist canonical name,
// alias, or gotreesitter grammar name. Returns nil if unknown.
//
// Accepts: "C++", "cpp", "Go", "golang", "Shell", "bash", "F#", "fsharp", etc.
// The name is trimmed and lowercased, then looked up in this order, and the
// first match wins:
//  1. a registered grammar name;
//  2. a linguist name or alias, which maps to a grammar name;
//  3. an extension alias (e.g., "dmj" for danmuji).
//
// A direct grammar name therefore takes priority over a linguist alias, so
// "eex" resolves to the eex grammar, not to heex via an alias.
//
// The returned entry is the shared stored entry and is read-only: to
// change a language, copy the entry, change the copy and call Register.
// When changing Extensions or Shebangs, replace the slice with a new
// slice; do not write its elements, because a value copy shares them
// with the stored entry. An entry obtained before a later Register of
// the same name keeps the old registration.
func DetectLanguageByName(name string) *LangEntry {
	ensureReady()
	key := normalizeLinguistKey(name)

	registryMu.RLock()
	defer registryMu.RUnlock()

	// Direct grammar name takes priority over alias mapping.
	if entry := lookupByNormalizedName(key); entry != nil {
		return entry
	}
	if grammarName, ok := linguistToGrammar[key]; ok {
		return lookupByName(grammarName)
	}
	// Check extension aliases (e.g., "dmj" → "danmuji", "fw" → "ferrous-wheel")
	if canonical, ok := extensionAliases[key]; ok {
		return lookupByName(canonical)
	}
	return nil
}

// DisplayName returns the linguist canonical display name for a language
// (e.g., "C++" for cpp, "JavaScript" for javascript). Falls back to
// title-casing the grammar name if no linguist match exists.
func DisplayName(entry *LangEntry) string {
	if entry == nil {
		return ""
	}
	if dn, ok := grammarDisplayNames[entry.Name]; ok {
		return dn
	}
	// Fallback: title-case with underscores as spaces.
	words := strings.Split(entry.Name, "_")
	for i, w := range words {
		if len(w) > 0 {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}
