package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"

	"github.com/odvcencio/gotreesitter"
)

type rawTagsPattern struct {
	query   string
	symbols []string
}

type tagsResolver struct {
	explicit  map[string]string
	overrides map[string]string
	patterns  []rawTagsPattern
}

// loadTagsResolver parses explicit TagsQuery fields from
// grammars/registry_builtin_gen.go and the override/pattern tables from
// grammars/tags_query_infer.go and tags_query_core.go without importing package grammars.
func loadTagsResolver() (*tagsResolver, error) {
	explicit, err := parseBuiltinTagsEntries("grammars/registry_builtin_gen.go")
	if err != nil {
		if os.IsNotExist(err) {
			return &tagsResolver{
				explicit:  map[string]string{},
				overrides: map[string]string{},
			}, nil
		}
		return nil, err
	}

	consts, err := parseStringConsts("grammars/tags_query_core.go")
	if err != nil {
		return nil, err
	}
	overrides, patterns, err := parseTagsInferTables("grammars/tags_query_infer.go", consts)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if overrides == nil {
		overrides = map[string]string{}
	}
	return &tagsResolver{
		explicit:  explicit,
		overrides: overrides,
		patterns:  patterns,
	}, nil
}

// resolve returns the exact tags query string that grammars.ResolveTagsQuery
// produces for name given its raw grammar blob bytes.
func (r *tagsResolver) resolve(name string, blobData []byte) (string, error) {
	if q := r.explicit[name]; strings.TrimSpace(q) != "" {
		return q, nil
	}
	if q := r.overrides[name]; strings.TrimSpace(q) != "" {
		return q, nil
	}
	if len(r.patterns) == 0 || len(blobData) == 0 {
		return "", nil
	}
	lang, err := gotreesitter.LoadLanguage(blobData)
	if err != nil {
		// Minimal unit-test fixtures write placeholder non-blob bytes when no
		// tags_query_infer.go is present; fail if patterns actually exist.
		return "", fmt.Errorf("load %s blob for tags inference: %w", name, err)
	}
	hasSymbol := func(symbol string) bool {
		_, ok := lang.SymbolForName(symbol, true)
		return ok
	}
	lines := make([]string, 0, 32)
	seen := make(map[string]struct{}, len(r.patterns))
	for _, pattern := range r.patterns {
		missing := false
		for _, sym := range pattern.symbols {
			if !hasSymbol(sym) {
				missing = true
				break
			}
		}
		if missing {
			continue
		}
		if _, ok := seen[pattern.query]; ok {
			continue
		}
		seen[pattern.query] = struct{}{}
		lines = append(lines, pattern.query)
	}
	return strings.Join(lines, "\n"), nil
}

func parseBuiltinTagsEntries(path string) (map[string]string, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, path, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	out := map[string]string{}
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
		var name, tagsQ string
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
			case "Name":
				val, err := stringConsts(nil).eval(kv.Value)
				if err != nil {
					parseErr = fmt.Errorf("%s: Name: %w", fs.Position(kv.Pos()), err)
					return false
				}
				name = val
			case "TagsQuery":
				val, err := stringConsts(nil).eval(kv.Value)
				if err != nil {
					parseErr = fmt.Errorf("%s: %s.TagsQuery: %w", fs.Position(kv.Pos()), name, err)
					return false
				}
				tagsQ = val
			}
		}
		if name != "" && tagsQ != "" {
			out[name] = tagsQ
		}
		return false
	})
	if parseErr != nil {
		return nil, parseErr
	}
	return out, nil
}

func parseTagsInferTables(path string, consts stringConsts) (map[string]string, []rawTagsPattern, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, path, src, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", path, err)
	}

	overrides := map[string]string{}
	var patterns []rawTagsPattern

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
			case "inferredTagsQueryOverrides":
				for _, elt := range comp.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					k, err := consts.eval(kv.Key)
					if err != nil {
						return nil, nil, fmt.Errorf("%s: inferredTagsQueryOverrides key: %w", fs.Position(kv.Pos()), err)
					}
					v, err := consts.eval(kv.Value)
					if err != nil {
						return nil, nil, fmt.Errorf("%s: inferredTagsQueryOverrides[%q]: %w", fs.Position(kv.Pos()), k, err)
					}
					overrides[k] = v
				}
			case "inferredTagsQueryPatterns":
				for _, elt := range comp.Elts {
					item, ok := elt.(*ast.CompositeLit)
					if !ok {
						return nil, nil, fmt.Errorf("%s: inferredTagsQueryPatterns element is not a composite literal", fs.Position(elt.Pos()))
					}
					var p rawTagsPattern
					for _, field := range item.Elts {
						kv, ok := field.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						key, ok := kv.Key.(*ast.Ident)
						if !ok {
							continue
						}
						switch key.Name {
						case "Query":
							q, err := consts.eval(kv.Value)
							if err != nil {
								return nil, nil, fmt.Errorf("%s: Query: %w", fs.Position(kv.Pos()), err)
							}
							p.query = q
						case "Symbols":
							syms, err := consts.evalSlice(kv.Value)
							if err != nil {
								return nil, nil, fmt.Errorf("%s: Symbols: %w", fs.Position(kv.Pos()), err)
							}
							p.symbols = syms
						}
					}
					if p.query != "" {
						patterns = append(patterns, p)
					}
				}
			}
		}
	}

	return overrides, patterns, nil
}

// stringConsts holds string constants by name.
type stringConsts map[string]string

// parseStringConsts reads the string constants of a file; a missing file has none.
func parseStringConsts(path string) (stringConsts, error) {
	src, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	consts := stringConsts{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					break
				}
				value, err := consts.eval(vs.Values[i])
				if err != nil {
					return nil, fmt.Errorf("%s: %s: %w", path, name.Name, err)
				}
				consts[name.Name] = value
			}
		}
	}
	return consts, nil
}

func (c stringConsts) eval(expr ast.Expr) (string, error) {
	switch e := expr.(type) {
	case *ast.Ident:
		value, ok := c[e.Name]
		if !ok {
			return "", fmt.Errorf("unknown string constant %s", e.Name)
		}
		return value, nil
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", fmt.Errorf("expected string literal, got %v", e.Kind)
		}
		return strconv.Unquote(e.Value)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", fmt.Errorf("unsupported binary op %v", e.Op)
		}
		left, err := c.eval(e.X)
		if err != nil {
			return "", err
		}
		right, err := c.eval(e.Y)
		if err != nil {
			return "", err
		}
		return left + right, nil
	case *ast.CallExpr:
		sel, ok := e.Fun.(*ast.SelectorExpr)
		if !ok || len(e.Args) != 2 {
			return "", fmt.Errorf("unsupported call expression in string evaluation")
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "strings" || sel.Sel.Name != "Join" {
			return "", fmt.Errorf("unsupported call %v.%s", sel.X, sel.Sel.Name)
		}
		elems, err := c.evalSlice(e.Args[0])
		if err != nil {
			return "", err
		}
		sep, err := c.eval(e.Args[1])
		if err != nil {
			return "", err
		}
		return strings.Join(elems, sep), nil
	default:
		return "", fmt.Errorf("unsupported string expression %T", expr)
	}
}

func (c stringConsts) evalSlice(expr ast.Expr) ([]string, error) {
	comp, ok := expr.(*ast.CompositeLit)
	if !ok {
		return nil, fmt.Errorf("expected slice composite literal, got %T", expr)
	}
	out := make([]string, 0, len(comp.Elts))
	for _, elt := range comp.Elts {
		s, err := c.eval(elt)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}
