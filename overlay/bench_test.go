package overlay_test

import (
	"fmt"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/overlay"
)

func benchFixtures(b *testing.B) []fixture {
	b.Helper()
	return []fixture{
		{name: "python_setup.py", file: "python_setup.py", lang: grammars.PythonLanguage(), comment: "# overlay edit\n"},
		{name: "go_print.go", file: "go_print.go", lang: grammars.GoLanguage(), comment: "// overlay edit\n"},
	}
}

// BenchmarkDeriveView forks the base layer, puts a one-line edit, reads
// the derived tree, and closes the fork.
func BenchmarkDeriveView(b *testing.B) {
	for _, f := range benchFixtures(b) {
		f := f
		b.Run(f.file, func(b *testing.B) {
			source := readFixture(b, f.file)
			edited := insertAt(source, 0, f.comment)
			base := overlay.New()
			defer base.Close()
			if err := base.Put(f.name, overlay.Document{Language: f.lang, Source: source}); err != nil {
				b.Fatalf("base Put: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				view, err := base.Fork()
				if err != nil {
					b.Fatalf("Fork: %v", err)
				}
				if err := view.Put(f.name, overlay.Document{Language: f.lang, Source: edited}); err != nil {
					b.Fatalf("Put: %v", err)
				}
				if _, err := view.Tree(f.name); err != nil {
					b.Fatalf("Tree: %v", err)
				}
				view.Close()
			}
		})
	}
}

// BenchmarkFreshParse parses the same edited bytes with a new parser.
func BenchmarkFreshParse(b *testing.B) {
	for _, f := range benchFixtures(b) {
		f := f
		b.Run(f.file, func(b *testing.B) {
			source := readFixture(b, f.file)
			edited := insertAt(source, 0, f.comment)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				parser := gotreesitter.NewParser(f.lang)
				tree, err := parser.Parse(edited)
				if err != nil {
					b.Fatalf("Parse: %v", err)
				}
				tree.Release()
			}
		})
	}
}

// BenchmarkDeriveViewTwoHunks forks the base layer, puts edits at
// two separated places (a line changed near the top and one near the
// bottom), reads the derived tree, and closes the fork.
func BenchmarkDeriveViewTwoHunks(b *testing.B) {
	for _, f := range benchFixtures(b) {
		f := f
		b.Run(f.file, func(b *testing.B) {
			source := readFixture(b, f.file)
			starts := lineStarts(source)
			top := starts[5]
			bottom := starts[len(starts)-1]
			edited := insertAt(source, bottom, f.comment)
			edited = insertAt(edited, top, f.comment)
			base := overlay.New()
			defer base.Close()
			if err := base.Put(f.name, overlay.Document{Language: f.lang, Source: source}); err != nil {
				b.Fatalf("base Put: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				view, err := base.Fork()
				if err != nil {
					b.Fatalf("Fork: %v", err)
				}
				if err := view.Put(f.name, overlay.Document{Language: f.lang, Source: edited}); err != nil {
					b.Fatalf("Put: %v", err)
				}
				if _, err := view.Tree(f.name); err != nil {
					b.Fatalf("Tree: %v", err)
				}
				view.Close()
			}
		})
	}
}

// BenchmarkChangedRanges forks the base layer, puts a one-line edit,
// reads the derived tree and its changed ranges once, and closes
// the fork.
func BenchmarkChangedRanges(b *testing.B) {
	for _, f := range benchFixtures(b) {
		f := f
		b.Run(f.file, func(b *testing.B) {
			source := readFixture(b, f.file)
			edited := insertAt(source, 0, f.comment)
			base := overlay.New()
			defer base.Close()
			if err := base.Put(f.name, overlay.Document{Language: f.lang, Source: source}); err != nil {
				b.Fatalf("base Put: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				view, err := base.Fork()
				if err != nil {
					b.Fatalf("Fork: %v", err)
				}
				if err := view.Put(f.name, overlay.Document{Language: f.lang, Source: edited}); err != nil {
					b.Fatalf("Put: %v", err)
				}
				if _, err := view.Tree(f.name); err != nil {
					b.Fatalf("Tree: %v", err)
				}
				if _, err := view.ChangedRanges(f.name); err != nil {
					b.Fatalf("ChangedRanges: %v", err)
				}
				view.Close()
			}
		})
	}
}

// BenchmarkChangedRangesTwoHunks forks the base layer, puts edits
// at two separated places, reads the derived tree and its changed
// ranges once, and closes the fork.
func BenchmarkChangedRangesTwoHunks(b *testing.B) {
	for _, f := range benchFixtures(b) {
		f := f
		b.Run(f.file, func(b *testing.B) {
			source := readFixture(b, f.file)
			starts := lineStarts(source)
			top := starts[5]
			bottom := starts[len(starts)-1]
			edited := insertAt(source, bottom, f.comment)
			edited = insertAt(edited, top, f.comment)
			base := overlay.New()
			defer base.Close()
			if err := base.Put(f.name, overlay.Document{Language: f.lang, Source: source}); err != nil {
				b.Fatalf("base Put: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				view, err := base.Fork()
				if err != nil {
					b.Fatalf("Fork: %v", err)
				}
				if err := view.Put(f.name, overlay.Document{Language: f.lang, Source: edited}); err != nil {
					b.Fatalf("Put: %v", err)
				}
				if _, err := view.Tree(f.name); err != nil {
					b.Fatalf("Tree: %v", err)
				}
				if _, err := view.ChangedRanges(f.name); err != nil {
					b.Fatalf("ChangedRanges: %v", err)
				}
				view.Close()
			}
		})
	}
}

// BenchmarkFork measures Fork+Close on a base holding 2000 documents
// that were Put but never parsed, showing that forking does not
// depend on the number of documents.
func BenchmarkFork(b *testing.B) {
	lang := grammars.JsonLanguage()
	src := []byte(`{"a":1}`)
	base := overlay.New()
	defer base.Close()
	for i := 0; i < 2000; i++ {
		name := fmt.Sprintf("doc%04d.json", i)
		if err := base.Put(name, overlay.Document{Language: lang, Source: src}); err != nil {
			b.Fatalf("base Put %s: %v", name, err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		view, err := base.Fork()
		if err != nil {
			b.Fatalf("Fork: %v", err)
		}
		view.Close()
	}
}
