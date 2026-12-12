package main

import "github.com/odvcencio/gotreesitter/cgo_harness/internal/realcorpus"

// Keep the command's original tests exercising the shared recipes.
var (
	cleanPlainComment         = realcorpus.CleanPlainComment
	markdownInlineParagraphs  = realcorpus.MarkdownInlineParagraphs
	gitRebaseCorpusSourceFile = realcorpus.GitRebaseCorpusSourceFile
	looksLikeGitRebaseTodo    = realcorpus.LooksLikeGitRebaseTodo
	normalizeSnippetBytes     = realcorpus.NormalizeSnippetBytes
)

type commentBlock struct {
	text []byte
	kind string
}

func scanCStyleComments(src []byte) []commentBlock {
	var out []commentBlock
	for _, c := range realcorpus.ScanCStyleComments(src) {
		out = append(out, commentBlock{c.Text, c.Kind})
	}
	return out
}

func extractGitRebaseHeredocs(path string, src []byte) []struct{ content []byte } {
	var out []struct{ content []byte }
	for _, s := range realcorpus.ExtractGitRebaseHeredocs(path, src) {
		out = append(out, struct{ content []byte }{s.Content})
	}
	return out
}
