//go:build !grammar_subset

package grammarruntime

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

type registeredWithoutModeCase struct {
	lang    string
	scanner gotreesitter.ExternalScanner
}

var extraRegisteredWithoutModeCases []registeredWithoutModeCase

// TestScannersRegisteredWithoutAModeBindThroughTheCore: these ports equal their pinned C
// scanners call by call as they are (cgo_harness scandiff), so they are registered without
// a mode; this test pins each registration: it exists, its payload type is the type Create
// returns, the payload has no mode, and the scanner binds through the core directly and
// behind one and two order adapters.
func TestScannersRegisteredWithoutAModeBindThroughTheCore(t *testing.T) {
	for _, c := range append([]registeredWithoutModeCase{
		{"awk", awkExternalScanner{}},
		{"beancount", beancountExternalScanner{}},
		{"cooklang", cooklangExternalScanner{}},
		{"dhall", dhallExternalScanner{}},
		{"elixir", elixirExternalScanner{}},
		{"elm", elmExternalScanner{}},
		{"gn", gnExternalScanner{}},
		{"haxe", haxeExternalScanner{}},
		{"jsdoc", jsdocExternalScanner{}},
		{"kdl", kdlExternalScanner{}},
		{"move", moveExternalScanner{}},
		{"nix", nixExternalScanner{}},
		{"toml", tomlExternalScanner{}},
		{"yuck", yuckExternalScanner{}},
		{"tablegen", tablegenExternalScanner{}},
		{"nushell", nushellExternalScanner{}},
		{"godot_resource", godotResourceExternalScanner{}},
		{"julia", juliaExternalScanner{}},
		{"ron", ronExternalScanner{}},
		{"lua", luaExternalScanner{}},
		{"fennel", fennelExternalScanner{}},
		{"dart", dartExternalScanner{}},
		{"dockerfile", dockerfileExternalScanner{}},
		{"erlang", erlangExternalScanner{}},
		{"kotlin", kotlinExternalScanner{}},
		{"r", rExternalScanner{}},
		{"markdown_inline", markdownInlineExternalScanner{}},
		{"gitcommit", gitcommitExternalScanner{}},
		{"powershell", powershellExternalScanner{}},
		{"luau", luauExternalScanner{}},
		{"odin", odinExternalScanner{}},
		{"fish", fishExternalScanner{}},
		{"tcl", tclExternalScanner{}},
		{"liquid", liquidExternalScanner{}},
		{"janet", janetExternalScanner{}},
		{"pkl", pklExternalScanner{}},
		{"editorconfig", editorconfigExternalScanner{}},
		{"dtd", dtdExternalScanner{}},
		{"org", orgExternalScanner{}},
		{"ocaml", ocamlExternalScanner{}},
		{"comment", commentExternalScanner{}},
		{"cue", cueExternalScanner{}},
		{"kconfig", kconfigExternalScanner{}},
		{"xml", xMLExternalScanner{}},
		{"fortran", fortranExternalScanner{}},
		{"markdown", MarkdownExternalScanner{}},
		{"c_sharp", cSharpExternalScanner{}},
		{"gdscript", gdscriptExternalScanner{}},
		{"bicep", bicepExternalScanner{}},
		{"doxygen", doxygenExternalScanner{}},
		{"firrtl", firrtlExternalScanner{}},
		{"foam", foamExternalScanner{}},
		{"hack", hackExternalScanner{}},
		{"properties", propertiesExternalScanner{}},
		{"squirrel", squirrelExternalScanner{}},
		{"tlaplus", tlaplusExternalScanner{}},
		{"typst", typstExternalScanner{}},
		{"uxntal", uxntalExternalScanner{}},
		{"wolfram", wolframExternalScanner{}},
		{"pug", pugExternalScanner{}},
		{"cobol", cobolExternalScanner{}},
		{"earthfile", earthfileExternalScanner{}},
		{"jsonnet", jsonnetExternalScanner{}},
		{"nickel", nickelExternalScanner{}},
		{"rst", rstExternalScanner{}},
	}, extraRegisteredWithoutModeCases...) {
		t.Run(c.lang, func(t *testing.T) {
			checkRegisteredScanner(t, c.lang, c.scanner)
		})
	}
}
