package grammarruntime

import (
	"encoding/binary"
	"hash/maphash"
	"os"
	"strconv"
	"sync"

	"github.com/odvcencio/gotreesitter"
)

var (
	grammarCompactEnabled = true

	stringInternLimit = 200000
	stringInternMu    sync.Mutex
	stringInternPool  = map[string]string{}

	transitionInternLimit = 20000
	transitionInternMu    sync.Mutex
	transitionInternPool  = map[uint64][][]gotreesitter.LexTransition{}
	transitionInternSeed  = maphash.MakeSeed()
)

func init() {
	if raw := os.Getenv("GOTREESITTER_GRAMMAR_COMPACT"); raw != "" {
		if v, err := strconv.ParseBool(raw); err == nil {
			grammarCompactEnabled = v
		}
	}
	if raw := os.Getenv("GOTREESITTER_GRAMMAR_STRING_INTERN_LIMIT"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			stringInternLimit = n
		}
	}
	if raw := os.Getenv("GOTREESITTER_GRAMMAR_TRANSITION_INTERN_LIMIT"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			transitionInternLimit = n
		}
	}
}

func compactDecodedLanguage(lang *gotreesitter.Language) {
	if !grammarCompactEnabled || lang == nil {
		return
	}

	if stringInternLimit != 0 {
		stringInternMu.Lock()
		for i := range lang.SymbolNames {
			lang.SymbolNames[i] = internGrammarStringLocked(lang.SymbolNames[i])
		}
		for i := range lang.FieldNames {
			lang.FieldNames[i] = internGrammarStringLocked(lang.FieldNames[i])
		}
		for i := range lang.SymbolMetadata {
			lang.SymbolMetadata[i].Name = internGrammarStringLocked(lang.SymbolMetadata[i].Name)
		}
		stringInternMu.Unlock()
	}

	var signature []byte
	for i := range lang.LexStates {
		lang.LexStates[i].Transitions = compactAndInternTransitions(lang.LexStates[i].Transitions, &signature)
	}
	for i := range lang.KeywordLexStates {
		lang.KeywordLexStates[i].Transitions = compactAndInternTransitions(lang.KeywordLexStates[i].Transitions, &signature)
	}
}

func internGrammarString(s string) string {
	if s == "" || stringInternLimit == 0 {
		return s
	}

	stringInternMu.Lock()
	defer stringInternMu.Unlock()
	return internGrammarStringLocked(s)
}

// internGrammarStringLocked interns s assuming stringInternMu is held (or
// stringInternLimit == 0, in which case s is returned unchanged without
// touching the pool).
func internGrammarStringLocked(s string) string {
	if s == "" || stringInternLimit == 0 {
		return s
	}

	if interned, ok := stringInternPool[s]; ok {
		return interned
	}
	if stringInternLimit > 0 && len(stringInternPool) >= stringInternLimit {
		return s
	}
	stringInternPool[s] = s
	return s
}

func compactAndInternTransitions(ts []gotreesitter.LexTransition, signature *[]byte) []gotreesitter.LexTransition {
	if len(ts) == 0 {
		return ts
	}

	// Merge adjacent ranges with identical target behavior.
	merged := make([]gotreesitter.LexTransition, 0, len(ts))
	for _, tr := range ts {
		n := len(merged)
		if n > 0 {
			prev := merged[n-1]
			if prev.NextState == tr.NextState &&
				prev.Skip == tr.Skip &&
				prev.Hi < tr.Lo &&
				prev.Hi+1 == tr.Lo {
				merged[n-1].Hi = tr.Hi
				continue
			}
		}
		merged = append(merged, tr)
	}
	if len(merged) == 0 {
		return merged
	}

	if transitionInternLimit == 0 {
		return merged
	}

	hash := hashTransitions(merged, signature)

	transitionInternMu.Lock()
	defer transitionInternMu.Unlock()

	if bucket, ok := transitionInternPool[hash]; ok {
		for _, existing := range bucket {
			if lexTransitionsEqual(existing, merged) {
				return existing
			}
		}
	}

	if transitionInternLimit > 0 && len(transitionInternPool) >= transitionInternLimit {
		return merged
	}

	var canonical []gotreesitter.LexTransition
	if len(merged) == cap(merged) {
		canonical = merged
	} else {
		canonical = append([]gotreesitter.LexTransition(nil), merged...)
	}
	transitionInternPool[hash] = append(transitionInternPool[hash], canonical)
	return canonical
}

func lexTransitionsEqual(a []gotreesitter.LexTransition, b []gotreesitter.LexTransition) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Lo != b[i].Lo || a[i].Hi != b[i].Hi || a[i].NextState != b[i].NextState || a[i].Skip != b[i].Skip {
			return false
		}
	}
	return true
}

func hashTransitions(ts []gotreesitter.LexTransition, signature *[]byte) uint64 {
	buf := (*signature)[:0]
	for _, tr := range ts {
		buf = binary.LittleEndian.AppendUint32(buf, uint32(tr.Lo))
		buf = binary.LittleEndian.AppendUint32(buf, uint32(tr.Hi))
		target := uint64(uint32(tr.NextState))
		if tr.Skip {
			target |= 1 << 32
		}
		buf = binary.LittleEndian.AppendUint64(buf, target)
	}
	*signature = buf
	return maphash.Bytes(transitionInternSeed, buf)
}
