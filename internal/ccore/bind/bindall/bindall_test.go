// Package bindall holds one cgo-free test: the core's answer for every language
// that the repository registers. It is a package of its own because it links
// the root package, whose init registers the real adapter; the stub adapter of
// package bindtest's tests could not be registered next to it (Register may be
// called once).
package bindall

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

type unregisteredTestScanner struct{}

func (unregisteredTestScanner) Create() any               { return nil }
func (unregisteredTestScanner) Destroy(any)               {}
func (unregisteredTestScanner) Serialize(any, []byte) int { return 0 }
func (unregisteredTestScanner) Deserialize(any, []byte)   {}
func (unregisteredTestScanner) Scan(any, *gotreesitter.ExternalLexer, []bool) bool {
	return false
}

// registeredScanners are the languages whose external scanner is registered with
// scanmode.RegisterScanner. The core serves them; every other language that has
// an external scanner is refused with the named reason.
var registeredScanners = map[string]bool{"python": true, "javascript": true, "typescript": true, "tsx": true, "css": true, "scss": true, "less": true, "racket": true, "mojo": true, "starlark": true, "teal": true, "templ": true, "hcl": true, "bash": true, "html": true, "rust": true, "toml": true, "move": true, "yuck": true, "beancount": true, "kdl": true, "haxe": true, "dhall": true, "cooklang": true, "gn": true, "elixir": true, "jsdoc": true, "nix": true, "tablegen": true, "nushell": true, "godot_resource": true, "julia": true, "ron": true, "lua": true, "fennel": true, "dart": true, "dockerfile": true, "erlang": true, "kotlin": true, "r": true, "ruby": true, "markdown_inline": true, "gitcommit": true, "powershell": true, "luau": true, "odin": true, "fish": true, "tcl": true, "liquid": true, "janet": true, "pkl": true, "editorconfig": true, "dtd": true, "org": true, "ocaml": true, "comment": true, "cue": true, "kconfig": true, "xml": true, "fortran": true, "markdown": true, "cpp": true, "sql": true, "c_sharp": true, "php": true, "d": true, "yaml": true, "vue": true, "svelte": true, "cmake": true, "haskell": true, "matlab": true, "perl": true, "gleam": true, "nginx": true, "scala": true, "gdscript": true, "bicep": true, "awk": true, "elm": true, "doxygen": true, "fsharp": true, "wgsl": true, "cuda": true, "hlsl": true, "vhdl": true, "astro": true, "angular": true, "crystal": true, "purescript": true, "norg": true, "djot": true, "agda": true, "arduino": true, "just": true, "bitbake": true, "blade": true, "cairo": true, "firrtl": true, "foam": true, "hack": true, "properties": true, "rescript": true, "squirrel": true, "tlaplus": true, "typst": true, "uxntal": true, "wolfram": true, "pug": true, "cobol": true, "earthfile": true, "jsonnet": true, "nickel": true, "rst": true}

// TestEveryRegisteredLanguageBinds builds a parser with bind.New for every
// registered language and checks the exact outcome for each: a language without an
// external scanner, or with a registered one, binds; a language whose external
// scanner is not registered is refused with scanmode.ReasonScannerNotRegistered.
// Any other outcome fails with the language and the error. With -short it takes
// every 10th language (about 20) so that a race run stays short.
func TestEveryRegisteredLanguageBinds(t *testing.T) {
	entries := grammars.AllLanguages()
	if len(entries) == 0 {
		t.Fatal("no registered language")
	}
	step := 1
	if testing.Short() {
		step = 10
	}
	bound, refused := 0, 0
	registeredTypes := 0
	refusedNames := map[string]bool{}
	sampleWithScanner := ""
	for i := 0; i < len(entries); i += step {
		e := entries[i]
		lang := e.Language()
		if lang.ExternalScanner != nil {
			if sampleWithScanner == "" {
				sampleWithScanner = e.Name
			}
			if reg, ok := scanmode.Lookup(lang.ExternalScanner); ok {
				if reg.Snapshot == nil {
					t.Errorf("%s: missing snapshot", e.Name)
				}
				registeredTypes++
				if !registeredScanners[e.Name] {
					t.Errorf("%s: its scanner is registered but the test does not list the language as checked", e.Name)
				}
			}
		}
		p, err := bind.New(lang)
		if lang.ExternalScanner == nil || registeredScanners[e.Name] {
			if err != nil || p == nil {
				t.Errorf("%s: bind.New refused a language the core serves: %v", e.Name, err)
				continue
			}
			bound++
			continue
		}
		if err == nil || p != nil || !strings.Contains(err.Error(), scanmode.ReasonScannerNotRegistered) {
			t.Errorf("%s: want a refusal with the reason %q, got parser %v, error %v", e.Name, scanmode.ReasonScannerNotRegistered, p != nil, err)
			continue
		}
		refused++
		refusedNames[e.Name] = true
	}
	t.Logf("languages tried %d of %d: bound %d, refused by name %d", bound+refused, len(entries), bound, refused)
	if bound == 0 {
		t.Fatal("no language bound")
	}
	if step == 1 && registeredTypes != len(registeredScanners) {
		t.Fatalf("%d languages have a registered scanner in a normal build, want exactly the %d checked ones", registeredTypes, len(registeredScanners))
	}
	if step == 1 && refusedNames["haskell"] {
		t.Fatal("the haskell scanner is registered in a normal build and must be served; it was refused")
	}
	if step == 1 && refused != 0 {
		t.Fatalf("%d registered languages were refused; every shipped external scanner is now registered", refused)
	}
	// Every shipped scanner is registered; verify that a custom unregistered
	// ExternalScanner binds cleanly while a typed-nil scanner is still refused.
	if sampleWithScanner == "" {
		t.Fatal("expected at least one registered language with an external scanner")
	}
	unreg, err := gotreesitter.LoadLanguage(grammars.BlobByName(sampleWithScanner))
	if err != nil {
		t.Fatalf("LoadLanguage(%q): %v", sampleWithScanner, err)
	}
	unreg.ExternalScanner = unregisteredTestScanner{}
	if p, err := bind.New(unreg); err != nil || p == nil {
		t.Fatalf("unregistered synthetic scanner: want successful bind, got parser %v, error %v", p != nil, err)
	}
	var typedNil *unregisteredTestScanner
	unreg.ExternalScanner = typedNil
	if p, err := bind.New(unreg); err == nil || p != nil || !strings.Contains(err.Error(), scanmode.ReasonScannerNil) {
		t.Fatalf("typed-nil custom scanner: want refusal with %q, got parser %v, error %v", scanmode.ReasonScannerNil, p != nil, err)
	}
}
