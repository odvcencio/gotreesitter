package grammargen

import "testing"

// A grammar that lists names of precedences has rules that use them. Numbers in their place do not
// compare with the rules in the list, so jq bound a pipe more tightly than an assignment.
func TestOwnGrammarsUseTheirPrecedenceNames(t *testing.T) {
	for _, tc := range blobReproducibilityCases {
		grammar, _, err := buildReproducibilityGrammar(tc)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		listed := map[string]bool{}
		for _, level := range grammar.Precedences {
			for _, entry := range level {
				if !entry.IsSymbol {
					listed[entry.Name] = true
				}
			}
		}
		uses := 0
		var count func(*Rule)
		count = func(rule *Rule) {
			switch rule.Kind {
			case RulePrec, RulePrecLeft, RulePrecRight:
				if listed[rule.Value] {
					uses++
				}
			}
			for _, child := range rule.Children {
				count(child)
			}
		}
		for _, rule := range grammar.Rules {
			count(rule)
		}
		if len(listed) > 0 && uses == 0 {
			t.Errorf("%s lists %d names of precedences, and no rule uses one", tc.name, len(listed))
		}
	}
}
