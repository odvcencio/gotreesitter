package realcorpus

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func writeWitnesses(t *testing.T, root, lang, commit string, inputs map[string]string, padding int) string {
	m := ExtractedManifest{Language: lang, Recipe: lang, Commit: commit}
	for src, body := range inputs {
		out := fmt.Sprintf(".gts-extracted/%s/%d.%s", lang, len(m.Snippets), lang)
		sourceWrite(t, filepath.Join(root, out), body)
		m.Snippets = append(m.Snippets, ExtractedSnippet{SourcePath: src, OutputPath: out, Bytes: len(body), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body)))})
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".gts-extracted", lang, "manifest.json")
	sourceWrite(t, path, string(data)+strings.Repeat(" ", padding))
	return path
}

func TestLargeWitnessManifest(t *testing.T) {
	root, _, _ := makeSourceRepo(t)
	sourceWrite(t, filepath.Join(root, "src.c"), "/* hello extracted comment */\n")
	commit := sourceCommitAll(t, root, "add src")
	path := writeWitnesses(t, root, "comment", commit, map[string]string{"src.c": "hello extracted comment\n"}, 16<<20)
	if n, _, bad := ValidateExtractedWitnesses(root, "comment", commit, commit, nil); n != 1 || bad {
		t.Errorf("count=%d invalid=%v", n, bad)
	}
	sourceWrite(t, path, "{")
	if _, _, bad := ValidateExtractedWitnesses(root, "comment", commit, commit, nil); !bad {
		t.Error("accepted corrupt manifest")
	}
}

func TestGitWitnessCalls(t *testing.T) {
	original := gitOutput
	defer func() { gitOutput = original }()
	calls := func(n int) int {
		root, _, head := makeSourceRepo(t)
		inputs := map[string]string{"git-log:" + head: "seed\n"}
		for i := 1; i < n; i++ {
			msg := fmt.Sprintf("commit %d", i)
			sourceWrite(t, filepath.Join(root, "file"), msg)
			head = sourceCommitAll(t, root, msg)
			inputs["git-log:"+head] = msg + "\n"
		}
		writeWitnesses(t, root, "gitcommit", head, inputs, 0)
		count := 0
		gitOutput = func(root string, args ...string) (string, error) { count++; return original(root, args...) }
		got, _, invalid := ValidateExtractedWitnesses(root, "gitcommit", head, head, nil)
		if got != n || invalid {
			t.Fatalf("got %d invalid=%v", got, invalid)
		}
		return count
	}
	if a, b := calls(3), calls(50); a == 0 || a != b {
		t.Fatalf("git calls %d vs %d", a, b)
	}
}

func TestUnrelatedWitness(t *testing.T) {
	root, _, _ := makeSourceRepo(t)
	for _, path := range []string{"README", "src.c"} {
		sourceWrite(t, filepath.Join(root, path), "/* authentic comment */\n")
		head := sourceCommitAll(t, root, "source "+path)
		writeWitnesses(t, root, "comment", head, map[string]string{path: "unrelated snippet\n"}, 0)
		if n, _, invalid := ValidateExtractedWitnesses(root, "comment", head, head, nil); n != 0 || !invalid {
			t.Errorf("%s count=%d invalid=%v", path, n, invalid)
		}
	}
}
