//go:build !grammar_subset

package grammarruntime

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

// extraEndStates lists the parser states that read no token, for each shipped
// file that does not store them itself. C's tables mark them with
// (TSStateId)(-1): the parser is at the end of a non-terminal extra, such as a
// comment with its own rule, and reduces first. The numbers come from
// ts_language_lex_mode_for_state and the C library of every grammar in
// grammars/languages.lock. C marks 139 of 528,514 states: these 107, and 32
// that five other files store.
var extraEndStates = map[string][]int{
	"asm":          {135, 136},
	"brightscript": {1607},
	"c_sharp":      {8478, 8479, 8480, 8481, 8482, 8483, 8484, 8485, 8486, 8487, 8488, 8489, 8490, 8491, 8492, 8493, 8494},
	"caddy":        {191},
	"crystal":      {11963, 11964},
	"cylc":         {205},
	"dart":         {4031, 4032, 4033, 4034, 4035},
	"dhall":        {780, 781},
	"elm":          {1059},
	"enforce":      {730, 731, 732, 733},
	"fennel":       {1609},
	"foam":         {337, 338},
	"gleam":        {2189, 2190, 2191, 2192},
	"gomod":        {180},
	"groovy":       {2607, 2608, 2609, 2610},
	"hyprlang":     {135},
	"ini":          {28, 29},
	"julia":        {8265, 8266},
	"lua":          {280, 281},
	"luau":         {583, 584},
	"move":         {2356, 2357, 2358},
	"nginx":        {179},
	"nim":          {20301, 20302, 20303, 20304},
	"nushell":      {5379},
	"ocaml":        {13554, 13555},
	"perl":         {4980, 4981},
	"php":          {3408, 3409},
	"pkl":          {1004, 1005},
	"prisma":       {222},
	"rescript":     {3671, 3672, 3673, 3674, 3675, 3676},
	"ruby":         {5987, 5988},
	"rust":         {3818, 3819, 3820, 3821, 3822, 3823, 3824},
	"scala":        {18275, 18276},
	"smithy":       {349},
	"textproto":    {141},
	"tlaplus":      {5550, 5551},
	"v":            {5276, 5277, 5278},
	"vhdl":         {8362, 8363, 8364},
	"wat":          {811, 812, 813, 814, 815},
}

// TestLoadLanguageMarksExtraEndStates: gotreesitter.LoadLanguage alone, which
// custom grammars use too, gives every shipped grammar the marks of its C tables.
func TestLoadLanguageMarksExtraEndStates(t *testing.T) {
	marked := func(f *engine.LanguageFields) (states []int) {
		for state, mode := range f.LexModes {
			if mode.LexStateIndex() == ^uint32(0) {
				states = append(states, state)
			}
		}
		return states
	}
	files, err := filepath.Glob(filepath.Join("..", "grammar_blobs", "*.bin"))
	if err != nil {
		t.Fatal(err)
	}
	noFile := maps.Clone(extraEndStates)
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".bin")
		delete(noFile, name)
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		content, err := engine.DecodeLanguageBlobContent(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := marked(content)
		if len(want) == 0 {
			want = extraEndStates[name]
		}
		lang, err := gotreesitter.LoadLanguage(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := marked(langtables.Fields(lang)); !slices.Equal(got, want) {
			t.Errorf("%s: states without a token: %v, in C: %v", name, got, want)
		}
	}
	for name := range noFile {
		t.Errorf("%s: no grammar file", name)
	}
}
