package tablebuild

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// stopGrammar has a keyword, tokens that overlap, and states that the merge
// compares, so that a build enters every loop that asks whether to stop.
const stopGrammar = `{"name": "stop", "word": "name",
"extras": [{"type": "PATTERN", "value": "\\s"}],
"rules": {
  "source": {"type": "REPEAT", "content": {"type": "SYMBOL", "name": "statement"}},
  "statement": {"type": "CHOICE", "members": [
    {"type": "SEQ", "members": [{"type": "STRING", "value": "let"}, {"type": "SYMBOL", "name": "expression"}, {"type": "STRING", "value": ";"}]},
    {"type": "SEQ", "members": [{"type": "STRING", "value": "if"}, {"type": "SYMBOL", "name": "expression"}, {"type": "STRING", "value": "then"}, {"type": "SYMBOL", "name": "statement"}]}]},
  "expression": {"type": "CHOICE", "members": [
    {"type": "SYMBOL", "name": "name"},
    {"type": "SYMBOL", "name": "number"},
    {"type": "PREC_LEFT", "value": 1, "content": {"type": "SEQ", "members": [{"type": "SYMBOL", "name": "expression"}, {"type": "STRING", "value": "+"}, {"type": "SYMBOL", "name": "expression"}]}},
    {"type": "SEQ", "members": [{"type": "STRING", "value": "("}, {"type": "SYMBOL", "name": "expression"}, {"type": "STRING", "value": ")"}]}]},
  "name": {"type": "PATTERN", "value": "[a-z]+"},
  "number": {"type": "PATTERN", "value": "[0-9]+(\\.[0-9]+)?"}
}}`

// askedContext is a context that calls ask each time it is asked for its error.
type askedContext struct {
	context.Context
	ask func() error
}

func (c askedContext) Err() error { return c.ask() }

// TestBuildAsksInEveryLongLoop names the loops that ask whether to stop. Each
// of them can run for seconds before a size limit ends it.
func TestBuildAsksInEveryLongLoop(t *testing.T) {
	asked := map[string]bool{}
	ctx := askedContext{context.Background(), func() error {
		pcs := make([]uintptr, 8)
		frames := runtime.CallersFrames(pcs[:runtime.Callers(1, pcs)])
		for {
			f, more := frames.Next()
			if strings.HasSuffix(f.Function, ".CheckStop") {
				f, _ = frames.Next()
				name := f.Function[strings.LastIndex(f.Function, "/")+1:]
				asked[strings.TrimSuffix(name, "[...]")] = true
				return nil
			}
			if !more {
				t.Fatal("the context was asked outside CheckStop")
			}
		}
	}}
	if _, err := BuildLanguageContext(ctx, []byte(stopGrammar), "stop", ABIVersionMax); err != nil {
		t.Fatal(err)
	}
	var got []string
	for name := range asked {
		got = append(got, name)
	}
	slices.Sort(got)
	want := []string{
		"lexbuild.(*Prepared).buildLexTables",
		"lexbuild.(*lexTableBuilder).addStateForTokens",
		"lexbuild.computeConflictStatus",
		"lexbuild.newCoincidentTokenIndex",
		"lexbuild.splitStateIDGroups",
		"tablebuild.(*parseTableBuilder).build",
		"tablebuild.markFragileTokens",
		"tablebuild.splitStateIDGroups",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("loops that ask whether to stop:\n got %q\nwant %q", got, want)
	}
}

// TestBuildStopsWhenTold cancels one build at each place where it asks. The
// build must return the context's error and not ask again.
func TestBuildStopsWhenTold(t *testing.T) {
	asks := 0
	build := func(stopAt int) error {
		asks = 0
		lang, err := BuildLanguageContext(askedContext{context.Background(), func() error {
			asks++
			if asks == stopAt {
				return context.DeadlineExceeded
			}
			return nil
		}}, []byte(stopGrammar), "stop", ABIVersionMax)
		if (lang == nil) != (err != nil) {
			t.Fatalf("stopped at %d: language %v with error %v", stopAt, lang != nil, err)
		}
		return err
	}
	if err := build(0); err != nil {
		t.Fatal(err)
	}
	total := asks
	if total < 50 {
		t.Fatalf("a build asks only %d times", total)
	}
	for stopAt := 1; stopAt <= total; stopAt++ {
		if err := build(stopAt); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("told to stop at question %d of %d: error %v", stopAt, total, err)
		}
		if asks != stopAt {
			t.Fatalf("told to stop at question %d of %d: asked %d times", stopAt, total, asks)
		}
	}
}
