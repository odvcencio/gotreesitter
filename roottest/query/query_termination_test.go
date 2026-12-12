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

// TestPublicNullableAlternationArmRepeatRejected covers RF-2022b-1 on the
// public query path: a multi-step optional alternation arm repeated with
// '+' or '*' must be rejected with a source-located error, matching the
// internal compiler. The same alternation without '?' must still compile.
func TestPublicNullableAlternationArmRepeatRejected(t *testing.T) {
	lang := grammars.JsonLanguage()

	for _, suffix := range []string{"+", "*"} {
		source := `[((number) (string))? (pair)]` + suffix
		quantPos := strings.Index(source, suffix)
		q, err := gotreesitter.NewQuery(source, lang)
		if err == nil {
			_ = q
			t.Fatalf("NewQuery(%q) unexpectedly succeeded, want nullable repetition rejection", source)
		}
		wantPosition := fmt.Sprintf("position %d", quantPos)
		if !strings.Contains(err.Error(), wantPosition) {
			t.Fatalf("NewQuery(%q) error = %q, want it to contain %q", source, err.Error(), wantPosition)
		}
	}

	control := `[((number) (string)) (pair)]+`
	cq, err := gotreesitter.NewQuery(control, lang)
	if err != nil {
		t.Fatalf("NewQuery(%q) error = %v, want success", control, err)
	}
	for _, input := range []string{"", "1", `[1,"a"]`} {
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
