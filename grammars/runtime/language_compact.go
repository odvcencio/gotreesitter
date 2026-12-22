package grammarruntime

import (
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

	compactLexStates(lang.LexStates)
	compactLexStates(lang.KeywordLexStates)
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

// compactLexStates merges the adjacent ranges of each transition list that lead to the
// same state. The blob decoder shares a list among the states that have it, and they
// still share it afterwards.
func compactLexStates(states []gotreesitter.LexState) {
	if len(states) == 0 {
		return
	}
	merged := make(map[*gotreesitter.LexTransition][]gotreesitter.LexTransition, min(len(states), 64))
	for i := range states {
		ts := states[i].Transitions
		if len(ts) == 0 {
			continue
		}
		if len(ts) == 1 {
			states[i].Transitions = ts[:1:1]
			continue
		}
		list, done := merged[&ts[0]]
		if !done {
			list = mergeTransitions(ts)
			merged[&ts[0]] = list
		}
		states[i].Transitions = list
	}
}

// mergeTransitions merges adjacent ranges with the same target in place.
func mergeTransitions(ts []gotreesitter.LexTransition) []gotreesitter.LexTransition {
	firstMerge := -1
	for i := 1; i < len(ts); i++ {
		prev := &ts[i-1]
		tr := &ts[i]
		if prev.Hi < tr.Lo && prev.Hi+1 == tr.Lo && prev.NextState == tr.NextState && prev.Skip == tr.Skip {
			firstMerge = i
			break
		}
	}
	if firstMerge < 0 {
		return ts[:len(ts):len(ts)]
	}
	n := firstMerge
	ts[n-1].Hi = ts[firstMerge].Hi
	for _, tr := range ts[firstMerge+1:] {
		if last := &ts[n-1]; last.Hi < tr.Lo && last.Hi+1 == tr.Lo && last.NextState == tr.NextState && last.Skip == tr.Skip {
			last.Hi = tr.Hi
			continue
		}
		ts[n] = tr
		n++
	}
	return ts[:n:n]
}
