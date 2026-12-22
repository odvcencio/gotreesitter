package engine

import (
	"os"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// TestCoreParserPoolMissKeepsTheVerdict: a garbage collection may empty the pool of core
// parsers at any time, so the next edit has to make a parser. The tables of the language
// were checked when it was bound, and that parser must not check them again: for C++ and
// SQL the check takes about a millisecond.
func TestCoreParserPoolMissKeepsTheVerdict(t *testing.T) {
	for _, stream := range []bool{false, true} {
		blob, err := os.ReadFile("../../grammars/grammar_blobs/json.bin")
		if err != nil {
			t.Fatal(err)
		}
		lang, err := LoadLanguage(blob)
		if err != nil {
			t.Fatal(err)
		}
		st := ccoreTestState(lang)
		if stream { // a hand-built language without lex modes gets tables for a token source
			st.base.LexModes = nil
		}
		if err := st.checkBind(lang, stream); err != nil {
			t.Fatal(err)
		}
		tables, get := st.base, st.get
		if stream {
			tables, get = st.streamBase, st.getForStream
		}
		if tables == nil {
			t.Fatal("no tables for a token source")
		}
		CcoreTestDrainPool(lang)
		tables.SmallBase = -1 // a second check would refuse this
		if _, err := ccore.NewParser(ccore.Config{Tables: tables}); err == nil {
			t.Fatal("the spoiled tables pass a check")
		}
		if _, err := get(lang); err != nil {
			t.Errorf("token source %v: the parser made after a pool miss checked the tables again: %v", stream, err)
		}
	}
}
