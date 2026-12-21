package main

import (
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/grep"
)

type grepJSONMatch struct {
	File      string `json:"file,omitempty"`
	Start     string `json:"start"`
	End       string `json:"end"`
	StartByte uint32 `json:"start_byte"`
	EndByte   uint32 `json:"end_byte"`
	Text      string `json:"text"`
}

var skipWalkDirs = map[string]bool{
	".git":         true,
	".hg":          true,
	".svn":         true,
	"node_modules": true,
	"vendor":       true,
}

func expandGrepFiles(paths []string, langName, blobPath string) ([]string, error) {
	var targetLang string
	if langName != "" {
		entry := grammars.DetectLanguageByName(langName)
		if entry == nil {
			return nil, fmt.Errorf("unknown language %q (see: gotreesitter languages)", langName)
		}
		targetLang = entry.Name
	}

	var out []string
	for _, root := range paths {
		if root == "-" {
			out = append(out, root)
			continue
		}
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			out = append(out, root)
			continue
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if path != root && skipWalkDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if blobPath != "" {
				out = append(out, path)
				return nil
			}
			detected := grammars.DetectLanguage(path)
			if detected == nil {
				return nil
			}
			if targetLang != "" && detected.Name != targetLang {
				return nil
			}
			out = append(out, path)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// grep matches a code pattern ($NAME, $$$ARGS, $_ are metavariables) in each
// file or directory. With -r it rewrites matches: -w writes files in place,
// otherwise it prints the rewritten text of the one file.
func (c *cli) grep(args []string) int {
	fsFlags := c.flags("grep")
	lang := fsFlags.String("l", "", "language name (default: detect from each file)")
	blob := fsFlags.String("blob", "", "path to a compiled .bin grammar blob")
	repl := fsFlags.String("r", "", "replacement template; may use the pattern's metavariables")
	write := fsFlags.Bool("w", false, "with -r, write changes to the files")
	asJSON := fsFlags.Bool("json", false, "print matches as JSON")
	if code, stop := parseFlags(fsFlags, args); stop {
		return code
	}
	if *lang != "" && *blob != "" {
		return c.fail("specify only one of -l or -blob")
	}
	if fsFlags.NArg() < 2 {
		return c.fail("grep needs a pattern and at least one file or directory")
	}
	pattern, rawPaths := fsFlags.Arg(0), fsFlags.Args()[1:]
	rewrite := false
	fsFlags.Visit(func(f *flag.Flag) { rewrite = rewrite || f.Name == "r" })
	if *write && !rewrite {
		return c.fail("grep -w requires -r")
	}
	if rewrite && *asJSON {
		return c.fail("grep -r cannot be combined with -json")
	}

	var blobLang *gotreesitter.Language
	if *blob != "" {
		var err error
		blobLang, _, err = loadLanguageFromBlob(*blob)
		if err != nil {
			return c.fail("%v", err)
		}
	}

	files, err := expandGrepFiles(rawPaths, *lang, *blob)
	if err != nil {
		return c.fail("%v", err)
	}
	if rewrite && !*write && len(files) != 1 {
		return c.fail("grep -r without -w takes exactly one file")
	}

	if rewrite && *write {
		for _, f := range files {
			if f == "-" {
				return c.fail("grep -w cannot be combined with - (stdin): there is no file to write")
			}
		}
	}

	var jsonMatches []grepJSONMatch
	writeFailed := false
	for _, file := range files {
		var (
			text []byte
			tl   *gotreesitter.Language
		)
		if blobLang != nil {
			var err error
			if file == "-" {
				text, err = io.ReadAll(c.stdin)
			} else {
				text, err = os.ReadFile(file)
			}
			if err != nil {
				return c.fail("%v", err)
			}
			tl = blobLang
		} else {
			in, err := c.load(file, *lang)
			if err != nil {
				return c.fail("%v", err)
			}
			text = in.text
			tl = in.language()
		}
		if !rewrite {
			results, err := grep.Match(tl, pattern, text)
			if err != nil {
				return c.parseFailure(file, err)
			}
			for _, r := range results {
				startLine, startCol := lineCol(text, r.StartByte)
				if *asJSON {
					endLine, endCol := lineCol(text, r.EndByte)
					jsonMatches = append(jsonMatches, grepJSONMatch{
						File:      file,
						Start:     fmt.Sprintf("%d:%d", startLine, startCol),
						End:       fmt.Sprintf("%d:%d", endLine, endCol),
						StartByte: r.StartByte,
						EndByte:   r.EndByte,
						Text:      string(text[r.StartByte:r.EndByte]),
					})
				} else {
					fmt.Fprintf(c.stdout, "%s:%d:%d: %s\n", file, startLine, startCol, snippet(string(text[r.StartByte:r.EndByte])))
				}
			}
			grep.ReleaseResults(results)
			continue
		}
		res, err := grep.Replace(tl, pattern, *repl, text)
		if err != nil {
			return c.parseFailure(file, err)
		}
		for _, d := range res.Diagnostics {
			fmt.Fprintf(c.stderr, "%s: %s\n", file, d.Message)
		}
		out := grep.ApplyEdits(text, res.Edits)
		if !*write {
			if _, err := c.stdout.Write(out); err != nil {
				return c.fail("write stdout: %v", err)
			}
		} else if len(res.Edits) == 0 {
			// Nothing to rewrite: leave the file untouched.
			continue
		} else if err := writeFileAtomic(file, out); err != nil {
			fmt.Fprintf(c.stderr, "gotreesitter grep: write %s: %v\n", file, err)
			writeFailed = true
		} else {
			fmt.Fprintf(c.stdout, "%s: %d replacement(s)\n", file, len(res.Edits))
		}
	}
	if !rewrite && *asJSON {
		if jsonMatches == nil {
			jsonMatches = []grepJSONMatch{}
		}
		if code := c.emitJSON(jsonMatches); code != 0 && !writeFailed {
			return code
		}
	}
	if writeFailed {
		return 1
	}
	return 0
}

func writeFileAtomic(path string, data []byte) error {
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		// Verify existing file writability without truncating before creating a temp file.
		f, openErr := os.OpenFile(path, os.O_WRONLY, 0)
		if openErr != nil {
			return openErr
		}
		_ = f.Close()
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".gotreesitter-grep-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// lineCol converts a byte offset to a 1-based line and column.
func lineCol(src []byte, off uint32) (line, col int) {
	line, col = 1, 1
	for _, b := range src[:off] {
		if b == '\n' {
			line, col = line+1, 1
		} else {
			col++
		}
	}
	return line, col
}
