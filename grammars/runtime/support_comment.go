//go:build !grammar_subset || grammar_subset_comment

package grammarruntime

import "sync"

var commentRuntimeOnce sync.Once

// RegisterCommentSupport registers the runtime support for comment.
func RegisterCommentSupport() {
	commentRuntimeOnce.Do(func() {
		registerCommentScanner()
		registerCommentLexExact()
		RegisterExternalScanner("comment", CommentExternalScanner{})
	})
}
