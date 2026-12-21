package engine

import (
	"fmt"
	"strings"
)

// Exported option-config aliases for root facade forwarding without allocating
// intermediate option slices.
type (
	ParseConfig         = parseConfig
	ParserPoolConfig    = parserPoolConfig
	QueryCompileOptions = queryCompileOptions
)

// ParseWithConfig executes ParseWith using a pre-populated ParseConfig.
func (p *Parser) ParseWithConfig(source []byte, cfg *ParseConfig) (ParseResult, error) {
	if cfg == nil {
		return p.parseWith(source, parseConfig{})
	}
	return p.parseWith(source, *cfg)
}

// ParseWithStrictConfig executes ParseWithStrict using a pre-populated ParseConfig.
func (p *Parser) ParseWithStrictConfig(source []byte, cfg *ParseConfig) (ParseResult, error) {
	var c parseConfig
	if cfg != nil {
		c = *cfg
	}
	result, err := p.parseWith(source, c)
	if err != nil {
		return result, err
	}
	if stoppedErr := parseStoppedEarlyError(result.Tree); stoppedErr != nil {
		return result, stoppedErr
	}
	return result, nil
}

// ParseWithConfig delegates to a pooled Parser.ParseWithConfig call.
func (pp *ParserPool) ParseWithConfig(source []byte, cfg *ParseConfig) (ParseResult, error) {
	p := pp.checkout()
	if p == nil {
		return ParseResult{}, ErrNoLanguage
	}
	defer pp.release(p)
	return p.ParseWithConfig(source, cfg)
}

// ParseWithStrictConfig delegates to a pooled Parser.ParseWithStrictConfig call.
func (pp *ParserPool) ParseWithStrictConfig(source []byte, cfg *ParseConfig) (ParseResult, error) {
	p := pp.checkout()
	if p == nil {
		return ParseResult{}, ErrNoLanguage
	}
	defer pp.release(p)
	return p.ParseWithStrictConfig(source, cfg)
}

// NewParserPoolWithConfig creates a ParserPool from a pre-populated config.
func NewParserPoolWithConfig(lang *Language, cfg *ParserPoolConfig) *ParserPool {
	var c parserPoolConfig
	if cfg != nil {
		c = *cfg
	}
	pp := &ParserPool{
		language:        lang,
		logger:          c.logger,
		hostLogger:      c.hostLogger,
		timeoutMicros:   c.timeoutMicros,
		included:        append([]Range(nil), c.included...),
		parseWorkLimits: c.parseWorkLimits,
		memoryBudget:    c.memoryBudget,
	}
	pp.pool.New = func() any {
		p := NewParser(pp.language)
		pp.applyDefaults(p)
		return p
	}
	return pp
}

// NewQueryWithConfig compiles a query using a pre-populated QueryCompileOptions.
func NewQueryWithConfig(source string, lang *Language, cfg *QueryCompileOptions) (*Query, error) {
	p := &queryParser{
		input: source,
		lang:  lang,
		q: &Query{
			captures: []string{},
			source:   source,
			lang:     lang,
		},
	}
	if err := p.parse(); err != nil {
		return nil, err
	}
	if cfg != nil && cfg.strictPatternValidation {
		if issues := ValidateQueryPatterns(lang, p.q); len(issues) > 0 {
			return nil, fmt.Errorf("%s", issues[0].String())
		}
	}
	return p.q, nil
}

// NewHighlighterWithApply constructs a Highlighter and runs apply before
// loading registered injection queries.
func NewHighlighterWithApply(lang *Language, highlightQuery string, apply func(*Highlighter)) (*Highlighter, error) {
	q, err := NewQuery(highlightQuery, lang)
	if err != nil {
		return nil, err
	}
	disableNonHighlightCaptures(q)

	h := &Highlighter{
		parser: NewParser(lang),
		query:  q,
		lang:   lang,
	}
	if apply != nil {
		apply(h)
	}
	if lang != nil {
		if spec, ok := lookupHighlighterInjection(lang.langName()); ok {
			injQ, injErr := NewQuery(spec.Query, lang)
			if injErr != nil {
				return nil, fmt.Errorf("highlighter injection query for %q: %w", lang.langName(), injErr)
			}
			h.injectionQuery = injQ
			h.injectionResolver = spec.ResolveLanguage
			h.childQueries = make(map[childQueryKey]*Query)
		}
	}
	return h, nil
}

// NewTaggerWithApply constructs a Tagger and runs apply on the new instance.
func NewTaggerWithApply(lang *Language, tagsQuery string, apply func(*Tagger)) (*Tagger, error) {
	q, err := NewQuery(tagsQuery, lang)
	if err != nil {
		return nil, err
	}
	tg := &Tagger{
		parser: NewParser(lang),
		query:  q,
		lang:   lang,
	}
	if apply != nil {
		apply(tg)
	}
	return tg, nil
}

// NewOutlinerWithApply constructs an Outliner and runs apply before validating
// owner rules and compiling the tags query.
func NewOutlinerWithApply(lang *Language, tagsQuery string, apply func(*Outliner)) (*Outliner, error) {
	if lang == nil {
		return nil, errOutlineNilLanguage
	}
	o := &Outliner{lang: lang}
	if apply != nil {
		apply(o)
	}
	if err := validateOutlineOwnerRules(o.ownerRules); err != nil {
		return nil, err
	}
	if strings.TrimSpace(tagsQuery) == "" {
		o.queryEmpty = true
		return o, nil
	}
	q, err := NewQuery(tagsQuery, lang)
	if err != nil {
		return nil, err
	}
	o.query = q
	return o, nil
}
