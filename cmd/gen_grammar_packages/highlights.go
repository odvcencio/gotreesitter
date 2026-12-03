package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type rawHighlightEntry struct {
	name              string
	rawQuery          string
	inheritHighlights string
}

// loadHighlightQueries extracts and resolves built-in highlight queries using
// the same precedence and inheritance rules as grammars/registry.go and
// grammars/highlight_queries.go, without importing package grammars.
func loadHighlightQueries() (map[string]string, error) {
	entries, err := parseBuiltinHighlightEntries("grammars/registry_builtin_gen.go")
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}

	for i := range entries {
		overridePath := filepath.Join("grammars", "highlight_queries", entries[i].name+".scm")
		if data, err := os.ReadFile(overridePath); err == nil {
			entries[i].rawQuery = string(data)
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read %s: %w", overridePath, err)
		}
	}

	defaultInherits, dropNodes, err := parseHighlightInheritanceTables("grammars/registry.go")
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}

	return resolveHighlightQueries(entries, defaultInherits, dropNodes), nil
}

func parseBuiltinHighlightEntries(path string) ([]rawHighlightEntry, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, path, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	var entries []rawHighlightEntry
	var parseErr error
	ast.Inspect(file, func(n ast.Node) bool {
		if parseErr != nil {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return true
		}
		ident, ok := call.Fun.(*ast.Ident)
		if !ok || ident.Name != "Register" {
			return true
		}
		comp, ok := call.Args[0].(*ast.CompositeLit)
		if !ok {
			return true
		}
		var entry rawHighlightEntry
		for _, elt := range comp.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			switch key.Name {
			case "Name", "HighlightQuery", "InheritHighlights":
				lit, ok := kv.Value.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					parseErr = fmt.Errorf("%s: %s.%s is not a string literal", fs.Position(kv.Pos()), entry.name, key.Name)
					return false
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					parseErr = fmt.Errorf("%s: unquote %s: %w", fs.Position(lit.Pos()), key.Name, err)
					return false
				}
				switch key.Name {
				case "Name":
					entry.name = val
				case "HighlightQuery":
					entry.rawQuery = val
				case "InheritHighlights":
					entry.inheritHighlights = val
				}
			}
		}
		if entry.name != "" {
			entries = append(entries, entry)
		}
		return false
	})
	if parseErr != nil {
		return nil, parseErr
	}
	return entries, nil
}

func parseHighlightInheritanceTables(path string) (map[string]string, map[string][]string, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, path, src, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", path, err)
	}

	defaultInherits := map[string]string{}
	dropNodes := map[string][]string{}

	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
				continue
			}
			comp, ok := vs.Values[0].(*ast.CompositeLit)
			if !ok {
				continue
			}
			switch vs.Names[0].Name {
			case "defaultHighlightInherits":
				for _, elt := range comp.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					k, err := unquoteStringLit(kv.Key)
					if err != nil {
						return nil, nil, fmt.Errorf("%s: defaultHighlightInherits key: %w", fs.Position(kv.Pos()), err)
					}
					v, err := unquoteStringLit(kv.Value)
					if err != nil {
						return nil, nil, fmt.Errorf("%s: defaultHighlightInherits value: %w", fs.Position(kv.Pos()), err)
					}
					defaultInherits[k] = v
				}
			case "highlightInheritDropNodes":
				for _, elt := range comp.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					k, err := unquoteStringLit(kv.Key)
					if err != nil {
						return nil, nil, fmt.Errorf("%s: highlightInheritDropNodes key: %w", fs.Position(kv.Pos()), err)
					}
					sliceLit, ok := kv.Value.(*ast.CompositeLit)
					if !ok {
						return nil, nil, fmt.Errorf("%s: highlightInheritDropNodes value is not a composite literal", fs.Position(kv.Pos()))
					}
					var items []string
					for _, item := range sliceLit.Elts {
						v, err := unquoteStringLit(item)
						if err != nil {
							return nil, nil, fmt.Errorf("%s: highlightInheritDropNodes item: %w", fs.Position(item.Pos()), err)
						}
						items = append(items, v)
					}
					dropNodes[k] = items
				}
			}
		}
	}

	return defaultInherits, dropNodes, nil
}

func unquoteStringLit(expr ast.Expr) (string, error) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", fmt.Errorf("expected string literal, got %T", expr)
	}
	return strconv.Unquote(lit.Value)
}

var highlightInheritsDirective = regexp.MustCompile(`^;+\s*inherits:?\s*([A-Za-z0-9_,()\- ]+?)\s*$`)

func highlightInheritsFromQuery(query string) []string {
	for _, line := range strings.Split(query, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		m := highlightInheritsDirective.FindStringSubmatch(line)
		if m == nil {
			return nil
		}
		var parents []string
		for _, p := range strings.Split(m[1], ",") {
			if p = strings.Trim(strings.TrimSpace(p), "()"); p != "" {
				parents = append(parents, p)
			}
		}
		return parents
	}
	return nil
}

func highlightParents(name, explicit, raw string, defaultInherits map[string]string) []string {
	if explicit != "" {
		return []string{explicit}
	}
	if parents := highlightInheritsFromQuery(raw); len(parents) > 0 {
		return parents
	}
	if parent := defaultInherits[name]; parent != "" {
		return []string{parent}
	}
	return nil
}

func resolveHighlightQueries(entries []rawHighlightEntry, defaultInherits map[string]string, dropNodes map[string][]string) map[string]string {
	index := make(map[string]int, len(entries))
	for i := range entries {
		index[entries[i].name] = i
	}
	const (
		resolveVisiting uint8 = iota + 1
		resolveDone
	)
	state := make(map[string]uint8, len(entries))
	composed := make(map[string]string, len(entries))
	cyclic := make(map[string]bool, len(entries))

	var resolve func(name string) (string, bool)
	resolve = func(name string) (string, bool) {
		switch state[name] {
		case resolveVisiting:
			return "", true
		case resolveDone:
			return composed[name], cyclic[name]
		}
		i, ok := index[name]
		if !ok {
			return "", false
		}
		state[name] = resolveVisiting
		query := entries[i].rawQuery
		var layers []string
		for _, parent := range highlightParents(name, entries[i].inheritHighlights, query, defaultInherits) {
			parentQuery, parentCyclic := resolve(parent)
			if parentCyclic {
				cyclic[name] = true
				layers = nil
				break
			}
			parentQuery = dropQueryPatterns(parentQuery, dropNodes[name])
			if strings.TrimSpace(parentQuery) != "" {
				layers = append(layers, parentQuery)
			}
		}
		if len(layers) > 0 {
			if strings.TrimSpace(query) != "" {
				layers = append(layers, query)
			}
			query = strings.Join(layers, "\n")
		}
		composed[name] = query
		state[name] = resolveDone
		return query, cyclic[name]
	}

	resolved := make(map[string]string, len(entries))
	for i := range entries {
		resolved[entries[i].name], _ = resolve(entries[i].name)
	}
	return resolved
}

func dropQueryPatterns(query string, nodes []string) string {
	var names []string
	for _, n := range nodes {
		if strings.HasPrefix(n, `"`) {
			query = regexp.MustCompile(`(?m)^[ \t]*`+regexp.QuoteMeta(n)+`[ \t]*\r?\n`).ReplaceAllString(query, "")
		} else {
			names = append(names, regexp.QuoteMeta(n))
		}
	}
	if len(names) == 0 {
		return query
	}
	uses := regexp.MustCompile(`\b(?:` + strings.Join(names, "|") + `)\b`)

	var out strings.Builder
	for i := 0; i < len(query); {
		start := i
		switch c := query[i]; {
		case c == ';':
			for i < len(query) && query[i] != '\n' {
				i++
			}
			out.WriteString(query[start:i])
			continue
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
			out.WriteString(query[start:i])
			continue
		}
		if i = endOfQueryPattern(query, i); i == start {
			i++
		}
		if text := query[start:i]; !uses.MatchString(text) {
			out.WriteString(text)
		}
	}
	return out.String()
}

func endOfQueryPattern(query string, i int) int {
	i = endOfQueryElement(query, i)
	for {
		j := i
		for j < len(query) && (query[j] == ' ' || query[j] == '\t' || query[j] == '\r' || query[j] == '\n') {
			j++
		}
		if j >= len(query) || (query[j] != '@' && query[j] != '*' && query[j] != '+' && query[j] != '?') {
			return i
		}
		j++
		for j < len(query) && isQueryNameByte(query[j]) {
			j++
		}
		i = j
	}
}

func endOfQueryElement(query string, i int) int {
	depth := 0
	for i < len(query) {
		switch query[i] {
		case '"':
			i++
			for i < len(query) && query[i] != '"' {
				if query[i] == '\\' {
					i++
				}
				i++
			}
			i++
		case ';':
			for i < len(query) && query[i] != '\n' {
				i++
			}
		case '(', '[':
			depth++
			i++
		case ')', ']':
			depth--
			i++
		default:
			if depth == 0 {
				if !isQueryNameByte(query[i]) && query[i] != ':' {
					return i
				}
			}
			i++
			continue
		}
		if depth <= 0 {
			return i
		}
	}
	return len(query)
}

func isQueryNameByte(c byte) bool {
	return c == '_' || c == '.' || c == '-' || c == '$' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
