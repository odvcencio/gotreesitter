// Command repack_blobs converts shipped grammar blobs to the compact GTSV3
// structured wire format while verifying exact table-for-table equality and
// bind.ConfigHash invariance across every blob.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/engine"
)

type repackEntry struct {
	Path        string `json:"path"`
	Name        string `json:"name"`
	OldSHA256   string `json:"old_sha256"`
	NewSHA256   string `json:"new_sha256"`
	ConfigHash  string `json:"config_hash"`
	BeforeBytes int64  `json:"before_bytes"`
	AfterBytes  int64  `json:"after_bytes"`
}

type hashMapReport struct {
	TotalBeforeBytes int64             `json:"total_before_bytes"`
	TotalAfterBytes  int64             `json:"total_after_bytes"`
	Count            int               `json:"count"`
	OldToNew         map[string]string `json:"old_to_new"`
	Files            []repackEntry     `json:"files"`
}

func main() {
	blobsDir := flag.String("blobs-dir", "grammars/grammar_blobs", "directory containing *.bin grammar blobs")
	extra := flag.String("extra", "", "comma-separated extra .bin paths to repack")
	format := flag.String("format", "v3", "target blob format (v3 or v4)")
	usePigz := flag.Bool("pigz", true, "compress grammar payloads with deterministic single-threaded pigz -11")
	workers := flag.Int("workers", runtime.NumCPU(), "parallel worker count")
	hashMapOut := flag.String("hash-map-out", "", "optional output path for JSON old->new SHA-256 mapping")
	dryRun := flag.Bool("dry-run", false, "verify round-trip conversion without overwriting files")
	flag.Parse()

	if err := run(*blobsDir, *extra, *format, *usePigz, *workers, *hashMapOut, *dryRun); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(blobsDir, extra, format string, usePigz bool, workers int, hashMapOut string, dryRun bool) error {
	if format != "v3" && format != "v4" {
		return fmt.Errorf("unsupported -format %q (want v3 or v4)", format)
	}
	paths, err := collectBlobPaths(blobsDir, extra)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("no .bin files found")
	}
	if workers <= 0 {
		workers = 1
	}

	compressFn := makeCompressor(usePigz)
	results := make([]repackEntry, len(paths))
	errs := make([]error, len(paths))

	ch := make(chan int, len(paths))
	for i := range paths {
		ch <- i
	}
	close(ch)

	var wg sync.WaitGroup
	for w := 0; w < workers && w < len(paths); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range ch {
				res, err := repackFile(paths[idx], format, compressFn, dryRun)
				if err != nil {
					errs[idx] = fmt.Errorf("%s: %w", paths[idx], err)
					continue
				}
				results[idx] = res
			}
		}()
	}
	wg.Wait()

	var joined []error
	for _, err := range errs {
		if err != nil {
			joined = append(joined, err)
		}
	}
	if len(joined) > 0 {
		return errors.Join(joined...)
	}

	report := hashMapReport{
		Count:    len(results),
		OldToNew: make(map[string]string, len(results)),
		Files:    results,
	}
	for _, r := range results {
		report.TotalBeforeBytes += r.BeforeBytes
		report.TotalAfterBytes += r.AfterBytes
		if prev, dup := report.OldToNew[r.OldSHA256]; dup && prev != r.NewSHA256 {
			return fmt.Errorf("duplicate old sha256 %s mapped differently (%s vs %s)", r.OldSHA256, prev, r.NewSHA256)
		}
		report.OldToNew[r.OldSHA256] = r.NewSHA256
	}

	if hashMapOut != "" {
		raw, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal hash map: %w", err)
		}
		if err := os.WriteFile(hashMapOut, append(raw, '\n'), 0o644); err != nil {
			return fmt.Errorf("write hash map %s: %w", hashMapOut, err)
		}
	}

	deltaPct := 0.0
	if report.TotalBeforeBytes > 0 {
		deltaPct = 100.0 * float64(report.TotalAfterBytes-report.TotalBeforeBytes) / float64(report.TotalBeforeBytes)
	}
	fmt.Printf("repacked %d blobs: %d B (%.2f MiB) -> %d B (%.2f MiB) (%.1f%%)\n",
		report.Count,
		report.TotalBeforeBytes, float64(report.TotalBeforeBytes)/(1024*1024),
		report.TotalAfterBytes, float64(report.TotalAfterBytes)/(1024*1024),
		deltaPct,
	)
	return nil
}

func collectBlobPaths(blobsDir, extra string) ([]string, error) {
	seen := make(map[string]bool)
	var paths []string
	if blobsDir != "" {
		matches, err := filepath.Glob(filepath.Join(blobsDir, "*.bin"))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			clean := filepath.Clean(m)
			if !seen[clean] {
				seen[clean] = true
				paths = append(paths, clean)
			}
		}
	}
	if extra != "" {
		for _, part := range strings.Split(extra, ",") {
			p := filepath.Clean(strings.TrimSpace(part))
			if p == "." || p == "" {
				continue
			}
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func makeCompressor(usePigz bool) func([]byte) ([]byte, error) {
	if !usePigz {
		return nil
	}
	return func(raw []byte) ([]byte, error) {
		cmd := exec.Command("pigz", "-p", "1", "-11", "-n", "-c")
		cmd.Stdin = bytes.NewReader(raw)
		var out bytes.Buffer
		var errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("pigz -11 failed: %w: %s", err, strings.TrimSpace(errBuf.String()))
		}
		return out.Bytes(), nil
	}
}

func repackFile(path, format string, compressFn func([]byte) ([]byte, error), dryRun bool) (repackEntry, error) {
	if format != "v3" && format != "v4" {
		return repackEntry{}, fmt.Errorf("unsupported format %q (want v3 or v4)", format)
	}
	orig, err := os.ReadFile(path)
	if err != nil {
		return repackEntry{}, err
	}
	oldSum := sha256.Sum256(orig)

	origContent, err := engine.DecodeLanguageBlobContent(orig)
	if err != nil {
		return repackEntry{}, fmt.Errorf("decode content: %w", err)
	}
	origLoaded, err := gotreesitter.LoadLanguage(orig)
	if err != nil {
		return repackEntry{}, fmt.Errorf("load original: %w", err)
	}
	oldCfg, err := bind.ConfigHash(origLoaded)
	if err != nil {
		return repackEntry{}, fmt.Errorf("original config hash: %w", err)
	}

	info := origLoaded.BlobInfo()
	genVer := engine.DefaultBlobGeneratorVersion
	if info.HasHeader && info.GeneratorVersion != "" {
		genVer = info.GeneratorVersion
	}

	var newBytes []byte
	if format == "v4" {
		newBytes, err = engine.EncodeLanguageBlobV4WithCompressor(engine.NewLanguage(origContent), genVer, compressFn)
	} else {
		newBytes, err = engine.EncodeLanguageBlobWithCompressor(engine.NewLanguage(origContent), genVer, compressFn)
	}
	if err != nil {
		return repackEntry{}, fmt.Errorf("encode %s: %w", format, err)
	}

	newContent, err := engine.DecodeLanguageBlobContent(newBytes)
	if err != nil {
		return repackEntry{}, fmt.Errorf("decode %s content: %w", format, err)
	}
	if !reflect.DeepEqual(origContent, newContent) {
		return repackEntry{}, fmt.Errorf("table mismatch after %s round-trip", format)
	}

	newLoaded, err := gotreesitter.LoadLanguage(newBytes)
	if err != nil {
		return repackEntry{}, fmt.Errorf("load %s: %w", format, err)
	}
	newCfg, err := bind.ConfigHash(newLoaded)
	if err != nil {
		return repackEntry{}, fmt.Errorf("%s config hash: %w", format, err)
	}
	if newCfg != oldCfg {
		return repackEntry{}, fmt.Errorf("config hash changed: %x -> %x", oldCfg, newCfg)
	}
	if !reflect.DeepEqual(origLoaded.BlobInfo().GeneratorVersion, newLoaded.BlobInfo().GeneratorVersion) {
		if info.HasHeader && info.GeneratorVersion != "" {
			return repackEntry{}, fmt.Errorf("generator version changed: %q -> %q", info.GeneratorVersion, newLoaded.BlobInfo().GeneratorVersion)
		}
	}

	if !dryRun {
		if err := writeFileAtomic(path, newBytes); err != nil {
			return repackEntry{}, err
		}
	}

	newSum := sha256.Sum256(newBytes)
	return repackEntry{
		Path:        filepath.ToSlash(path),
		Name:        strings.TrimSuffix(filepath.Base(path), ".bin"),
		OldSHA256:   fmt.Sprintf("%x", oldSum),
		NewSHA256:   fmt.Sprintf("%x", newSum),
		ConfigHash:  fmt.Sprintf("%x", newCfg),
		BeforeBytes: int64(len(orig)),
		AfterBytes:  int64(len(newBytes)),
	}, nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".repack-blob-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
