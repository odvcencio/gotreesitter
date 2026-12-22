package grammarruntime

import (
	"bytes"
	"reflect"
	"slices"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

// TestCoreLexerIsTheLexersOwn compares the ports' two reads with those of the lexer that the root
// package gives, at every position of a text with each kind of character that C reads differently.
func TestCoreLexerIsTheLexersOwn(t *testing.T) {
	want := map[string][]int32{
		"":                           {0},
		"a\x00\xffb\ufffd\u00e9\xc3": {'a', 0, -1, 'b', 0xfffd, 0xe9, -1, 0},
	}
	for source, values := range want {
		lexer := scanner.NewHostLexer[*gotreesitter.ExternalLexer]([]byte(source), 0, 0, 0)
		if coreLexer(lexer) != scanner.UnwrapHostLexer(lexer) {
			t.Fatal("coreLexer is not the lexer that the root package unwraps")
		}
		for i, value := range values {
			if got := cLookahead(lexer); got != value {
				t.Errorf("%q: character %d is %d, want %d", source, i, got, value)
			}
			if got, want := cAtRangeStart(lexer), i == 0 && source != ""; got != want {
				t.Errorf("%q: cAtRangeStart at character %d is %v", source, i, got)
			}
			if got, want := lexer.EOF(), i == len(values)-1; got != want {
				t.Errorf("%q: EOF at character %d is %v", source, i, got)
			}
			lexer.Advance(false)
		}
	}
}

func TestValidByToken(t *testing.T) {
	const count = 8
	reversed := []int{7, 6, 5, 4, 3, 2, 1, 0}
	for _, tc := range []struct {
		name          string
		mapping       []int
		externals     int
		enabled, want []int
	}{
		{"same order", nil, count, []int{0, 3, 7}, []int{0, 3, 7}},
		{"same order, empty row", nil, 0, nil, nil},
		{"same order, short row", nil, 4, []int{0, 3}, []int{0, 3}},
		{"same order, long row", nil, count + 1, []int{0, 8}, []int{0}},
		{"reversed", reversed, count, []int{0, 3}, []int{7, 4}},
		{"reversed, short row", reversed, 4, []int{0, 3}, []int{7, 4}},
		{"gaps and duplicates", []int{2, -1, 2, 0, count}, 6, []int{0, 1, 2, 3, 4, 5}, []int{0, 2}},
		{"no externals bound", []int{}, 3, []int{0, 1, 2}, nil},
	} {
		row := make([]bool, tc.externals)
		for _, external := range tc.enabled {
			row[external] = true
		}
		before := slices.Clone(row)
		want := make([]bool, count)
		for _, token := range tc.want {
			want[token] = true
		}
		if got := validByToken(row, tc.mapping, count); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", tc.name, got, want)
		}
		if !slices.Equal(row, before) {
			t.Errorf("%s: the grammar's row changed", tc.name)
		}
	}
	row := make([]bool, count)
	if n := testing.AllocsPerRun(100, func() { validByToken(row, nil, count) }); n != 0 {
		t.Errorf("the same order makes %v allocations", n)
	}
}

// TestScannerKeyOfTheIdentityMapping: a nil mapping and the identity list are the same configuration, so
// they have the same key. A certificate holds a checksum of the key: with another key for nil, every edit
// would be parsed from the start.
func TestScannerKeyOfTheIdentityMapping(t *testing.T) {
	symbols := []gotreesitter.Symbol{7, 8, 9}
	identity := scannerKey(symbols, []int{0, 1, 2})
	if got := scannerKey(symbols, nil); !bytes.Equal(got, identity) {
		t.Errorf("key of a nil mapping = %v, want the key of the identity list %v", got, identity)
	}
	for _, other := range [][]int{{0, 1}, {0, 1, -1}, {0, 1, 2, -1}, {1, 0, 2}} {
		if bytes.Equal(scannerKey(symbols, other), identity) {
			t.Errorf("mapping %v has the key of the identity list", other)
		}
	}
}
