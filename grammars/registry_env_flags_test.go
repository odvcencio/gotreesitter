package grammars

import "testing"

func TestDetectLanguageByShebangEnvFlagValues(t *testing.T) {
	for _, line := range []string{
		"#!/usr/bin/env -u FOO python3",
		"#!/usr/bin/env --unset FOO python3",
		"#!/usr/bin/env --unset=FOO python3",
		"#!/usr/bin/env -C /tmp python3",
		"#!/usr/bin/env --chdir /tmp python3",
		"#!/usr/bin/env --chdir=/tmp python3",
		"#!/usr/bin/env -S python3",
	} {
		entry := DetectLanguageByShebang(line)
		if entry == nil || entry.Name != "python" {
			t.Errorf("DetectLanguageByShebang(%q) = %v, want python", line, entry)
		}
	}
}

func TestOutlineOwnerRulesNilLanguageNotCached(t *testing.T) {
	outlineOwnerRuleCache.Delete("go")
	if got := OutlineOwnerRules(LangEntry{Name: "go"}); got != nil {
		t.Fatalf("OutlineOwnerRules(nil language) = %v, want nil", got)
	}
	entry := DetectLanguageByName("go")
	if entry == nil {
		t.Fatal("go grammar is not registered")
	}
	if got := OutlineOwnerRules(*entry); len(got) == 0 {
		t.Fatal("OutlineOwnerRules(go) after nil-language call = empty, want real rules")
	}
}
