package grammargen

import "testing"

func yamlAliasRegressionGrammar(rootRule *Rule, defaults []string) *Grammar {
	g := NewGrammar("yaml")
	g.ExternalLexerOnly = true
	g.Define("root", rootRule)
	g.Define("_n", Seq(Sym("t"), Sym("t")))
	g.SetExternals(Sym("t"))
	g.DefaultAliasDisplays = defaults
	return g
}

func yamlAliasRegressionSymbolID(t *testing.T, ng *NormalizedGrammar, name string) int {
	t.Helper()
	for i, s := range ng.Symbols {
		if s.Name == name {
			return i
		}
	}
	t.Fatalf("symbol %q not found in %v", name, ng.Symbols)
	return -1
}

func TestYAMLInferredAliasDisplaysWithoutDefaults(t *testing.T) {
	t.Run("inferred without defaults does not panic", func(t *testing.T) {
		g := yamlAliasRegressionGrammar(Seq(Alias(Sym("_n"), "flow_node", true)), nil)
		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		nID := yamlAliasRegressionSymbolID(t, ng, "_n")
		display, ok := ng.defaultAliasDisplays[nID]
		if !ok {
			t.Fatalf("defaultAliasDisplays missing _n (%d): %v", nID, ng.defaultAliasDisplays)
		}
		if display.name != "flow_node" || !display.named {
			t.Fatalf("default display for _n = %+v, want flow_node named", display)
		}
		// External symbol preserved.
		foundExternal := false
		for _, id := range ng.ExternalSymbols {
			if ng.Symbols[id].Name == "t" {
				foundExternal = true
			}
		}
		if !foundExternal {
			t.Fatalf("external symbol t not preserved: externals=%v symbols=%v", ng.ExternalSymbols, ng.Symbols)
		}
		// Deferred displays do not rename the underlying symbol.
		if ng.Symbols[nID].Name != "_n" {
			t.Fatalf("_n symbol name = %q, want _n retained with deferred display", ng.Symbols[nID].Name)
		}
	})

	t.Run("explicit defaults retain behavior", func(t *testing.T) {
		g := yamlAliasRegressionGrammar(Seq(Alias(Sym("_n"), "flow_node", true)), []string{"_n"})
		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		nID := yamlAliasRegressionSymbolID(t, ng, "_n")
		if _, ok := ng.defaultAliasDisplays[nID]; !ok {
			t.Fatalf("defaultAliasDisplays missing promoted _n (%d): %v", nID, ng.defaultAliasDisplays)
		}
	})

	t.Run("inconsistent alias targets are not inferred", func(t *testing.T) {
		g := yamlAliasRegressionGrammar(Seq(
			Alias(Sym("_n"), "flow_node", true),
			Alias(Sym("_n"), "block_node", true),
		), nil)
		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		// General alias promotion may rename _n to its first alias, but the
		// YAML deferred-display inference must not claim it: the targets differ.
		nID := yamlAliasRegressionSymbolID(t, ng, "flow_node")
		if _, ok := ng.defaultAliasDisplays[nID]; ok {
			t.Fatalf("inconsistent _n uses were inferred as a default display: %v", ng.defaultAliasDisplays)
		}
	})

	t.Run("bare use is not inferred", func(t *testing.T) {
		g := yamlAliasRegressionGrammar(Seq(Sym("_n")), nil)
		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		nID := yamlAliasRegressionSymbolID(t, ng, "_n")
		if _, ok := ng.defaultAliasDisplays[nID]; ok {
			t.Fatalf("bare _n use inferred a default display: %v", ng.defaultAliasDisplays)
		}
	})
}
