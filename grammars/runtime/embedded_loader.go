package grammarruntime

import (
	"container/list"
	"crypto/sha256"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter"
)

var runtimeSupportRegistryMu sync.RWMutex

// externalScannerRegistry maps language names (e.g. "javascript") to their
// hand-written external scanners. Populated on request by Register<Name>Support
// (or by RegisterBuiltinScanners when importing the aggregate grammars package).
var externalScannerRegistry = map[string]gotreesitter.ExternalScanner{}

// RegisterExternalScanner registers an external scanner for a language name.
func RegisterExternalScanner(name string, s gotreesitter.ExternalScanner) {
	runtimeSupportRegistryMu.Lock()
	externalScannerRegistry[name] = s
	runtimeSupportRegistryMu.Unlock()
}

type embeddedLanguageCacheEntry struct {
	blobName   string
	blobSHA256 [32]byte
	lruNode    *list.Element
	lastAccess time.Time
	once       sync.Once
	lang       *gotreesitter.Language
	err        error
}

var (
	embeddedLanguageCacheMu sync.Mutex
	embeddedLanguageCache   = map[string]*embeddedLanguageCacheEntry{}
	embeddedLanguageLRU     list.List
	embeddedLanguageLimit   = -1 // -1 = unlimited

	embeddedLanguageIdleTTL   time.Duration
	embeddedLanguageIdleSweep = 30 * time.Second
)

// embeddedLanguageEvictionActive is a lock-free mirror of "is any eviction
// configured" (cache limit set OR idle TTL set). The default is no eviction, in
// which case recordEmbeddedLanguageUse's LRU/lastAccess bookkeeping is dead work
// — and that bookkeeping runs on EVERY loadEmbeddedLanguage, which hot external
// scanners (d, html, scss, sql, yaml) trigger per external token. Reading this
// flag instead of locking lets the common path skip the lock + time.Now(). Set
// only from the config setters under embeddedLanguageCacheMu.
var embeddedLanguageEvictionActive atomic.Bool

// recomputeEmbeddedLanguageEvictionActiveLocked refreshes the lock-free flag and
// rebuilds the LRU when transitioning into an eviction-active state, because
// entries loaded while eviction was inactive carry no LRU node (the fast path
// skipped their bookkeeping) and would otherwise be unevictable.
func recomputeEmbeddedLanguageEvictionActiveLocked() {
	active := embeddedLanguageLimit >= 0 || embeddedLanguageIdleTTL > 0
	if active && !embeddedLanguageEvictionActive.Load() {
		for _, entry := range embeddedLanguageCache {
			if entry != nil && entry.lruNode == nil {
				entry.lruNode = embeddedLanguageLRU.PushFront(entry)
			}
		}
	}
	embeddedLanguageEvictionActive.Store(active)
}

func init() {
	if raw := os.Getenv("GOTREESITTER_GRAMMAR_CACHE_LIMIT"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err == nil {
			SetEmbeddedLanguageCacheLimit(limit)
		}
	}
	if raw := os.Getenv("GOTREESITTER_GRAMMAR_IDLE_SWEEP"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil {
			SetEmbeddedLanguageIdleSweepInterval(d)
		}
	}
	if raw := os.Getenv("GOTREESITTER_GRAMMAR_IDLE_TTL"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil {
			SetEmbeddedLanguageIdleTTL(d)
		}
	}
}

func loadEmbeddedLanguage(blobName string) *gotreesitter.Language {
	name := strings.TrimSuffix(blobName, ".bin")
	if name != "" && name != blobName {
		if lang := loadPreferredLanguageOverride(name); lang != nil {
			return lang
		}
	}
	return loadEmbeddedLanguageBase(blobName)
}

// LoadLanguage deserializes a raw grammar blob and attaches the external
// scanner registered for name. Use this instead of gotreesitter.LoadLanguage
// when loading blobs that came from BlobByName, grammar_subset, or a remote
// WASM bundle and the caller knows the language name.
func LoadLanguage(name string, data []byte) (*gotreesitter.Language, error) {
	// Decode through the same post-decode repairs as the embedded cache
	// (decodeLanguageBlobData): table compaction, the no-lookahead
	// lex-mode repair, and the JS/TS, Dart and Dhall symbol repairs. The
	// symbol repairs return early for a name they do not recognise, and the
	// remaining repairs are name-independent, so an unknown name simply gets
	// the generic repairs.
	lang, err := decodeLanguageBlobData(canonicalLanguageName(name), data)
	if err != nil {
		return nil, err
	}
	AttachLanguageSupport(name, lang)
	return lang, nil
}

// AttachLanguageSupport attaches the external scanner registered for name to
// lang.
func AttachLanguageSupport(name string, lang *gotreesitter.Language) bool {
	if lang == nil {
		return false
	}
	lookupName := canonicalLanguageName(name)
	if lookupName == "" {
		lookupName = canonicalLanguageName(lang.Name)
	}
	if lang.Name == "" {
		lang.Name = lookupName
	}
	return AdaptScannerForLanguage(lookupName, lang)
}

func canonicalLanguageName(name string) string {
	name = strings.TrimSuffix(strings.TrimSpace(name), ".bin")
	if name == "" {
		return ""
	}
	blobSources.RLock()
	canonical := blobSources.canonical
	blobSources.RUnlock()
	if canonical != nil {
		if resolved := canonical(name); resolved != "" {
			return resolved
		}
	}
	return strings.ToLower(name)
}

func loadEmbeddedLanguageBase(blobName string) *gotreesitter.Language {
	entry := getEmbeddedLanguageCacheEntry(blobName)
	entry.once.Do(func() {
		entry.lang, entry.blobSHA256, entry.err = decodeEmbeddedLanguage(blobName)
		if entry.err == nil {
			attachExternalScannerForLanguage(strings.TrimSuffix(blobName, ".bin"), entry.lang)
		}
	})
	if entry.err != nil {
		panic(fmt.Sprintf("gotreesitter: failed to load grammar %q: %v", blobName, entry.err))
	}
	recordEmbeddedLanguageUse(entry)
	return entry.lang
}

func getEmbeddedLanguageCacheEntry(blobName string) *embeddedLanguageCacheEntry {
	embeddedLanguageCacheMu.Lock()
	defer embeddedLanguageCacheMu.Unlock()
	if entry, ok := embeddedLanguageCache[blobName]; ok {
		return entry
	}
	entry := &embeddedLanguageCacheEntry{blobName: blobName}
	embeddedLanguageCache[blobName] = entry
	return entry
}

func recordEmbeddedLanguageUse(entry *embeddedLanguageCacheEntry) {
	// Fast path: with no cache limit and no idle TTL (the default), nothing below
	// is ever consulted — no eviction can occur and getEmbeddedLanguageCacheEntry
	// already inserted the entry — so the lock + time.Now() + LRU bookkeeping are
	// pure overhead. Hot external scanners re-fetch their Language per token, so
	// this runs on the tokenization hot path.
	if !embeddedLanguageEvictionActive.Load() {
		return
	}

	embeddedLanguageCacheMu.Lock()
	defer embeddedLanguageCacheMu.Unlock()

	// A stale entry (e.g. obtained before PurgeEmbeddedLanguageCache, or
	// already evicted) is no longer the cache's entry for its blob name.
	// Recording use of it would relink a dead LRU element and/or resurrect
	// it in the map, corrupting the LRU accounting, so bail out unless
	// the map still points at this exact entry.
	if entry == nil || embeddedLanguageCache[entry.blobName] != entry {
		return
	}

	now := time.Now()
	entry.lastAccess = now

	if embeddedLanguageLimit == 0 {
		removeEmbeddedLanguageEntryLocked(entry)
		return
	}

	if entry.lruNode != nil {
		embeddedLanguageLRU.MoveToFront(entry.lruNode)
	} else {
		entry.lruNode = embeddedLanguageLRU.PushFront(entry)
	}

	enforceEmbeddedLanguageLimitLocked()
	evictIdleEmbeddedLanguagesLocked(now)
}

func removeEmbeddedLanguageEntryLocked(entry *embeddedLanguageCacheEntry) {
	if entry == nil {
		return
	}
	// Delete the map key only if it still maps to this entry: a stale
	// entry must not evict a newer entry cached under the same blob name.
	if current, ok := embeddedLanguageCache[entry.blobName]; ok && current == entry {
		delete(embeddedLanguageCache, entry.blobName)
	}
	if entry.lruNode != nil {
		embeddedLanguageLRU.Remove(entry.lruNode)
		entry.lruNode = nil
	}
}

func enforceEmbeddedLanguageLimitLocked() {
	if embeddedLanguageLimit < 0 {
		return
	}
	for len(embeddedLanguageCache) > embeddedLanguageLimit {
		tail := embeddedLanguageLRU.Back()
		if tail == nil {
			return
		}
		entry, ok := tail.Value.(*embeddedLanguageCacheEntry)
		if !ok || entry == nil {
			embeddedLanguageLRU.Remove(tail)
			continue
		}
		removeEmbeddedLanguageEntryLocked(entry)
	}
}

func evictIdleEmbeddedLanguagesLocked(now time.Time) {
	if embeddedLanguageIdleTTL <= 0 {
		return
	}
	for _, entry := range embeddedLanguageCache {
		if entry == nil || entry.lastAccess.IsZero() {
			continue
		}
		if now.Sub(entry.lastAccess) > embeddedLanguageIdleTTL {
			removeEmbeddedLanguageEntryLocked(entry)
		}
	}
}

// SetEmbeddedLanguageCacheLimit sets the maximum number of decoded grammar
// blobs retained in the in-process cache.
//
// - limit < 0: unlimited cache size (default)
// - limit == 0: disable cache retention (decode on each call)
// - limit > 0: retain at most limit most recently used grammars
func SetEmbeddedLanguageCacheLimit(limit int) {
	embeddedLanguageCacheMu.Lock()
	defer embeddedLanguageCacheMu.Unlock()

	if limit < 0 {
		embeddedLanguageLimit = -1
		recomputeEmbeddedLanguageEvictionActiveLocked()
		return
	}
	embeddedLanguageLimit = limit
	recomputeEmbeddedLanguageEvictionActiveLocked()
	enforceEmbeddedLanguageLimitLocked()
	evictIdleEmbeddedLanguagesLocked(time.Now())
}

// EmbeddedLanguageCacheStats returns the current decoded-grammar cache size and
// configured cache limit.
func EmbeddedLanguageCacheStats() (loaded int, limit int) {
	embeddedLanguageCacheMu.Lock()
	defer embeddedLanguageCacheMu.Unlock()
	return len(embeddedLanguageCache), embeddedLanguageLimit
}

// UnloadEmbeddedLanguage removes one grammar blob from the decoded cache.
// Existing parser instances that already reference the language remain valid.
func UnloadEmbeddedLanguage(blobName string) bool {
	embeddedLanguageCacheMu.Lock()
	defer embeddedLanguageCacheMu.Unlock()

	entry, ok := embeddedLanguageCache[blobName]
	if !ok {
		return false
	}
	removeEmbeddedLanguageEntryLocked(entry)
	return true
}

// PurgeEmbeddedLanguageCache removes all decoded grammar blobs from cache and
// returns the number of removed entries.
func PurgeEmbeddedLanguageCache() int {
	embeddedLanguageCacheMu.Lock()
	defer embeddedLanguageCacheMu.Unlock()

	count := len(embeddedLanguageCache)
	// Detach every old entry from the LRU before reinitialising it, so no
	// entry keeps an lruNode pointing into the dead list. Callers holding
	// a pre-purge entry can then never relink a dead element (MoveToFront
	// on it would corrupt the new list; see recordEmbeddedLanguageUse).
	for _, entry := range embeddedLanguageCache {
		if entry != nil {
			entry.lruNode = nil
		}
	}
	embeddedLanguageCache = map[string]*embeddedLanguageCacheEntry{}
	embeddedLanguageLRU.Init()
	purgePreferredLanguageOverrideCache()
	return count
}

// SetEmbeddedLanguageIdleTTL controls idle-time eviction for decoded grammars.
// A value <= 0 disables idle eviction.
func SetEmbeddedLanguageIdleTTL(ttl time.Duration) {
	embeddedLanguageCacheMu.Lock()
	defer embeddedLanguageCacheMu.Unlock()

	embeddedLanguageIdleTTL = ttl
	if ttl <= 0 {
		stopEmbeddedLanguageJanitorLocked()
		recomputeEmbeddedLanguageEvictionActiveLocked()
		return
	}
	if embeddedLanguageIdleSweep <= 0 {
		embeddedLanguageIdleSweep = 30 * time.Second
	}
	recomputeEmbeddedLanguageEvictionActiveLocked()
	startEmbeddedLanguageJanitorLocked()
	evictIdleEmbeddedLanguagesLocked(time.Now())
}

// SetEmbeddedLanguageIdleSweepInterval controls how often idle cache entries
// are checked when idle eviction is enabled.
func SetEmbeddedLanguageIdleSweepInterval(interval time.Duration) {
	embeddedLanguageCacheMu.Lock()
	defer embeddedLanguageCacheMu.Unlock()

	if interval <= 0 {
		return
	}
	embeddedLanguageIdleSweep = interval
	restartEmbeddedLanguageJanitorLocked()
}

// EmbeddedLanguageIdleConfig returns the current idle eviction settings.
func EmbeddedLanguageIdleConfig() (ttl time.Duration, sweepInterval time.Duration) {
	embeddedLanguageCacheMu.Lock()
	defer embeddedLanguageCacheMu.Unlock()
	return embeddedLanguageIdleTTL, embeddedLanguageIdleSweep
}

// LookupExternalScanner returns the registered hand-written external scanner
// for the given language name (e.g. "python"), or nil if none is registered.
func LookupExternalScanner(name string) gotreesitter.ExternalScanner {
	runtimeSupportRegistryMu.RLock()
	s := externalScannerRegistry[name]
	runtimeSupportRegistryMu.RUnlock()
	return s
}

type languageBoundExternalScanner interface {
	ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner
}

func attachExternalScannerForLanguage(name string, lang *gotreesitter.Language) bool {
	runtimeSupportRegistryMu.RLock()
	s, ok := externalScannerRegistry[name]
	runtimeSupportRegistryMu.RUnlock()
	if !ok || lang == nil {
		return false
	}
	if bound, ok := s.(languageBoundExternalScanner); ok {
		lang.ExternalScanner = bound.ExternalScannerForLanguage(lang)
	} else {
		lang.ExternalScanner = s
	}
	return lang.ExternalScanner != nil
}

// AdaptScannerForLanguage adapts the registered hand-written scanner for the
// named language to work with a different Language (e.g., one produced by
// grammargen). It loads the ts2go reference Language to get the scanner's
// native Symbol IDs, then builds an adapter that remaps them to the target
// Language's Symbol IDs.
func AdaptScannerForLanguage(name string, targetLang *gotreesitter.Language) bool {
	if targetLang == nil || len(targetLang.ExternalSymbols) == 0 {
		return false
	}
	if name == "" {
		return false
	}

	lookupName := name
	runtimeSupportRegistryMu.RLock()
	s, ok := externalScannerRegistry[lookupName]
	if !ok {
		lowerName := strings.ToLower(name)
		if ls, lok := externalScannerRegistry[lowerName]; lok {
			lookupName = lowerName
			s, ok = ls, true
		}
	}
	runtimeSupportRegistryMu.RUnlock()
	if !ok {
		return false
	}
	if bound, ok := s.(languageBoundExternalScanner); ok {
		targetLang.ExternalScanner = bound.ExternalScannerForLanguage(targetLang)
	}
	if targetLang.ExternalScanner != nil {
		return true
	}

	// Scanner adaptation needs the checked-in ts2go blob as the stable symbol
	// oracle. Do not route this through override lookup or we can recurse back
	// into the same override currently being decoded.
	refLang := loadEmbeddedLanguageBase(lookupName + ".bin")
	if refLang == nil || refLang.ExternalScanner == nil {
		return false
	}

	if len(refLang.ExternalSymbols) == len(targetLang.ExternalSymbols) {
		same := true
		for i := range refLang.ExternalSymbols {
			if refLang.ExternalSymbols[i] != targetLang.ExternalSymbols[i] {
				same = false
				break
			}
		}
		if same {
			targetLang.ExternalScanner = refLang.ExternalScanner
			return true
		}
	}

	adapted, ok := gotreesitter.AdaptExternalScannerByExternalOrder(refLang, targetLang)
	if !ok {
		return false
	}
	targetLang.ExternalScanner = adapted
	return true
}

func decodeEmbeddedLanguage(blobName string) (*gotreesitter.Language, [32]byte, error) {
	blob, err := readGrammarBlob(blobName)
	if err != nil {
		return nil, [32]byte{}, fmt.Errorf("read grammar blob %q: %w", blobName, err)
	}
	defer blob.close()

	lang, err := decodeLanguageBlobData(blobName, blob.data)
	if err != nil {
		return lang, [32]byte{}, err
	}
	if sum, ok := lang.GrammarBlobSHA256(); ok {
		return lang, sum, nil
	}
	return lang, sha256.Sum256(blob.data), nil
}

// DecodeAndCertifyLanguageBlob decodes a raw grammar blob and reproduces
// every step of the embedded loader: the post-decode table repairs
// (decodeLanguageBlobData), then the registered scanner.
//
// name is both the scanner registry key and lang.Name; the two stay one value
// regardless of what the blob itself embeds, so a scanner attach and an
// opt-out check can never key on two different names for the same grammar.
//
// A tool that measures a shipped or candidate grammars/grammar_blobs/*.bin
// file directly (cmd/grammar_update_guard) should
// decode through this function instead of assembling the steps itself, so a
// future decode-time repair cannot silently drift its measurement away from
// the language a parser actually uses.
func DecodeAndCertifyLanguageBlob(name string, data []byte) (*gotreesitter.Language, error) {
	lang, err := decodeLanguageBlobData(name, data)
	if err != nil {
		return nil, err
	}
	lang.Name = name
	attachExternalScannerForLanguage(name, lang)
	return lang, nil
}

func decodeLanguageBlobData(blobName string, data []byte) (*gotreesitter.Language, error) {
	lang, err := gotreesitter.LoadLanguage(data)
	if err != nil {
		return nil, fmt.Errorf("decode grammar blob %q: %w", blobName, err)
	}
	compactDecodedLanguage(lang)
	repairNoLookaheadLexModes(lang)
	repairJavaScriptTypeScriptOptionalChainTokenSymbol(blobName, lang)
	repairDartCollapsedLeafTokenSymbols(blobName, lang)
	repairDhallUnicodeAnonymousSymbolNames(blobName, lang)

	return lang, nil
}

func repairDhallUnicodeAnonymousSymbolNames(blobName string, lang *gotreesitter.Language) {
	if lang == nil {
		return
	}
	name := strings.TrimSuffix(blobName, ".bin")
	if slash := strings.LastIndexAny(name, "/\\"); slash >= 0 {
		name = name[slash+1:]
	}
	if name != "dhall" {
		return
	}
	for i := range lang.SymbolNames {
		if i >= len(lang.SymbolMetadata) {
			break
		}
		meta := lang.SymbolMetadata[i]
		if !meta.Visible || meta.Named || !strings.Contains(lang.SymbolNames[i], `\u`) {
			continue
		}
		normalized := decodeDhallAnonymousUnicodeEscapes(lang.SymbolNames[i])
		if normalized == lang.SymbolNames[i] {
			continue
		}
		lang.SymbolNames[i] = normalized
		lang.SymbolMetadata[i].Name = normalized
	}
}

func decodeDhallAnonymousUnicodeEscapes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, next, ok := parseDhallAnonymousUnicodeEscape(s, i)
		if ok {
			b.WriteRune(r)
			i = next
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func parseDhallAnonymousUnicodeEscape(s string, i int) (rune, int, bool) {
	if i+2 > len(s) || s[i] != '\\' || s[i+1] != 'u' {
		return 0, i, false
	}
	if i+2 < len(s) && s[i+2] == '{' {
		end := strings.IndexByte(s[i+3:], '}')
		if end < 0 {
			return 0, i, false
		}
		hex := s[i+3 : i+3+end]
		if hex == "" {
			return 0, i, false
		}
		r, ok := parseDhallAnonymousUnicodeHex(hex)
		if !ok || utf16.IsSurrogate(r) {
			return 0, i, false
		}
		return r, i + 3 + end + 1, true
	}
	if i+6 > len(s) {
		return 0, i, false
	}
	r, ok := parseDhallAnonymousUnicodeHex(s[i+2 : i+6])
	if !ok {
		return 0, i, false
	}
	if utf16.IsSurrogate(r) {
		if r < 0xD800 || r > 0xDBFF || i+12 > len(s) || s[i+6] != '\\' || s[i+7] != 'u' {
			return 0, i, false
		}
		r2, ok := parseDhallAnonymousUnicodeHex(s[i+8 : i+12])
		if !ok || r2 < 0xDC00 || r2 > 0xDFFF {
			return 0, i, false
		}
		return utf16.DecodeRune(r, r2), i + 12, true
	}
	return r, i + 6, true
}

func parseDhallAnonymousUnicodeHex(hex string) (rune, bool) {
	n, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return 0, false
	}
	r := rune(n)
	if !utf8.ValidRune(r) && !utf16.IsSurrogate(r) {
		return 0, false
	}
	return r, true
}

func repairJavaScriptTypeScriptOptionalChainTokenSymbol(blobName string, lang *gotreesitter.Language) {
	if lang == nil {
		return
	}
	name := strings.TrimSuffix(blobName, ".bin")
	if slash := strings.LastIndexAny(name, "/\\"); slash >= 0 {
		name = name[slash+1:]
	}
	switch name {
	case "javascript", "typescript", "tsx":
	default:
		return
	}
	if !embeddedLanguageHasSymbolName(lang, "optional_chain") || embeddedLanguageHasSymbolName(lang, "?.") {
		return
	}
	for len(lang.SymbolMetadata) < len(lang.SymbolNames) {
		lang.SymbolMetadata = append(lang.SymbolMetadata, gotreesitter.SymbolMetadata{})
	}
	lang.SymbolNames = append(lang.SymbolNames, "?.")
	lang.SymbolMetadata = append(lang.SymbolMetadata, gotreesitter.SymbolMetadata{
		Name:    "?.",
		Visible: true,
		Named:   false,
	})
}

func repairDartCollapsedLeafTokenSymbols(blobName string, lang *gotreesitter.Language) {
	if lang == nil {
		return
	}
	name := strings.TrimSuffix(blobName, ".bin")
	if slash := strings.LastIndexAny(name, "/\\"); slash >= 0 {
		name = name[slash+1:]
	}
	if name != "dart" {
		return
	}
	repairCollapsedLeafTokenSymbol(lang, "nullable_type", "?")
	repairCollapsedLeafTokenSymbol(lang, "null_literal", "null")
}

func repairCollapsedLeafTokenSymbol(lang *gotreesitter.Language, parentName, childName string) {
	if !embeddedLanguageHasSymbolName(lang, parentName) || embeddedLanguageHasSymbolName(lang, childName) {
		return
	}
	for len(lang.SymbolMetadata) < len(lang.SymbolNames) {
		lang.SymbolMetadata = append(lang.SymbolMetadata, gotreesitter.SymbolMetadata{})
	}
	lang.SymbolNames = append(lang.SymbolNames, childName)
	lang.SymbolMetadata = append(lang.SymbolMetadata, gotreesitter.SymbolMetadata{
		Name:    childName,
		Visible: true,
		Named:   false,
	})
}

func embeddedLanguageHasSymbolName(lang *gotreesitter.Language, name string) bool {
	if lang == nil {
		return false
	}
	for _, symbolName := range lang.SymbolNames {
		if symbolName == name {
			return true
		}
	}
	return false
}

// repairNoLookaheadLexModes reconstructs C's END_OF_NON_TERMINAL_EXTRA
// ((TSStateId)(-1)) lex-mode sentinels that ts2go blobs store as 0.
//
// HEURISTIC: Tree-sitter's C generator emits END_OF_NON_TERMINAL_EXTRA only
// for states that end a non-terminal extra, never for ordinary EOF reductions
// (such as reducing the start symbol or a trailing top-level definition).
// Candidate states have an EOF-only reduce action; we mark only those whose
// reduced symbol is a non-terminal extra (a symbol with a self-loop
// GOTO(s, sym) == s) or a helper non-terminal whose every GOTO lands in an
// already-marked no-lookahead state (fixed-point closure, covering nested
// rules such as Scala's using_directive inside comment and ReScript's
// decorator_arguments inside decorator).
func repairNoLookaheadLexModes(lang *gotreesitter.Language) {
	if lang == nil || len(lang.LexModes) == 0 || len(lang.ParseActions) == 0 {
		return
	}
	stateLimit := len(lang.LexModes)
	if int(lang.StateCount) < stateLimit {
		stateLimit = int(lang.StateCount)
	}
	denseLimit := int(lang.LargeStateCount)
	if denseLimit == 0 {
		denseLimit = len(lang.ParseTable)
	}
	table := lang.SmallParseTable
	var candidates []int
	var candidateEOFs []uint16
	var alreadyNoLookahead map[int]bool
	for state := 0; state < stateLimit; state++ {
		if lang.LexModes[state].LexStateIndex() == ^uint32(0) {
			if alreadyNoLookahead == nil {
				alreadyNoLookahead = make(map[int]bool)
			}
			alreadyNoLookahead[state] = true
			continue
		}
		var eofIdx uint16
		onlyEOF := true
		if state < denseLimit {
			if state >= len(lang.ParseTable) {
				continue
			}
			row := lang.ParseTable[state]
			if len(row) == 0 {
				continue
			}
			eofIdx = row[0]
			if eofIdx == 0 {
				continue
			}
			end := len(row)
			if int(lang.TokenCount) < end {
				end = int(lang.TokenCount)
			}
			for sym := 1; sym < end; sym++ {
				if row[sym] != 0 {
					onlyEOF = false
					break
				}
			}
		} else {
			smallIdx := state - int(lang.LargeStateCount)
			if smallIdx < 0 || smallIdx >= len(lang.SmallParseTableMap) {
				continue
			}
			offset := int(lang.SmallParseTableMap[smallIdx])
			if offset >= len(table) {
				continue
			}
			groupCount := int(table[offset])
			pos := offset + 1
			eofFound := false
			for g := 0; g < groupCount && onlyEOF; g++ {
				if pos+1 >= len(table) {
					break
				}
				sectionValue := table[pos]
				symbolCount := int(table[pos+1])
				pos += 2
				for j := 0; j < symbolCount; j++ {
					if pos >= len(table) {
						break
					}
					sym := table[pos]
					pos++
					if sym == 0 {
						if !eofFound {
							eofIdx = sectionValue
							eofFound = true
						}
					} else if uint32(sym) < lang.TokenCount && sectionValue != 0 {
						onlyEOF = false
						break
					}
				}
			}
		}
		if !onlyEOF || eofIdx == 0 || int(eofIdx) >= len(lang.ParseActions) {
			continue
		}
		eofEntry := lang.ParseActions[eofIdx]
		if len(eofEntry.Actions) == 0 {
			continue
		}
		allReduce := true
		for _, act := range eofEntry.Actions {
			if act.Type != gotreesitter.ParseActionReduce {
				allReduce = false
				break
			}
		}
		if allReduce {
			candidates = append(candidates, state)
			candidateEOFs = append(candidateEOFs, eofIdx)
		}
	}
	if len(candidates) == 0 {
		return
	}

	type symGotoInfo struct {
		hasSelfGoto    bool
		nonSelfTargets []int
		seenTarget     map[int]struct{}
	}
	symGotos := make(map[gotreesitter.Symbol]*symGotoInfo, len(candidates))
	candidateActions := make([][]gotreesitter.ParseAction, len(candidates))
	var maxSym uint16
	for i, eofIdx := range candidateEOFs {
		acts := lang.ParseActions[eofIdx].Actions
		candidateActions[i] = acts
		for _, act := range acts {
			if _, ok := symGotos[act.Symbol]; !ok {
				symGotos[act.Symbol] = &symGotoInfo{}
				if uint16(act.Symbol) > maxSym {
					maxSym = uint16(act.Symbol)
				}
			}
		}
	}

	// The scan of the small tables below looks at every cell: find its symbol by index.
	wanted := make([]bool, int(maxSym)+1)
	for sym := range symGotos {
		wanted[uint16(sym)] = true
	}

	recordGoto := func(fromState int, sym gotreesitter.Symbol, target int) {
		if target == 0 {
			return
		}
		info, ok := symGotos[sym]
		if !ok {
			return
		}
		if target == fromState {
			info.hasSelfGoto = true
			return
		}
		if info.seenTarget == nil {
			info.seenTarget = make(map[int]struct{})
		}
		if _, dup := info.seenTarget[target]; !dup {
			info.seenTarget[target] = struct{}{}
			info.nonSelfTargets = append(info.nonSelfTargets, target)
		}
	}

	for sym := range symGotos {
		for s := 0; s < denseLimit && s < stateLimit; s++ {
			if s < len(lang.ParseTable) && int(sym) < len(lang.ParseTable[s]) {
				recordGoto(s, sym, int(lang.ParseTable[s][sym]))
			} else if lang.LargeStateGotos != nil {
				if dst, ok := lang.LargeStateGotos[uint64(s)<<32|uint64(sym)]; ok {
					recordGoto(s, sym, int(dst))
				}
			}
		}
	}
	for s := denseLimit; s < stateLimit; s++ {
		smallIdx := s - int(lang.LargeStateCount)
		if smallIdx < 0 || smallIdx >= len(lang.SmallParseTableMap) {
			continue
		}
		offset := int(lang.SmallParseTableMap[smallIdx])
		if offset >= len(table) {
			continue
		}
		groupCount := int(table[offset])
		pos := offset + 1
		for g := 0; g < groupCount; g++ {
			if pos+1 >= len(table) {
				break
			}
			sectionValue := int(table[pos])
			symbolCount := int(table[pos+1])
			pos += 2
			for j := 0; j < symbolCount; j++ {
				if pos >= len(table) {
					break
				}
				if sym := table[pos]; sym <= maxSym && wanted[sym] {
					recordGoto(s, gotreesitter.Symbol(sym), sectionValue)
				}
				pos++
			}
		}
	}

	noLookahead := alreadyNoLookahead
	if noLookahead == nil {
		noLookahead = make(map[int]bool, len(candidates))
	}
	symIsExtraEnd := func(sym gotreesitter.Symbol) bool {
		info := symGotos[sym]
		if info == nil {
			return false
		}
		if info.hasSelfGoto {
			return true
		}
		if len(info.nonSelfTargets) == 0 {
			return false
		}
		for _, dst := range info.nonSelfTargets {
			if !noLookahead[dst] {
				return false
			}
		}
		return true
	}
	for {
		changed := false
		for i, st := range candidates {
			if noLookahead[st] {
				continue
			}
			allExtraEnd := true
			for _, act := range candidateActions[i] {
				if !symIsExtraEnd(act.Symbol) {
					allExtraEnd = false
					break
				}
			}
			if allExtraEnd {
				noLookahead[st] = true
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	for _, st := range candidates {
		if noLookahead[st] {
			lang.LexModes[st].SetLexStateIndex(^uint32(0))
		}
	}
}
