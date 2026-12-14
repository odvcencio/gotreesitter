package realcorpus

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestDecodeWitnessManifestByteBudget(t *testing.T) {
	oldBase, oldPerSnippet := witnessManifestBaseBytes, witnessManifestSnippetBytes
	defer func() { witnessManifestBaseBytes, witnessManifestSnippetBytes = oldBase, oldPerSnippet }()
	witnessManifestBaseBytes, witnessManifestSnippetBytes = 1<<10, 1<<10 // budget 2 KiB at limit=1

	build := func(repoPath string) string {
		return `{"language":"comment","recipe":"comment","commit":"` + strings.Repeat("b", 40) +
			`","repo_path":"` + repoPath +
			`","snippets":[{"source_path":"src.c","output_path":".gts-extracted/comment/0.comment","sha256":"` +
			strings.Repeat("0", 64) + `","bytes":3}]}`
	}
	if _, ok := decodeWitnessManifest(strings.NewReader(build(strings.Repeat("a", 8))), 1); !ok {
		t.Fatal("rejected small manifest under lowered budget")
	}
	if _, ok := decodeWitnessManifest(strings.NewReader(build(strings.Repeat("a", 2<<20))), 1); ok {
		t.Fatal("accepted 2MiB repo_path over lowered byte budget")
	}
}

func TestDecodeWitnessManifestRejectsTrailingDataPastBudget(t *testing.T) {
	oldBase, oldPerSnippet := witnessManifestBaseBytes, witnessManifestSnippetBytes
	defer func() { witnessManifestBaseBytes, witnessManifestSnippetBytes = oldBase, oldPerSnippet }()
	witnessManifestBaseBytes, witnessManifestSnippetBytes = 1<<10, 1<<10 // budget 2 KiB at limit=1

	valid := `{"language":"comment","recipe":"comment","commit":"` + strings.Repeat("b", 40) +
		`","repo_path":"` + strings.Repeat("a", 8) +
		`","snippets":[{"source_path":"src.c","output_path":".gts-extracted/comment/0.comment","sha256":"` +
		strings.Repeat("0", 64) + `","bytes":3}]}`

	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"trailing garbage within budget", valid + " garbage", false},
		{"trailing garbage past budget", valid + strings.Repeat(" ", 4096) + "garbage", false},
		{"second value past budget", valid + strings.Repeat(" ", 4096) + "{}", false},
		{"whitespace-only tail past budget is accepted", valid + strings.Repeat(" ", 4096), true},
	}
	for _, tc := range tests {
		if _, ok := decodeWitnessManifest(strings.NewReader(tc.in), 1); ok != tc.want {
			t.Errorf("%s: ok=%v, want %v", tc.name, ok, tc.want)
		}
	}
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
	original := openGitLogStream
	defer func() { openGitLogStream = original }()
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
		openGitLogStream = func(repo, commit string) (gitLogStream, error) { count++; return original(repo, commit) }
		got, _, invalid := ValidateExtractedWitnesses(root, "gitcommit", head, head, nil)
		if got != n || invalid {
			t.Fatalf("got %d invalid=%v", got, invalid)
		}
		return count
	}
	if a, b := calls(3), calls(50); a != 1 || b != 1 {
		t.Fatalf("git log stream starts %d vs %d, want exactly 1 each", a, b)
	}
}

type fakeGitLogStream struct{ r *io.PipeReader }

func (f *fakeGitLogStream) Read(p []byte) (int, error) { return f.r.Read(p) }
func (f *fakeGitLogStream) Wait() error                { return nil }
func (f *fakeGitLogStream) Kill()                      { _ = f.r.Close() }

func TestForEachGitCommitSnippetEmitsBeforeEOF(t *testing.T) {
	pr, pw := io.Pipe()
	allowSecond := make(chan struct{})
	hashA := strings.Repeat("a", 40)
	hashB := strings.Repeat("b", 40)
	hashC := strings.Repeat("c", 40)
	writerDone := make(chan error, 1)
	go func() {
		write := func(s string) error {
			_, err := io.WriteString(pw, s)
			return err
		}
		if err := write(hashA + "\x00first message\x00"); err != nil {
			writerDone <- err
			return
		}
		<-allowSecond
		if err := write(hashB + "\x00second message\x00"); err != nil {
			writerDone <- err
			return
		}
		if err := write(hashC + "\x00ab\x00"); err != nil {
			writerDone <- err
			return
		}
		writerDone <- pw.Close()
	}()

	original := openGitLogStream
	defer func() { openGitLogStream = original }()
	openGitLogStream = func(repo, commit string) (gitLogStream, error) {
		return &fakeGitLogStream{r: pr}, nil
	}

	emits := make(chan Snippet, 10)
	done := make(chan error, 1)
	go func() {
		done <- forEachGitCommitSnippet("repo", hashA, func(snip Snippet) error {
			emits <- snip
			return nil
		})
	}()

	recv := func() Snippet {
		select {
		case snip := <-emits:
			return snip
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for emit before EOF")
			return Snippet{}
		}
	}
	first := recv()
	if first.SourcePath != "git-log:"+hashA || first.SourceID != hashA || string(first.Content) != "first message" {
		t.Fatalf("first emit = %+v content %q", first, first.Content)
	}
	close(allowSecond)
	second := recv()
	if second.SourcePath != "git-log:"+hashB || second.SourceID != hashB || string(second.Content) != "second message" {
		t.Fatalf("second emit = %+v content %q", second, second.Content)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("forEachGitCommitSnippet: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for forEachGitCommitSnippet to finish")
	}
	select {
	case err := <-writerDone:
		if err != nil {
			t.Fatalf("writer: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for writer")
	}
	select {
	case snip := <-emits:
		t.Fatalf("unexpected emit for short body: %+v", snip)
	default:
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
