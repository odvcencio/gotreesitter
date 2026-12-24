// Package langtables reads and makes the parse and lexer tables of a
// gotreesitter.Language, for the grammar builders and the tests of this
// repository. The public type does not show the tables, so that their layout
// can change.
package langtables

import (
	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
)

// New makes a language from its fields. It keeps f, so do not change f later.
func New(f *engine.LanguageFields) *gotreesitter.Language {
	return (*gotreesitter.Language)(engine.NewHostedLanguage(f).HostPtr())
}

// Fields returns a copy of the fields of l. To change a table, change it there
// and make a language from the copy with New.
func Fields(l *gotreesitter.Language) *engine.LanguageFields {
	return engine.UnwrapHostLanguage(l).Fields()
}
