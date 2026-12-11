package main

import "testing"

func TestNamedByRequiresExactFields_Scenario(t *testing.T) {
	src := fixtureSources()[1]
	u := queryUse{source: src, file: src.Files[0]}
	// u names example/mit, queries/highlights.scm at testRefB (MIT).

	exact := "; Source: example/mit queries/highlights.scm at " + testRefB + " (MIT)"
	if !u.namedBy(exact) {
		t.Errorf("namedBy(exact) = false, want true")
	}
	if !u.namedBy(exact + ".") {
		t.Errorf("namedBy(exact with trailing period) = false, want true")
	}

	// The upstream field merely contains the expected path as a suffix:
	// substring matching used to accept this.
	containing := "; Source: example/mit a/queries/highlights.scm at " + testRefB + " (MIT)"
	if u.namedBy(containing) {
		t.Errorf("namedBy(containing upstream) = true, want false for %q", containing)
	}

	// A ref that merely contains the expected ref is also rejected.
	shortRef := "; Source: example/mit queries/highlights.scm at x" + testRefB + " (MIT)"
	if u.namedBy(shortRef) {
		t.Errorf("namedBy(containing ref) = true, want false")
	}
}
