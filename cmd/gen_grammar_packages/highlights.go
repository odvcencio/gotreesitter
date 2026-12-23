package main

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/odvcencio/gotreesitter/internal/highlightquery"
)

// highlightQueryDir holds one highlight query per grammar. The queries that the
// grammar repositories ship are in its folder upstream.
const highlightQueryDir = "grammars/internal/highlightqueries"

// defaultInherits records the upstream tree-sitter highlight inheritance
// convention for grammars whose queries carry no "; inherits:" directive: their
// highlights.scm contains only language-specific additions and expects the
// parent's query ahead of it. A directive on the first line of a query, or an
// entry's explicit InheritHighlights, takes priority (see highlightquery.Parents).
var defaultInherits = map[string]string{
	"arduino":    "cpp",
	"cpp":        "c",
	"scss":       "css",
	"tsx":        "typescript",
	"typescript": "javascript",
}

// inheritDropNodes lists, per child language, node types that the child's locked
// grammar lacks but the parent's query uses. Composition drops the parent content
// that names them (see highlightquery.DropQueryPatterns). The locked Arduino and
// CUDA grammars lack the C++20 module syntax: the module_name node, which stops
// the C++ "(module_name ...)" pattern from compiling, and the "import", "export"
// and "module" tokens, which the C reference compiler rejects.
var inheritDropNodes = map[string][]string{
	"arduino": {"module_name", `"import"`, `"export"`, `"module"`},
	"cuda":    {"module_name", `"import"`, `"export"`, `"module"`},
}

// highlightQueries maps a grammar to its query file, without the queries of its
// parents.
type highlightQueries map[string]highlightQueryFile

type highlightQueryFile struct {
	path string // below highlightQueryDir, with slashes
	text string
}

func loadHighlightQueries() (highlightQueries, error) {
	queries := highlightQueries{}
	for _, folder := range []string{"", "upstream"} {
		paths, err := filepath.Glob(filepath.Join(highlightQueryDir, folder, "*.scm"))
		if err != nil {
			return nil, err
		}
		for _, path := range paths {
			text, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			name := strings.TrimSuffix(filepath.Base(path), ".scm")
			file := highlightQueryFile{path: strings.TrimPrefix(folder+"/"+name+".scm", "/"), text: string(text)}
			if other, ok := queries[name]; ok {
				return nil, fmt.Errorf("%s has two highlight queries in %s: %s and %s", name, highlightQueryDir, other.path, file.path)
			}
			queries[name] = file
		}
	}
	return queries, nil
}

// inheritsSource returns the Go file with the two tables for the registry.
func inheritsSource() ([]byte, error) {
	return format.Source([]byte(fmt.Sprintf(`%s
package grammars

// defaultHighlightInherits has the parent of each highlight query that names none
// in its first line.
var defaultHighlightInherits = %#v

// highlightInheritDropNodes has the nodes of a parent's query that the grammar of
// the child lacks.
var highlightInheritDropNodes = %#v
`, marker, defaultInherits, inheritDropNodes)))
}

// source returns the Go file that embeds the queries. Each query has a variable
// of its own, so a program links only those that it uses.
func (q highlightQueries) source() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(marker + "\npackage highlightqueries\n\nimport _ \"embed\"\n")
	names := make([]string, 0, len(q))
	for name := range q {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(&b, "\n//go:embed %s\nvar %s string\n", q[name].path, accessorName(name))
	}
	return format.Source(b.Bytes())
}

// composedQuery is the query of a grammar with the queries of its parents: the
// text, and the Go expression that makes it from the variables.
type composedQuery struct{ text, expr string }

// compose joins the queries as resolveHighlightInheritance in
// grammars/registry.go does.
func (q highlightQueries) compose(name string) (composedQuery, error) {
	return q.composeBelow(name, nil)
}

func (q highlightQueries) composeBelow(name string, children []string) (composedQuery, error) {
	if slices.Contains(children, name) {
		return composedQuery{}, fmt.Errorf("the highlight query of %s inherits from itself: %s", name, strings.Join(append(children, name), " -> "))
	}
	own := composedQuery{text: q[name].text, expr: "highlightqueries." + accessorName(name)}
	var layers []composedQuery
	for _, parent := range highlightquery.Parents(name, "", own.text, defaultInherits) {
		layer, err := q.composeBelow(parent, append(slices.Clone(children), name))
		if err != nil {
			return composedQuery{}, err
		}
		if drop := inheritDropNodes[name]; len(drop) > 0 {
			layer.text = highlightquery.DropQueryPatterns(layer.text, drop)
			layer.expr = fmt.Sprintf("highlightquery.DropQueryPatterns(%s, %#v)", layer.expr, drop)
		}
		if strings.TrimSpace(layer.text) != "" {
			layers = append(layers, layer)
		}
	}
	if len(layers) == 0 {
		if own.text == "" {
			own.expr = `""`
		}
		return own, nil
	}
	if strings.TrimSpace(own.text) != "" {
		layers = append(layers, own)
	}
	joined := layers[0]
	for _, layer := range layers[1:] {
		joined.text += "\n" + layer.text
		joined.expr += ` + "\n" + ` + layer.expr
	}
	return joined, nil
}

// accessorName is the exported Go name of a grammar's table and query.
func accessorName(grammar string) string {
	return strings.ToUpper(grammar[:1]) + grammar[1:]
}
