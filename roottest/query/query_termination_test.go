package query_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

const queryTerminationHelperEnv = "GOTREESITTER_QUERY_TERMINATION_HELPER_A3"

// TestPublicNullableSiblingRepeatTerminates covers A3-01 on the public
// query path: a grouped sequence of optional siblings repeated with '+'
// (after a preceding pattern) must be rejected with a source-located error
// instead of hanging during lazy initialization on first use. The witness
// runs in a subprocess guarded by a hard timeout so a hang on unfixed code
// cannot retain a spinning goroutine in the test process.
func TestPublicNullableSiblingRepeatTerminates(t *testing.T) {
	if os.Getenv(queryTerminationHelperEnv) == "1" {
		runPublicNullableSiblingRepeatWitness(t)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0],
		"-test.run=^TestPublicNullableSiblingRepeatTerminates$",
		"-test.count=1",
		"-test.v",
		"-test.timeout=20s",
	)
	cmd.Env = append(os.Environ(), queryTerminationHelperEnv+"=1")
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("public nullable sibling repeat witness timed out after 15s\n%s", out)
	}
	if err != nil {
		t.Fatalf("public nullable sibling repeat witness failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: TestPublicNullableSiblingRepeatTerminates") {
		t.Fatalf("public nullable sibling repeat witness did not pass\n%s", out)
	}
}

func runPublicNullableSiblingRepeatWitness(t *testing.T) {
	t.Helper()
	lang := grammars.JsonLanguage()

	// The unsupported nullable repetition itself.
	source := "(number)\n((number)? (string)?)+"
	plusPos := strings.Index(source, "+")
	q, err := gotreesitter.NewQuery(source, lang)
	if err == nil {
		// Unfixed code accepts the query and hangs when the first cursor
		// result is requested; exercise that path so the subprocess
		// timeout in the parent bounds it. Empty input and `1` (no
		// trailing newline) are both witnesses.
		for _, input := range []string{"", "1"} {
			tree, perr := gotreesitter.NewParser(lang).Parse([]byte(input))
			if perr != nil {
				t.Fatalf("parse %q: %v", input, perr)
			}
			cur := q.Exec(tree.RootNode(), lang, []byte(input))
			for {
				if _, ok := cur.NextMatch(); !ok {
					break
				}
			}
			tree.Release()
		}
		t.Fatalf("NewQuery(nullable sibling repeat) unexpectedly succeeded")
	}
	wantPosition := fmt.Sprintf("position %d", plusPos)
	if !strings.Contains(err.Error(), wantPosition) {
		t.Fatalf("NewQuery(nullable sibling repeat) error = %q, want it to contain %q", err.Error(), wantPosition)
	}

	// Controls: consuming repetition, an ordinary optional sibling with
	// no repetition, and a consuming alternation must still compile and
	// terminate on both inputs.
	controls := []string{
		"((number) (string)?)+",
		"((number)? (string)?)",
		"[(number) (string)] @v",
	}
	for _, control := range controls {
		cq, err := gotreesitter.NewQuery(control, lang)
		if err != nil {
			t.Fatalf("NewQuery(%q) error = %v, want success", control, err)
		}
		for _, input := range []string{"", "1"} {
			tree, perr := gotreesitter.NewParser(lang).Parse([]byte(input))
			if perr != nil {
				t.Fatalf("parse %q for %q: %v", input, control, perr)
			}
			cur := cq.Exec(tree.RootNode(), lang, []byte(input))
			for {
				if _, ok := cur.NextMatch(); !ok {
					break
				}
			}
			tree.Release()
		}
	}
}

// publicTerminationWitnessChild runs the calling top-level test again in a child
// process under a hard timeout and reports whether the caller is that
// child. A cursor that never returns then kills the child instead of
// leaving a goroutine spinning in the test process. The parent fails when
// the child times out, fails, or does not report the test as passed.
func publicTerminationWitnessChild(t *testing.T) bool {
	t.Helper()
	if os.Getenv(queryTerminationHelperEnv) == "1" {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v", "-test.timeout=40s")
	cmd.Env = append(os.Environ(), queryTerminationHelperEnv+"=1")
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("%s: child process timed out after 30s\n%s", t.Name(), out)
	}
	if err != nil {
		t.Fatalf("%s: child process failed: %v\n%s", t.Name(), err, out)
	}
	if !strings.Contains(string(out), "--- PASS: "+t.Name()+" ") {
		t.Fatalf("%s: child process did not pass the test\n%s", t.Name(), out)
	}
	return false
}

func drainPublicQuery(t *testing.T, q *gotreesitter.Query, lang *gotreesitter.Language, input string) {
	t.Helper()
	src := []byte(input)
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	cur := q.Exec(tree.RootNode(), lang, src)
	for {
		if _, ok := cur.NextMatch(); !ok {
			return
		}
	}
}

func checkPublicRepeats(t *testing.T, valid, invalid []string) {
	t.Helper()
	lang := grammars.JsonLanguage()
	for _, source := range valid {
		q, err := gotreesitter.NewQuery(source, lang)
		if err != nil {
			t.Errorf("NewQuery(%q): %v", source, err)
			continue
		}
		for _, input := range []string{"", "1", `[1,"a",{"k":2}]`} {
			drainPublicQuery(t, q, lang, input)
		}
	}
	for _, source := range invalid {
		_, err := gotreesitter.NewQuery(source, lang)
		want := fmt.Sprintf("position %d", strings.Index(source, "+"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("NewQuery(%q): %v, want %s", source, err, want)
		}
	}
}

func TestPublicRepeatTerminationFollowsCAndLoweredPlan(t *testing.T) {
	if !publicTerminationWitnessChild(t) {
		return
	}
	// These rows check termination only. For [((number)? (string)?)+ (pair)]
	// lowering rewires the repeat step to the next arm, losing the repetition
	// and gaining pattern-map entries. This existing behavior differs from C.
	checkPublicRepeats(t, []string{
		`((number)? (string)?)*`,
		`[(number) (string)?]*`,
		`[((number)? (string)?)+ (pair)]`,
		`[((number)?)+ (pair)]`,
	}, []string{
		`((number)? (string)?)+`,
		`[(pair) ((number) (string))?]+`,
		`(document ((number)? (string)?)+)`,
		`(((number)? (string)?)+ (pair))?`,
		`[(pair) ((number)? (string)?)+]`,
		`((number)?)+`,
		`(((number)? (string)?)+)?`,
		`[(document ((number)? (string)?)+ .) (pair)]`,
		`[(document (((number)? (string)?)+ (pair)) .) (string)]`,
		`(((number)?)+)?`,
	})
	// Stricter than the old public parser. C loops in the wildcard root walk.
	checkPublicRepeats(t, nil, []string{"(_ (number)?)+"})
}

func TestPublicAlternationArmRepeatFollowsCAndLoweredPlan(t *testing.T) {
	if !publicTerminationWitnessChild(t) {
		return
	}
	checkPublicRepeats(t, []string{
		`[(number)? (string)]+`,
		`[(number)? (string)]*`,
		`[((number) (string))? (pair)]+`,
		`[((number) (string))? (pair)]*`,
	}, []string{
		`[(pair) ((number) (string))?]+`,
	})
	lang := grammars.JsonLanguage()
	q, err := gotreesitter.NewQuery("[((number) (string)) (pair)]+", lang)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"", "1", `[1,"a"]`} {
		drainPublicQuery(t, q, lang, input)
	}
}

func TestPublicWildcardRootAlternationArmCaptured(t *testing.T) {
	if !publicTerminationWitnessChild(t) {
		return
	}
	lang := grammars.JsonLanguage()
	q, err := gotreesitter.NewQuery("[(_ (number)?) (string) @s]", lang)
	if err != nil {
		t.Fatal(err)
	}
	src := []byte(`"a"`)
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	cur := q.Exec(tree.RootNode(), lang, src)
	found := false
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		for _, c := range m.Captures {
			if c.Name == "s" && c.Node.Type(lang) == "string" {
				found = true
			}
		}
	}
	if !found {
		t.Error("string arm did not capture @s")
	}
}
