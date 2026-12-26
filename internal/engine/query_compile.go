package engine

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/odvcencio/gotreesitter/internal/luapattern"
	"github.com/odvcencio/gotreesitter/internal/query"
)

// QueryOption configures NewQueryWithOptions.
type QueryOption func(*queryCompileOptions)

type queryCompileOptions struct {
	strictPatternValidation bool
}

// WithStrictPatternValidation makes the compiler refuse a pattern that no tree of the
// language can match, such as one that asks for a child that its parent never has.
// tree-sitter's ts_query_new always does ("Impossible pattern"). The check reads the parse
// tables. It can take much longer than the rest of the compilation, so it is an option.
func WithStrictPatternValidation() QueryOption {
	return func(c *queryCompileOptions) {
		c.strictPatternValidation = true
	}
}

// compileQuery compiles source the way tree-sitter does: internal/query does the work of
// ts_query_new, and newQueryPredicate that of the language bindings, which read the
// predicates.
func compileQuery(source string, lang *Language, opts queryCompileOptions) (*Query, error) {
	view, _, _ := ccoreQueryLanguageFor(lang)
	if view == nil {
		return nil, errors.New("query: no language")
	}
	core, compileErr := query.CompileWithOptions(view, source, query.CompileOptions{
		AllowImpossiblePatterns:   !opts.strictPatternValidation,
		CheckSupertypeSubtypes:    true,
		RefuseMisplacedPredicates: true,
		KeepNestedBranches:        true,
	})
	if compileErr != nil {
		return nil, compileErr.Describe(source)
	}
	q := &Query{
		source: source, lang: lang, core: core,
		captures: make([]string, core.CaptureCount()),
		patterns: make([]queryPattern, core.PatternCount()),
	}
	for i := range q.captures {
		q.captures[i] = core.CaptureNameForID(uint32(i))
	}
	for i := range q.patterns {
		if err := q.patterns[i].addPredicates(core, core.PredicatesForPattern(uint32(i))); err != nil {
			line, _ := query.Position(source, int(core.PatternStartByte(uint32(i))))
			return nil, fmt.Errorf("query: %w in the pattern at line %d", err, line)
		}
	}
	q.highlightPriorities = computeHighlightPatternPriorities(q.patterns)
	q.highlightPrioritiesReady = true
	return q, nil
}

// queryPattern holds what the engine needs of a pattern beyond the steps, which
// internal/query runs.
type queryPattern struct {
	predicates []QueryPredicate
	// captureIDs holds the ids of the left and the right capture of each predicate, or NoStep.
	captureIDs           [][2]uint16
	hasNonNodePredicates bool // one reads the text of captures, or counts them
	hasNodePredicates    bool // one looks at the parents of captures
	hasDirectives        bool // one changes or drops captures
}

// addPredicates reads the predicates of a pattern from the steps that the compiler made of
// them.
func (p *queryPattern) addPredicates(core *query.Query, steps []query.PredicateStep) error {
	for len(steps) > 0 {
		end := slices.IndexFunc(steps, func(s query.PredicateStep) bool { return s.Type == query.PredicateStepDone })
		ids := [2]uint16{query.NoStep, query.NoStep}
		var args []predicateArg
		for _, step := range steps[1:end] {
			if step.Type != query.PredicateStepCapture {
				args = append(args, predicateArg{text: core.StringValueForID(step.ValueID)})
				continue
			}
			args = append(args, predicateArg{core.CaptureNameForID(step.ValueID), true})
			if ids[0] == query.NoStep {
				ids[0] = uint16(step.ValueID)
			} else if ids[1] == query.NoStep {
				ids[1] = uint16(step.ValueID)
			}
		}
		pred, err := newQueryPredicate(core.StringValueForID(steps[0].ValueID), args)
		if err != nil {
			return err
		}
		p.predicates = append(p.predicates, pred)
		p.captureIDs = append(p.captureIDs, ids)
		switch pred.kind {
		case predicateIs, predicateIsNot, predicateSet:
		case predicateOffset, predicateSelectAdjacent, predicateStrip:
			p.hasDirectives = true
		case predicateHasAncestor, predicateNotHasAncestor, predicateHasParent, predicateNotHasParent:
			p.hasNodePredicates = true
		default:
			p.hasNonNodePredicates = true
		}
		steps = steps[end+1:]
	}
	return nil
}

// queryPredicateForms lists the predicates and directives by name, with the arguments that
// they take.
var queryPredicateForms = map[string]struct {
	kind queryPredicateType
	args string
}{
	"eq?":               {predicateEq, `@capture "text"|@capture`},
	"not-eq?":           {predicateNotEq, `@capture "text"|@capture`},
	"any-eq?":           {predicateAnyEq, `@capture "text"|@capture`},
	"any-not-eq?":       {predicateAnyNotEq, `@capture "text"|@capture`},
	"match?":            {predicateMatch, `@capture "regex"`},
	"not-match?":        {predicateNotMatch, `@capture "regex"`},
	"any-match?":        {predicateAnyMatch, `@capture "regex"`},
	"any-not-match?":    {predicateAnyNotMatch, `@capture "regex"`},
	"lua-match?":        {predicateLuaMatch, `@capture "pattern"`},
	"not-lua-match?":    {predicateNotMatch, `@capture "pattern"`},
	"contains?":         {predicateMatch, `@capture "text"`},
	"not-contains?":     {predicateNotMatch, `@capture "text"`},
	"any-of?":           {predicateAnyOf, `@capture "text"...`},
	"not-any-of?":       {predicateNotAnyOf, `@capture "text"...`},
	"has-ancestor?":     {predicateHasAncestor, `@capture type...`},
	"not-has-ancestor?": {predicateNotHasAncestor, `@capture type...`},
	"has-parent?":       {predicateHasParent, `@capture type...`},
	"not-has-parent?":   {predicateNotHasParent, `@capture type...`},
	"is?":               {predicateIs, `[@capture] property`},
	"is-not?":           {predicateIsNot, `[@capture] property`},
	"set!":              {predicateSet, `[@capture] key [value|@capture]`},
	"offset!":           {predicateOffset, `@capture row column row column`},
	"select-adjacent!":  {predicateSelectAdjacent, `@capture @capture`},
	"strip!":            {predicateStrip, `@capture "regex"`},
	"count?":            {predicateCount, `@capture ">"|"<"|">="|"<="|"=="|"!=" number`},
	"is-exported?":      {predicateIsExported, `@capture`},
}

// predicateArg is an argument of a predicate: text, or the name of a capture.
type predicateArg struct {
	text    string
	capture bool
}

// newQueryPredicate checks the arguments of a predicate and prepares them.
func newQueryPredicate(name string, args []predicateArg) (QueryPredicate, error) {
	form, ok := queryPredicateForms[name]
	if !ok {
		return QueryPredicate{}, fmt.Errorf("unsupported predicate %q", "#"+name)
	}
	p := QueryPredicate{kind: form.kind}
	var texts []string
	shape := make([]byte, 0, 8) // c for a capture, t for text
	for _, arg := range args {
		switch {
		case !arg.capture:
			shape, texts = append(shape, 't'), append(texts, arg.text)
			continue
		case p.leftCapture == "":
			p.leftCapture = arg.text
		default:
			p.rightCapture = arg.text
		}
		shape = append(shape, 'c')
	}

	var err error
	switch form.kind {
	case predicateEq, predicateNotEq, predicateAnyEq, predicateAnyNotEq:
		if ok = string(shape) == "ct" || string(shape) == "cc"; ok && texts != nil {
			p.literal = texts[0]
		}
	case predicateMatch, predicateNotMatch, predicateAnyMatch, predicateAnyNotMatch, predicateLuaMatch, predicateStrip:
		if ok = string(shape) == "ct"; !ok {
			break
		}
		p.literal = texts[0]
		switch name {
		case "lua-match?", "not-lua-match?":
			p.regex, err = luapattern.Compile(p.literal)
		case "contains?", "not-contains?":
			p.regex, err = regexp.Compile(regexp.QuoteMeta(p.literal))
		default:
			p.regex, err = regexp.Compile(p.literal)
		}
		if err != nil {
			return QueryPredicate{}, fmt.Errorf("invalid pattern of #%s: %w", name, err)
		}
	case predicateAnyOf, predicateNotAnyOf, predicateHasAncestor, predicateNotHasAncestor, predicateHasParent, predicateNotHasParent:
		ok = strings.HasPrefix(string(shape), "ct") && p.rightCapture == ""
		p.values = texts
	case predicateIs, predicateIsNot:
		if ok = texts != nil && p.rightCapture == ""; ok {
			p.property = texts[0]
		}
	case predicateSet:
		if ok = strings.HasPrefix(string(shape), "t") || strings.HasPrefix(string(shape), "ct"); ok {
			p.literal, p.values = texts[0], append(p.values, texts[1:]...)
		}
	case predicateSelectAdjacent:
		ok = string(shape) == "cc"
	case predicateOffset:
		ok = string(shape) == "ctttt"
		for i := 0; ok && i < len(p.offset); i++ {
			p.offset[i], err = strconv.Atoi(texts[i])
			ok = err == nil
		}
	case predicateCount:
		if ok = string(shape) == "ctt" && slices.Contains([]string{">", "<", ">=", "<=", "==", "!="}, texts[0]); ok {
			p.countOp = texts[0]
			p.countValue, err = strconv.Atoi(texts[1])
			ok = err == nil
		}
	case predicateIsExported:
		ok = string(shape) == "c"
	}
	if !ok {
		return QueryPredicate{}, fmt.Errorf("wrong arguments of #%s, use (#%s %s)", name, name, form.args)
	}
	return p, nil
}
