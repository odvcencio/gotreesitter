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

// gobGzipBlob gob-encodes v and gzip-compresses the result, mirroring the
// legacy (unenveloped) blob format LoadLanguage must keep accepting.
func gobGzipBlob(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	if err := encodeGobTestValue(gzw, v); err != nil {
		t.Fatalf("gob encode: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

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

func TestValidateDecodedLanguageRejectsOutOfRangeReduceSymbol(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "evil_reduce_symbol",
		SymbolCount:  3,
		TokenCount:   1,
		SymbolNames:  []string{"end", "a", "b"},
		ParseActions: []ParseActionEntry{
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 99}}},
		},
	})
	blob := gobGzipBlob(t, lang)
	if _, err := LoadLanguage(blob); err == nil {
		t.Fatal("LoadLanguage accepted a reduce action whose symbol is outside SymbolCount")
	}
}

func TestValidateDecodedLanguageRejectsOutOfRangeShiftState(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "evil_shift_state",
		SymbolCount:  2,
		TokenCount:   1,
		StateCount:   2,
		SymbolNames:  []string{"end", "a"},
		ParseActions: []ParseActionEntry{
			{Actions: []ParseAction{{Type: ParseActionShift, State: 999}}},
		},
	})
	blob := gobGzipBlob(t, lang)
	if _, err := LoadLanguage(blob); err == nil {
		t.Fatal("LoadLanguage accepted a shift action whose target state is outside StateCount")
	}
}

func TestValidateDecodedLanguageRejectsOutOfRangeParseTableCell(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "evil_parse_table_cell",
		SymbolCount:  2,
		TokenCount:   1,
		StateCount:   1,
		SymbolNames:  []string{"end", "a"},
		// Column 0 is the terminal "end"; the value 1 must index into
		// ParseActions, which is empty here.
		ParseTable: [][]uint16{{1}},
	})
	blob := gobGzipBlob(t, lang)
	if _, err := LoadLanguage(blob); err == nil {
		t.Fatal("LoadLanguage accepted a parse table cell whose action index is outside ParseActions")
	}
}

func TestValidateDecodedLanguageRejectsTruncatedSmallParseTable(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName:       "evil_small_parse_table",
		SymbolCount:        2,
		TokenCount:         1,
		StateCount:         1,
		SymbolNames:        []string{"end", "a"},
		SmallParseTableMap: []uint32{0},
		// A group header claims 5 group entries but the table is empty
		// after the header, so decoding it would run off the end.
		SmallParseTable: []uint16{5},
	})
	blob := gobGzipBlob(t, lang)
	if _, err := LoadLanguage(blob); err == nil {
		t.Fatal("LoadLanguage accepted a truncated SmallParseTable group")
	}
}

func TestValidateDecodedLanguageRejectsOutOfRangeLexTransition(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "evil_lex_transition",
		SymbolCount:  1,
		SymbolNames:  []string{"end"},
		LexStates: []LexState{
			{Default: -1, EOF: -1, Transitions: []LexTransition{{Lo: 'a', Hi: 'a', NextState: 42}}},
		},
	})
	blob := gobGzipBlob(t, lang)
	if _, err := LoadLanguage(blob); err == nil {
		t.Fatal("LoadLanguage accepted a lex transition whose NextState is outside LexStates")
	}
}

func TestValidateDecodedLanguageRejectsInsaneCount(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "evil_symbol_count",
		SymbolCount:  maxSaneLanguageTableCount + 1,
	})
	blob := gobGzipBlob(t, lang)
	if _, err := LoadLanguage(blob); err == nil {
		t.Fatal("LoadLanguage accepted a SymbolCount far beyond any real grammar")
	}
}

func TestValidateDecodedLanguageRejectsShortSymbolNames(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "evil_short_symbol_names",
		SymbolCount:  10,
		SymbolNames:  []string{"end", "a"},
	})
	blob := gobGzipBlob(t, lang)
	if _, err := LoadLanguage(blob); err == nil {
		t.Fatal("LoadLanguage accepted SymbolNames shorter than SymbolCount")
	}
}

// TestValidateDecodedLanguageRejectsOutOfRangeLargeStateGoto covers a blob
// whose LargeStateGotos trailer (see large_state_gotos_trailer.go) restores
// an entry outside StateCount. Unlike the other validation tests in this
// file, this one must go through EncodeLanguageBlob rather than
// gobGzipBlob: LargeStateGotos is only ever carried through the trailer
// mechanism when non-empty (see EncodeLanguageBlobWithGenerator), so a plain
// gob-encoded blob would never exercise the code path where LoadLanguage
// restores the trailer before validating it.
func TestValidateDecodedLanguageRejectsOutOfRangeLargeStateGoto(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "evil_large_state_goto",
		SymbolCount:  2,
		TokenCount:   1,
		StateCount:   2,
		SymbolNames:  []string{"end", "a"},
		LargeStateGotos: map[uint64]StateID{
			(uint64(99) << 32): 0, // source state 99 is outside StateCount (2)
		},
	})
	blob, err := EncodeLanguageBlob(lang)
	if err != nil {
		t.Fatalf("EncodeLanguageBlob: %v", err)
	}
	if _, err := LoadLanguage(blob); err == nil {
		t.Fatal("LoadLanguage accepted a LargeStateGotos trailer entry whose source state is outside StateCount")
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

	if _, err := ReadAllGzipWithSizeHint(gzr, compressed); !errors.Is(err, ErrDecompressedBlobTooLarge) {
		t.Fatalf("ReadAllGzipWithSizeHint error = %v, want ErrDecompressedBlobTooLarge", err)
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

	if _, err := ReadAllGzipWithSizeHint(gzr, compressed); !errors.Is(err, ErrDecompressedBlobTooLarge) {
		t.Fatalf("ReadAllGzipWithSizeHint error = %v, want ErrDecompressedBlobTooLarge", err)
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

	got, err := ReadAllGzipWithSizeHint(gzr, compressed)
	if err != nil {
		t.Fatalf("ReadAllGzipWithSizeHint: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("ReadAllGzipWithSizeHint = %q, want %q", got, payload)
	}
}
