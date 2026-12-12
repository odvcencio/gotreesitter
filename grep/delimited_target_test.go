package grep

import "testing"

// TestReplace_CompleteDelimitedPatternRejectsLeadingAndInterveningElements
// is a regression test for FINDING-001: a complete JSON pattern must not
// replace a larger array merely because its last (or a subsequence of its)
// elements match, silently deleting unmatched leading or intervening
// elements. Exact matches and metavariable children that consume exactly
// one element are still replaced.
func TestReplace_CompleteDelimitedPatternRejectsLeadingAndInterveningElements(t *testing.T) {
	lang := testLang(t, "json")

	run := func(t *testing.T, pattern, replacement, source string) (string, int) {
		t.Helper()
		rr, err := Replace(lang, pattern, replacement, []byte(source))
		if err != nil {
			t.Fatalf("Replace error: %v", err)
		}
		return string(ApplyEdits([]byte(source), rr.Edits)), len(rr.Edits)
	}

	t.Run("leading element rejects match", func(t *testing.T) {
		got, edits := run(t, `[1]`, `[2]`, `[true,1]`)
		if edits != 0 {
			t.Fatalf("expected no edits, got %d: %q", edits, got)
		}
		if got != `[true,1]` {
			t.Errorf("rewritten source = %q, want unchanged %q", got, `[true,1]`)
		}
	})

	t.Run("intervening element rejects match", func(t *testing.T) {
		got, edits := run(t, `[1,2]`, `[9,8]`, `[1,true,2]`)
		if edits != 0 {
			t.Fatalf("expected no edits, got %d: %q", edits, got)
		}
		if got != `[1,true,2]` {
			t.Errorf("rewritten source = %q, want unchanged %q", got, `[1,true,2]`)
		}
	})

	t.Run("exact leading-pattern match replaced", func(t *testing.T) {
		got, edits := run(t, `[1]`, `[2]`, `[1]`)
		if edits != 1 {
			t.Fatalf("expected 1 edit, got %d", edits)
		}
		if got != `[2]` {
			t.Errorf("rewritten source = %q, want %q", got, `[2]`)
		}
	})

	t.Run("exact intervening-pattern match replaced", func(t *testing.T) {
		got, edits := run(t, `[1,2]`, `[9,8]`, `[1,2]`)
		if edits != 1 {
			t.Fatalf("expected 1 edit, got %d", edits)
		}
		if got != `[9,8]` {
			t.Errorf("rewritten source = %q, want %q", got, `[9,8]`)
		}
	})

	t.Run("metavariable element consumes exactly one element", func(t *testing.T) {
		got, edits := run(t, `[$X,2]`, `[$X,3]`, `[true,2]`)
		if edits != 1 {
			t.Fatalf("expected 1 edit, got %d: %q", edits, got)
		}
		if got != `[true,3]` {
			t.Errorf("rewritten source = %q, want %q", got, `[true,3]`)
		}

		got, edits = run(t, `[$X,2]`, `[$X,3]`, `[true,1,2]`)
		if edits != 0 {
			t.Fatalf("expected no edits for intervening element, got %d: %q", edits, got)
		}
		if got != `[true,1,2]` {
			t.Errorf("rewritten source = %q, want unchanged %q", got, `[true,1,2]`)
		}
	})

	t.Run("wildcard element consumes exactly one element", func(t *testing.T) {
		jsLang := testLang(t, "javascript")
		runJS := func(source string) (string, int) {
			t.Helper()
			rr, err := Replace(jsLang, `[$_,2]`, `[9,3]`, []byte(source))
			if err != nil {
				t.Fatalf("Replace error: %v", err)
			}
			return string(ApplyEdits([]byte(source), rr.Edits)), len(rr.Edits)
		}
		got, edits := runJS(`[true,2]`)
		if edits != 1 {
			t.Fatalf("expected 1 edit, got %d: %q", edits, got)
		}
		if got != `[9,3]` {
			t.Errorf("rewritten source = %q, want %q", got, `[9,3]`)
		}

		got, edits = runJS(`[true,1,2]`)
		if edits != 0 {
			t.Fatalf("expected no edits for intervening element, got %d: %q", edits, got)
		}
		if got != `[true,1,2]` {
			t.Errorf("rewritten source = %q, want unchanged %q", got, `[true,1,2]`)
		}
	})
}

// TestRunQueryReplace_CompleteDelimitedPatternRejectsLeadingAndInterveningElements
// is the same FINDING-001 regression through the query replacement route:
// `[1]` against `[true,1]` and `[1,2]` against `[1,true,2]` must not be
// replaced, while the exact matches are replaced.
func TestRunQueryReplace_CompleteDelimitedPatternRejectsLeadingAndInterveningElements(t *testing.T) {
	run := func(t *testing.T, pattern, replacement, source string) (string, int) {
		t.Helper()
		qr, err := RunQuery(`find json::`+pattern+` replace { `+replacement+` }`, []byte(source), defaultResolver)
		if err != nil {
			t.Fatalf("RunQuery error: %v", err)
		}
		defer qr.Release()
		if qr.ReplaceResult == nil {
			t.Fatal("expected non-nil ReplaceResult")
		}
		out := ApplyEdits([]byte(source), qr.ReplaceResult.Edits)
		return string(out), len(qr.ReplaceResult.Edits)
	}

	t.Run("leading element rejects match", func(t *testing.T) {
		got, edits := run(t, `[1]`, `[2]`, `[true,1]`)
		if edits != 0 {
			t.Fatalf("expected no edits, got %d: %q", edits, got)
		}
		if got != `[true,1]` {
			t.Errorf("rewritten source = %q, want unchanged %q", got, `[true,1]`)
		}
	})

	t.Run("intervening element rejects match", func(t *testing.T) {
		got, edits := run(t, `[1,2]`, `[9,8]`, `[1,true,2]`)
		if edits != 0 {
			t.Fatalf("expected no edits, got %d: %q", edits, got)
		}
		if got != `[1,true,2]` {
			t.Errorf("rewritten source = %q, want unchanged %q", got, `[1,true,2]`)
		}
	})

	t.Run("exact matches replaced", func(t *testing.T) {
		got, edits := run(t, `[1]`, `[2]`, `[1]`)
		if edits != 1 || got != `[2]` {
			t.Fatalf("edits = %d, rewritten = %q, want 1 edit producing %q", edits, got, `[2]`)
		}
		got, edits = run(t, `[1,2]`, `[9,8]`, `[1,2]`)
		if edits != 1 || got != `[9,8]` {
			t.Fatalf("edits = %d, rewritten = %q, want 1 edit producing %q", edits, got, `[9,8]`)
		}
	})
}
