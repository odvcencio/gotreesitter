package walk_test

import (
	"errors"
	"fmt"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/taproot/walk"
)

// ExampleParseWithLanguage shows the stopped-parse contract: check
// errors.Is(err, gts.ErrParseStoppedEarly) before using root, because
// a stopped parse returns a nil root and Walker.
func ExampleParseWithLanguage() {
	lang := grammars.GoLanguage()
	root, walker, err := walk.ParseWithLanguage(lang, []byte("package p\nvar x = 1\n"))
	if errors.Is(err, gts.ErrParseStoppedEarly) {
		fmt.Println("stopped parse: no tree")
		return
	}
	if err != nil {
		fmt.Println("syntax error:", err)
		return
	}
	fmt.Println(walker.Type(root))

	// Output: source_file
}
