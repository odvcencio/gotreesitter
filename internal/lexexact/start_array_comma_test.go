package lexexact

import "testing"

func TestLexStartArrayRequiresCommaBetweenNumbers(t *testing.T) {
	body := `
    case 0:
      ACCEPT_TOKEN(sym_a);
      END_STATE();
    case 1:
      ACCEPT_TOKEN(sym_a);
      END_STATE();
    case 2:
      ACCEPT_TOKEN(sym_b);
      END_STATE();`
	for _, tc := range []struct {
		name    string
		decl    string
		wantErr bool
	}{
		{"comma separated", "static const uint16_t ts_lex_start[] = {1, 2};\n", false},
		{"trailing comma", "static const uint16_t ts_lex_start[] = {1, 2,};\n", false},
		{"missing comma", "static const uint16_t ts_lex_start[] = {1 2};\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseInc(cfile(tc.decl, body), StandardHeader)
			if tc.wantErr && err == nil {
				t.Fatalf("%s: Parse succeeded, want error", tc.decl)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("%s: Parse: %v", tc.decl, err)
			}
		})
	}
}
