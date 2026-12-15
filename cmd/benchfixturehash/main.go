// Command benchfixturehash generates or verifies the pinned fixture digests.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

type generatedRow struct {
	Language      string `json:"language"`
	TargetBytes   int    `json:"target_bytes"`
	SourceBytes   int    `json:"source_bytes"`
	SHA256        string `json:"sha256"`
	SessionSHA256 string `json:"session_sha256,omitempty"`
}

type generatedManifest struct {
	Schema  string         `json:"schema"`
	Seed    uint32         `json:"seed"`
	Steps   int            `json:"steps"`
	Entries []generatedRow `json:"entries"`
}

type realEntry struct {
	Language      string `json:"language"`
	Role          string `json:"role"`
	SHA256        string `json:"sha256"`
	SessionSHA256 string `json:"session_sha256,omitempty"`
	CommittedPath string `json:"committed_path"`
	SourceKey     string `json:"source_key"`
	SourcePath    string `json:"path"`
}

type realManifest struct {
	Entries []realEntry `json:"entries"`
}

func main() {
	write := flag.Bool("write", false, "write the reviewed digest files")
	externalRoot := flag.String("external-root", "", "verified checkout root for manifest-only source samples")
	flag.Parse()
	if err := run(*write, *externalRoot); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(write bool, externalRoot string) error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	path := filepath.Join(root, "internal", "benchfixtures")
	manifest := generatedManifest{Schema: "benchfixture-generated-v1", Seed: benchfixtures.EditSessionSeed, Steps: benchfixtures.EditSessionSteps}
	for _, language := range benchfixtures.GeneratedLanguages() {
		for _, size := range []int{32 << 10, 137 << 10, 1 << 20} {
			source, _, err := benchfixtures.GeneratedSource(language, size)
			if err != nil {
				return err
			}
			row := generatedRow{Language: language, TargetBytes: size, SourceBytes: len(source), SHA256: fmt.Sprintf("%x", sha256.Sum256(source))}
			if size == 137<<10 {
				row.SessionSHA256 = benchfixtures.EditingSessionSHA256(source)
			}
			manifest.Entries = append(manifest.Entries, row)
		}
	}
	if err := checkJSON(filepath.Join(path, "generated.json"), manifest, write); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(path, "real_corpus.json"))
	if err != nil {
		return err
	}
	var real realManifest
	if err := json.Unmarshal(data, &real); err != nil {
		return err
	}
	count := 0
	seen, err := sampleLanguageSet(real.Entries)
	if err != nil {
		return err
	}
	for i := range real.Entries {
		row := &real.Entries[i]
		if row.Role != "sample" {
			continue
		}
		var sourcePath string
		if row.CommittedPath != "" {
			sourcePath = filepath.Join(path, row.CommittedPath)
			count++
		} else if externalRoot != "" {
			sourcePath = filepath.Join(externalRoot, row.SourceKey, row.SourcePath)
		} else if write {
			return fmt.Errorf("--write needs --external-root to pin %s", row.Language)
		} else {
			if decoded, err := hex.DecodeString(row.SessionSHA256); err != nil || len(decoded) != 32 {
				return fmt.Errorf("%s has no pinned editing session", row.Language)
			}
			continue
		}
		source, err := os.ReadFile(sourcePath)
		if err != nil {
			return err
		}
		if fmt.Sprintf("%x", sha256.Sum256(source)) != row.SHA256 {
			return fmt.Errorf("%s sample digest changed", row.Language)
		}
		row.SessionSHA256 = benchfixtures.EditingSessionSHA256(source)
	}
	if count != 204 || len(seen) != 206 {
		return fmt.Errorf("sample coverage=%d committed, %d total; want 204 and 206", count, len(seen))
	}
	if write {
		var raw map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		if err := applySessionHashes(raw, real.Entries); err != nil {
			return err
		}
		return checkJSON(filepath.Join(path, "real_corpus.json"), raw, true)
	}
	var stored map[string]any
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	return verifySessionHashes(stored, real.Entries, externalRoot != "")
}

// sampleLanguageSet returns the set of sample languages, rejecting
// duplicates so coverage counts cannot silently collapse two rows
// for the same language into one.
func sampleLanguageSet(entries []realEntry) (map[string]bool, error) {
	seen := map[string]bool{}
	for _, row := range entries {
		if row.Role != "sample" {
			continue
		}
		if seen[row.Language] {
			return nil, fmt.Errorf("duplicate sample language %q", row.Language)
		}
		seen[row.Language] = true
	}
	return seen, nil
}

func entriesArray(raw map[string]any) ([]any, error) {
	value, ok := raw["entries"]
	if !ok {
		return nil, fmt.Errorf("entries is missing")
	}
	entries, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("entries is not an array")
	}
	return entries, nil
}

func applySessionHashes(raw map[string]any, entries []realEntry) error {
	rawEntries, err := entriesArray(raw)
	if err != nil {
		return err
	}
	for i, row := range entries {
		if row.Role != "sample" {
			continue
		}
		if i >= len(rawEntries) {
			return fmt.Errorf("entries[%d] is out of range", i)
		}
		entry, ok := rawEntries[i].(map[string]any)
		if !ok {
			return fmt.Errorf("entries[%d] is not an object", i)
		}
		entry["session_sha256"] = row.SessionSHA256
	}
	return nil
}

func verifySessionHashes(stored map[string]any, calculated []realEntry, hasExternalRoot bool) error {
	rawEntries, err := entriesArray(stored)
	if err != nil {
		return err
	}
	for idx, item := range rawEntries {
		row, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("entries[%d] is not an object", idx)
		}
		committedPath, _ := row["committed_path"].(string)
		if row["role"] != "sample" || (committedPath == "" && !hasExternalRoot) {
			continue
		}
		language, ok := row["language"].(string)
		if !ok {
			return fmt.Errorf("entries[%d].language is missing or not a string", idx)
		}
		for _, entry := range calculated {
			if entry.Language == language && entry.Role == "sample" && row["session_sha256"] != entry.SessionSHA256 {
				return fmt.Errorf("%s editing session digest changed", language)
			}
		}
	}
	return nil
}

func checkJSON(path string, value any, write bool) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if write {
		tmp, err := os.CreateTemp(filepath.Dir(path), ".benchfixturehash-*")
		if err != nil {
			return err
		}
		tmpName := tmp.Name()
		removeTemp := func() {
			_ = os.Remove(tmpName)
		}
		if _, err := tmp.Write(data); err != nil {
			_ = tmp.Close()
			removeTemp()
			return err
		}
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			removeTemp()
			return err
		}
		if err := tmp.Close(); err != nil {
			removeTemp()
			return err
		}
		if err := os.Chmod(tmpName, 0o644); err != nil {
			removeTemp()
			return err
		}
		if err := os.Rename(tmpName, path); err != nil {
			removeTemp()
			return err
		}
		return nil
	}
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if string(old) != string(data) {
		return fmt.Errorf("%s changed; regenerate with go run ./cmd/benchfixturehash --write and review the diff", path)
	}
	return nil
}
