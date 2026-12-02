package engine

// TokenSourceCapabilities is implemented by root's adapter around a caller's
// gotreesitter.TokenSource so internal/engine observes the exact set of
// optional TokenSource interfaces implemented by the caller's concrete value
// without falsely claiming unimplemented interfaces.
type TokenSourceCapabilities interface {
	TokenSource
	Close()
	HasClose() bool
	Reset(source []byte)
	HasReset() bool
	SetParserState(state StateID)
	HasSetParserState() bool
	SetGLRStates(states []StateID)
	HasSetGLRStates() bool
	SkipToByte(offset uint32) Token
	HasByteSkip() bool
	SkipToByteWithPoint(offset uint32, pt Point) Token
	HasPointSkip() bool
	SupportsIncrementalReuse() bool
	HasIncrementalReuse() bool
	RebuildTokenSource(source []byte, lang *Language) (TokenSource, error)
	HasRebuilder() bool
}

// CoreScanTokenSource is the exported alias of the trusted core-scan token
// source wrapper so root's coresource.Mint shim can mint and unwrap it without
// exposing the wrapper type in the public gotreesitter API.
type CoreScanTokenSource = coreScanTokenSource

// MintCoreScanTokenSource returns fallback marked for the core scan provider,
// or nil if fallback is nil.
func MintCoreScanTokenSource(fallback TokenSource, lang *Language, src []byte) *CoreScanTokenSource {
	if fallback == nil {
		return nil
	}
	if t, ok := fallback.(*coreScanTokenSource); ok && t != nil {
		fallback = t.fallback
	}
	return &coreScanTokenSource{fallback: fallback, lang: lang, src: src}
}

func tsClose(ts TokenSource) {
	if ts == nil {
		return
	}
	if c, ok := ts.(TokenSourceCapabilities); ok {
		if c.HasClose() {
			c.Close()
		}
		return
	}
	if c, ok := ts.(closeableTokenSource); ok {
		c.Close()
	}
}

func tsReset(ts TokenSource, source []byte) bool {
	if ts == nil {
		return false
	}
	if c, ok := ts.(TokenSourceCapabilities); ok {
		if c.HasReset() {
			c.Reset(source)
			return true
		}
		return false
	}
	if r, ok := ts.(resettableTokenSource); ok {
		r.Reset(source)
		return true
	}
	return false
}

func tsSetParserState(ts TokenSource, state StateID) {
	if ts == nil {
		return
	}
	if c, ok := ts.(TokenSourceCapabilities); ok {
		if c.HasSetParserState() {
			c.SetParserState(state)
		}
		return
	}
	if s, ok := ts.(interface{ SetParserState(StateID) }); ok {
		s.SetParserState(state)
	}
}

func tsSetGLRStates(ts TokenSource, states []StateID) {
	if ts == nil {
		return
	}
	if c, ok := ts.(TokenSourceCapabilities); ok {
		if c.HasSetGLRStates() {
			c.SetGLRStates(states)
		}
		return
	}
	if s, ok := ts.(interface{ SetGLRStates([]StateID) }); ok {
		s.SetGLRStates(states)
	}
}

func tsStateSetter(ts TokenSource) (interface{ SetParserState(StateID) }, bool) {
	if ts == nil {
		return nil, false
	}
	if c, ok := ts.(TokenSourceCapabilities); ok {
		if c.HasSetParserState() {
			return c, true
		}
		return nil, false
	}
	s, ok := ts.(interface{ SetParserState(StateID) })
	return s, ok
}

func tsGLRStateSetter(ts TokenSource) (interface{ SetGLRStates([]StateID) }, bool) {
	if ts == nil {
		return nil, false
	}
	if c, ok := ts.(TokenSourceCapabilities); ok {
		if c.HasSetGLRStates() {
			return c, true
		}
		return nil, false
	}
	s, ok := ts.(interface{ SetGLRStates([]StateID) })
	return s, ok
}

func tsByteSkipper(ts TokenSource) (ByteSkippableTokenSource, bool) {
	if ts == nil {
		return nil, false
	}
	if c, ok := ts.(TokenSourceCapabilities); ok {
		if c.HasByteSkip() {
			return c, true
		}
		return nil, false
	}
	s, ok := ts.(ByteSkippableTokenSource)
	return s, ok
}

func tsPointSkipper(ts TokenSource) (PointSkippableTokenSource, bool) {
	if ts == nil {
		return nil, false
	}
	if c, ok := ts.(TokenSourceCapabilities); ok {
		if c.HasPointSkip() {
			return c, true
		}
		return nil, false
	}
	s, ok := ts.(PointSkippableTokenSource)
	return s, ok
}

func tsSupportsIncrementalReuse(ts TokenSource) (bool, bool) {
	if ts == nil {
		return false, false
	}
	if c, ok := ts.(TokenSourceCapabilities); ok {
		if c.HasIncrementalReuse() {
			return c.SupportsIncrementalReuse(), true
		}
		return false, false
	}
	r, ok := ts.(IncrementalReuseTokenSource)
	if !ok {
		return false, false
	}
	return r.SupportsIncrementalReuse(), true
}

func tsRebuild(ts TokenSource, source []byte, lang *Language) (TokenSource, error) {
	if ts == nil {
		return nil, errNoTokenSourceRebuilder
	}
	if c, ok := ts.(TokenSourceCapabilities); ok {
		if c.HasRebuilder() {
			return c.RebuildTokenSource(source, lang)
		}
		return nil, errNoTokenSourceRebuilder
	}
	if r, ok := ts.(TokenSourceRebuilder); ok {
		return r.RebuildTokenSource(source, lang)
	}
	return nil, errNoTokenSourceRebuilder
}
