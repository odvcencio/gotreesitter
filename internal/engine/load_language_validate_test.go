package engine

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	shippedLockPath = "grammars/languages.lock"
	shippedBlobDir  = "grammars/grammar_blobs"
)

// parseShippedLanguageLock parses the committed language inventory: every
// noncomment, nonblank line's first field is a grammar name.
func parseShippedLanguageLock(data []byte) ([]string, error) {
	var names []string
	seen := make(map[string]bool)
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name := strings.Fields(line)[0]
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
			return nil, fmt.Errorf("%s:%d: invalid grammar name %q", shippedLockPath, i+1, name)
		}
		if seen[name] {
			return nil, fmt.Errorf("%s:%d: duplicate grammar name %q in shipped inventory", shippedLockPath, i+1, name)
		}
		seen[name] = true
		names = append(names, name)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%s: shipped language inventory is empty", shippedLockPath)
	}
	return names, nil
}

// shippedBlobNames validates the shipped blob inventory independently of
// the blob directory contents: it reads grammars/languages.lock from fsys,
// derives the expected <name>.bin for every entry, and requires the blob
// directory to contain exactly that set (every expected blob readable, no
// unlisted .bin files). It never succeeds on an empty inventory.
func shippedBlobNames(fsys fs.FS) ([]string, error) {
	lockData, err := fs.ReadFile(fsys, shippedLockPath)
	if err != nil {
		return nil, fmt.Errorf("read shipped language inventory %s: %w", shippedLockPath, err)
	}
	names, err := parseShippedLanguageLock(lockData)
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(fsys, shippedBlobDir)
	if err != nil {
		return nil, fmt.Errorf("read shipped blob directory %s: %w", shippedBlobDir, err)
	}
	expected := make(map[string]bool, len(names))
	for _, name := range names {
		expected[name] = true
	}
	actual := make(map[string]bool)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if base, ok := strings.CutSuffix(e.Name(), ".bin"); ok {
			actual[base] = true
		}
	}
	var missing, unexpected []string
	for _, name := range names {
		if !actual[name] {
			missing = append(missing, name+".bin")
		}
	}
	for name := range actual {
		if !expected[name] {
			unexpected = append(unexpected, name+".bin")
		}
	}
	sort.Strings(missing)
	sort.Strings(unexpected)
	if len(missing) > 0 {
		return nil, fmt.Errorf("shipped blob inventory is missing expected blobs: %s", strings.Join(missing, ", "))
	}
	if len(unexpected) > 0 {
		return nil, fmt.Errorf("shipped blob directory contains unlisted blobs: %s", strings.Join(unexpected, ", "))
	}
	for _, name := range names {
		path := shippedBlobDir + "/" + name + ".bin"
		f, err := fsys.Open(path)
		if err != nil {
			return nil, fmt.Errorf("open expected shipped blob %s: %w", path, err)
		}
		if err := f.Close(); err != nil {
			return nil, fmt.Errorf("close expected shipped blob %s: %w", path, err)
		}
	}
	return names, nil
}

func TestValidateDecodedLanguageAcceptsAllShippedBlobs(t *testing.T) {
	names, err := shippedBlobNames(os.DirFS("../.."))
	if err != nil {
		t.Fatalf("shipped blob inventory: %v", err)
	}
	if len(names) == 0 {
		t.Fatal("shipped blob inventory is empty")
	}
	for _, name := range names {
		name := name
		t.Run(name+".bin", func(t *testing.T) {
			path := filepath.Join("../../grammars/grammar_blobs", name+".bin")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			lang, err := LoadLanguage(data)
			if err != nil {
				t.Fatalf("LoadLanguage(%s): %v", path, err)
			}
			if lang == nil {
				t.Fatalf("LoadLanguage(%s) returned a nil Language with no error", path)
			}
		})
	}
}

type failingOpenFS struct {
	base     fs.FS
	failPath string
}

func (f failingOpenFS) Open(name string) (fs.File, error) {
	if name == f.failPath {
		return nil, fmt.Errorf("controlled open failure for %s", name)
	}
	return f.base.Open(name)
}

func TestShippedBlobInventoryCompleteness(t *testing.T) {
	makeFS := func(lock string, blobs ...string) fstest.MapFS {
		m := fstest.MapFS{}
		if lock != "" {
			m[shippedLockPath] = &fstest.MapFile{Data: []byte(lock)}
		}
		for _, b := range blobs {
			m[shippedBlobDir+"/"+b] = &fstest.MapFile{Data: []byte{1}}
		}
		return m
	}
	lock2 := "# comment\ngo https://example.invalid/go abc123 src .go\nrust https://example.invalid/rust def456 src .rs\n"

	t.Run("complete inventory", func(t *testing.T) {
		names, err := shippedBlobNames(makeFS(lock2, "go.bin", "rust.bin"))
		if err != nil {
			t.Fatalf("shippedBlobNames: %v", err)
		}
		if len(names) != 2 || names[0] != "go" || names[1] != "rust" {
			t.Fatalf("names = %v, want [go rust]", names)
		}
	})
	t.Run("missing entry fails by name", func(t *testing.T) {
		lock := lock2 + "json https://example.invalid/json 789abc src .json\n"
		_, err := shippedBlobNames(makeFS(lock, "go.bin", "rust.bin"))
		if err == nil || !strings.Contains(err.Error(), "json.bin") {
			t.Fatalf("err = %v, want a missing json.bin failure", err)
		}
	})
	t.Run("zero fixtures fails", func(t *testing.T) {
		_, err := shippedBlobNames(makeFS("# only a comment\n\n"))
		if err == nil || !strings.Contains(err.Error(), "empty") {
			t.Fatalf("err = %v, want an empty inventory failure", err)
		}
	})
	t.Run("unreadable entry fails", func(t *testing.T) {
		fsys := failingOpenFS{base: makeFS(lock2, "go.bin", "rust.bin"), failPath: shippedBlobDir + "/rust.bin"}
		_, err := shippedBlobNames(fsys)
		if err == nil || !strings.Contains(err.Error(), "rust.bin") {
			t.Fatalf("err = %v, want an unreadable rust.bin failure", err)
		}
	})
	t.Run("duplicate inventory fails", func(t *testing.T) {
		lock := "go https://example.invalid/go abc123 src .go\ngo https://example.invalid/go abc123 src .go\n"
		_, err := shippedBlobNames(makeFS(lock, "go.bin"))
		if err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Fatalf("err = %v, want a duplicate inventory failure", err)
		}
	})
	t.Run("unexpected file fails", func(t *testing.T) {
		_, err := shippedBlobNames(makeFS(lock2, "go.bin", "rust.bin", "extra.bin"))
		if err == nil || !strings.Contains(err.Error(), "extra.bin") {
			t.Fatalf("err = %v, want an unlisted extra.bin failure", err)
		}
	})
	t.Run("missing lock file fails", func(t *testing.T) {
		_, err := shippedBlobNames(makeFS("", "go.bin"))
		if err == nil {
			t.Fatal("err = nil, want a missing lock file failure")
		}
	})
}

// A table that points outside another one is refused when it is loaded, not when
// a parse gets there.
func TestLoadLanguageRefusesBadTables(t *testing.T) {
	names := []string{"end", "a"}
	action := func(a ParseAction) []ParseActionEntry { return []ParseActionEntry{{Actions: []ParseAction{a}}} }
	good := func() *LanguageFields {
		return &LanguageFields{SymbolCount: 2, TokenCount: 1, StateCount: 2, SymbolNames: names, LexModes: make([]LexMode, 2),
			ParseTable: [][]uint16{{0}, {0}}}
	}
	load := func(f *LanguageFields) error {
		blob, err := EncodeLanguageBlob(NewLanguage(f))
		if err != nil {
			t.Fatal(err)
		}
		_, err = LoadLanguage(blob)
		return err
	}
	if err := load(good()); err != nil {
		t.Fatalf("the language without a bad table: %v", err)
	}
	for _, tc := range []struct {
		want  string
		spoil func(f *LanguageFields)
	}{
		{"reduce symbol 99 is outside SymbolCount 2", func(f *LanguageFields) {
			f.ParseActions = action(ParseAction{Type: ParseActionReduce, Symbol: 99})
		}},
		{"target state 999 is outside StateCount 2", func(f *LanguageFields) {
			f.ParseActions = action(ParseAction{Type: ParseActionShift, State: 999})
		}},
		{"action index 1 is outside ParseActions (len 0)", func(f *LanguageFields) { f.ParseTable[0][0] = 1 }},
		// The state has five groups, and the table ends after that number.
		{"SmallParseTable group header at offset 1 is truncated", func(f *LanguageFields) {
			f.ParseTable, f.SmallParseTableMap, f.SmallParseTable = f.ParseTable[:1], []uint32{0}, []uint16{5}
		}},
		// A program that writes a Language with encoding/gob or encoding/json leaves out the tables.
		{"0 rows of parse tables for 2 states", func(f *LanguageFields) { f.ParseTable = nil }},
		{"3 rows of parse tables for 2 states", func(f *LanguageFields) { f.ParseTable = make([][]uint16, 3) }},
		// Many states with one long row. A few hundred bytes of file would take gigabytes.
		{"the rows of the states hold more than 4000000 entries", func(f *LanguageFields) {
			f.StateCount, f.LexModes = 102, make([]LexMode, 102)
			f.SmallParseTableMap, f.SmallParseTable = make([]uint32, 100), append([]uint16{1, 0, 60000}, make([]uint16, 60000)...)
		}},
		{"the rows of the states hold more than 4000000 entries", func(f *LanguageFields) { // groups without a symbol
			f.StateCount, f.LexModes = 102, make([]LexMode, 102)
			f.SmallParseTableMap, f.SmallParseTable = make([]uint32, 100), append([]uint16{60000}, make([]uint16, 120000)...)
		}},
		{"NextState 42 is outside LexStates (len 1)", func(f *LanguageFields) {
			f.LexStates = []LexState{{Default: -1, EOF: -1, Transitions: []LexTransition{{Lo: 'a', Hi: 'a', NextState: 42}}}}
		}},
		{"exceeds the maximum ordinary symbol count", func(f *LanguageFields) { f.SymbolCount = maxSaneLanguageTableCount + 1 }},
		{"SymbolNames has 2 entries, shorter than SymbolCount 10", func(f *LanguageFields) { f.SymbolCount = 10 }},
		{"LargeStateGotos source state 99 is outside StateCount 2", func(f *LanguageFields) {
			f.LargeStateGotos = map[uint64]StateID{99 << 32: 0}
		}},
	} {
		f := good()
		tc.spoil(f)
		if err := load(f); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("LoadLanguage: %v, want an error with %q", err, tc.want)
		}
	}
}

func overrideMaxDecompressedBlobSizeForTest(t *testing.T, limit int64) {
	t.Helper()
	prevActive, prevLimit := setTestMaxDecompressedBlobSizeOverride(true, limit)
	t.Cleanup(func() { setTestMaxDecompressedBlobSizeOverride(prevActive, prevLimit) })
}

func TestReadAllGzipWithSizeHintEnforcesMaxDecompressedBlobSize(t *testing.T) {
	overrideMaxDecompressedBlobSizeForTest(t, 64)

	payload := bytes.Repeat([]byte{'x'}, 4096)
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	if _, err := gzw.Write(payload); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	compressed := buf.Bytes()

	gzr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gzr.Close()

	if _, err := readAllGzipWithSizeHint(gzr, compressed); !errors.Is(err, ErrDecompressedBlobTooLarge) {
		t.Fatalf("readAllGzipWithSizeHint error = %v, want ErrDecompressedBlobTooLarge", err)
	}
}

func TestReadAllGzipWithSizeHintEnforcesLimitWithoutTrustworthyHint(t *testing.T) {
	// A payload whose ISIZE trailer undercounts the real decompressed size
	// (mod 2^32 wraparound, or a hand-crafted lie) must still be bounded by
	// MaxDecompressedBlobSize via the fallback io.ReadAll path's LimitReader,
	// not just the ISIZE-preallocated fast path.
	overrideMaxDecompressedBlobSizeForTest(t, 64)

	payload := bytes.Repeat([]byte{'y'}, 4096)
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	if _, err := gzw.Write(payload); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	compressed := buf.Bytes()
	// Corrupt the last 4 bytes (ISIZE) so it looks huge, forcing the
	// preallocated fast path to bail out of ISIZE-trust and fall through to
	// io.ReadAll -- which must still be limited.
	compressed[len(compressed)-1] = 0x7f
	compressed[len(compressed)-2] = 0xff
	compressed[len(compressed)-3] = 0xff
	compressed[len(compressed)-4] = 0xff

	gzr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gzr.Close()

	if _, err := readAllGzipWithSizeHint(gzr, compressed); !errors.Is(err, ErrDecompressedBlobTooLarge) {
		t.Fatalf("readAllGzipWithSizeHint error = %v, want ErrDecompressedBlobTooLarge", err)
	}
}

func TestReadAllGzipWithSizeHintAllowsUnderLimit(t *testing.T) {
	overrideMaxDecompressedBlobSizeForTest(t, 1<<20)

	payload := []byte("small payload well under the limit")
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	if _, err := gzw.Write(payload); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	compressed := buf.Bytes()

	gzr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gzr.Close()

	got, err := readAllGzipWithSizeHint(gzr, compressed)
	if err != nil {
		t.Fatalf("readAllGzipWithSizeHint: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("readAllGzipWithSizeHint = %q, want %q", got, payload)
	}
}
