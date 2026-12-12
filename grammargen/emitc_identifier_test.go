package grammargen

import (
	"strings"
	"testing"
)

// A7-37: field constants must be valid C identifiers for arbitrary field
// names, distinct fields must stay distinct, original names preserved, and
// invalid export names must be rejected explicitly.
func TestEmitCIdentifierValidation(t *testing.T) {
	g := NewGrammar("ident_test")
	g.Define("root", Seq(
		Field("left-hand", Sym("id")),
		Field("aDASHb", Sym("id")),
		Field("x.y", Sym("id")),
		Field("café", Sym("id")),
		Field("1st", Sym("id")),
	))
	g.Define("id", Pat(`[a-z]+`))
	lang, err := GenerateLanguageForC(g)
	if err != nil {
		t.Fatalf("GenerateLanguageForC: %v", err)
	}
	code, err := EmitC("ident_test", lang)
	if err != nil {
		t.Fatalf("EmitC: %v", err)
	}
	for _, bad := range []string{"field_left-hand", "field_x.y", "field_café", "field_1st"} {
		if strings.Contains(code, bad) {
			t.Errorf("emitted invalid identifier %q", bad)
		}
	}
	// Original field strings remain observable (C-escaped).
	for _, orig := range []string{"left-hand", "aDASHb", "x.y", "1st"} {
		if !strings.Contains(code, `"`+orig+`"`) {
			t.Errorf("original field name %q not preserved as string literal", orig)
		}
	}
	if !strings.Contains(code, cStringLiteral("café")) {
		t.Errorf("unicode field name not preserved via C string literal %s", cStringLiteral("café"))
	}
	// Enumerators: exactly one per sorted field, all distinct, all valid.
	var enumIdents []string
	for _, line := range strings.Split(code, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "field_") && strings.Contains(line, " = ") && strings.HasSuffix(line, ",") && !strings.Contains(line, "]") {
			ident := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '=' || r == ',' })[0]
			enumIdents = append(enumIdents, ident)
		}
	}
	if len(enumIdents) != 5 {
		t.Fatalf("field enumerators = %v, want 5", enumIdents)
	}
	seen := map[string]bool{}
	for _, id := range enumIdents {
		if seen[id] {
			t.Errorf("duplicate field identifier %q in %v", id, enumIdents)
		}
		seen[id] = true
		for _, r := range id {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
				t.Errorf("field identifier %q contains invalid rune %q", id, r)
			}
		}
	}
	// Field-name table must use the same identifiers as the enum.
	for _, id := range enumIdents {
		if !strings.Contains(code, "["+id+"] =") {
			t.Errorf("field names table does not use enumerator %q", id)
		}
	}

	// Export-name validation.
	for _, badName := range []string{"", "example-lang", "exämple", "a b", "a.b", "a/b"} {
		if _, err := EmitC(badName, lang); err == nil {
			t.Errorf("EmitC(%q) succeeded, want explicit rejection", badName)
		}
	}
	code2, err := EmitC("valid_name2", lang)
	if err != nil {
		t.Fatalf("EmitC(valid_name2): %v", err)
	}
	if !strings.Contains(code2, "tree_sitter_valid_name2(void)") {
		t.Errorf("missing tree_sitter_valid_name2 export")
	}
}
