//go:build (!grammar_subset || grammar_subset_caddy) && !gotreesitter_no_copyleft

// SPDX-License-Identifier: GPL-3.0
// SPDX-FileCopyrightText: Vladimir "opa-oz" Levin <opaozhub@gmail.com>
//
// This file is a hand-written Go port of tree-sitter-caddy's external
// scanner (src/scanner.c at the commit pinned below), which upstream ships
// under GPL-3.0 (see grammar.js's `@license GPL-3.0` tag). gotreesitter's
// own code is MIT-licensed (see LICENSE); this file is the one exception,
// tracked in licenses/grammars.json and docs/licensing.md. The
// gotreesitter_no_copyleft build tag excludes this file; see
// caddy_no_copyleft_stub.go.
//
// Upstream: https://github.com/opa-oz/tree-sitter-caddy
// Commit:   2b0dd9066900568a3d6b33dc51d2e271cb48bd92

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the caddy grammar. This is the external index
// (the position of the token in the grammar's `externals: [...]` list),
// which is exactly what tree-sitter's `valid_symbols` array and C's
// `result_symbol` enum are indexed by. The external index is stable across a
// blob regen as long as the externals list itself does not reorder;
// concrete numeric gotreesitter.Symbol IDs are NOT stable (they shift
// whenever the grammar's total symbol count changes), so this scanner never
// hardcodes them -- see the symbols field on CaddyExternalScanner below.
const (
	caddyTokNewline = 0
	caddyTokIndent  = 1
	caddyTokDedent  = 2
	caddyTokenCount = 3
)

// caddyDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped caddy.bin assigns to each external, in caddyTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with the values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var caddyDefaultSymTable = [caddyTokenCount]gotreesitter.Symbol{
	37, // _newline
	38, // _indent
	39, // _dedent
}

// caddyExternalScannerSpec records the source contract for this hand-written
// port, so updater tooling can tell a grammar-only upstream change apart
// from one that also touches the external scanner or its token list. Its
// Externals list is also the binding source for ExternalScannerForLanguage:
// index i here is scanner token index i (caddyTok* order).
var caddyExternalScannerSpec = ExternalScannerSpec{
	Language:       "caddy",
	UpstreamRepo:   "https://github.com/opa-oz/tree-sitter-caddy",
	UpstreamCommit: "2b0dd9066900568a3d6b33dc51d2e271cb48bd92",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "16391c3eb44eb5d72a1b5f9833098b5d5e954a50047cf06e6eac9d4295dcbb68"},
		{Path: "src/scanner.c", SHA256: "cb8a1cb4d712f7afee596cebd92bf1616827c7cd86b3088a4aeeade20f5a59d3"},
	},
	Externals: []string{
		"_newline",
		"_indent",
		"_dedent",
	},
}

// registerCaddyScanner registers the caddy scanner's spec and scan mode.
// RegisterCaddySupport calls it; see support_caddy.go.
func registerCaddyScanner() {
	RegisterExternalScannerSpec(caddyExternalScannerSpec)
	// Checked against the pinned C scanner (cgo_harness scandiff, 200,000 calls).
	scanmode.RegisterScanner(CaddyExternalScanner{}, (*caddyScannerState)(nil), func(v any) (any, []byte, bool) {
		s := v.(CaddyExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(CaddyExternalScanner), right.(CaddyExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// caddyMaxIndentDepth caps the indent stack the same way upstream commit
// f784fd1 (tree-sitter-caddy) does with its MAX_INDENT_DEPTH macro. The cap
// stops a crafted input with excessive indentation from growing the stack
// without bound.
const caddyMaxIndentDepth = 1024

type caddyScannerState struct {
	indents                 []uint16
	serializationIncomplete bool
}

// CheckpointIncomplete reports whether the last Serialize call omitted state or
// exceeded the pinned C serialization limit or output buffer.
func (s *caddyScannerState) CheckpointIncomplete() bool {
	return s != nil && s.serializationIncomplete
}

// CaddyExternalScanner implements gotreesitter.ExternalScanner for
// tree-sitter-caddy. Handles _newline, _indent, and _dedent tokens for
// indentation tracking.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type CaddyExternalScanner struct {
	symbols         [caddyTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds this scanner's token indices to lang's
// concrete external symbol IDs, positionally, via caddyExternalScannerSpec.
func (CaddyExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := CaddyExternalScanner{symbols: caddyDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, caddyExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (CaddyExternalScanner) Create() any {
	return &caddyScannerState{indents: []uint16{0}}
}

func (CaddyExternalScanner) Destroy(payload any) {}

// Serialize matches tree_sitter_caddy_external_scanner_serialize (C/src/scanner.c:63-76).
func (CaddyExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*caddyScannerState)
	s.serializationIncomplete = false
	size := 0
	limit := len(buf)
	if limit > 1024 {
		limit = 1024
	}
	if len(s.indents) > 1 && len(s.indents)-1 > limit {
		s.serializationIncomplete = true
	}
	for i := 1; i < len(s.indents) && size < limit; i++ {
		if s.indents[i] > 0xFF {
			s.serializationIncomplete = true
		}
		buf[size] = byte(s.indents[i])
		size++
	}
	return size
}

// Deserialize matches tree_sitter_caddy_external_scanner_deserialize (C/src/scanner.c:78-95).
func (CaddyExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*caddyScannerState)
	s.serializationIncomplete = false
	s.indents = s.indents[:0]
	s.indents = append(s.indents, 0)
	// tree-sitter-caddy commit f784fd1 caps the number of indents restored
	// from a serialized buffer at caddyMaxIndentDepth-1, mirroring the same
	// cap Scan enforces below.
	maxPush := len(buf)
	if maxPush > caddyMaxIndentDepth-1 {
		maxPush = caddyMaxIndentDepth - 1
	}
	for _, b := range buf[:maxPush] {
		s.indents = append(s.indents, uint16(b))
	}
}

// Scan matches tree_sitter_caddy_external_scanner_scan (C/src/scanner.c:104-151).
func (s CaddyExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	state := payload.(*caddyScannerState)
	if len(s.externalToToken) > 0 {
		var semanticValid [caddyTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(s.externalToToken) {
				continue
			}
			tokenIdx := s.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < caddyTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	syms := s.symbolTable()

	if lexer.Lookahead() == '\n' {
		if caddyValid(validSymbols, caddyTokNewline) {
			lexer.Advance(true)
			lexer.SetResultSymbol(syms[caddyTokNewline])
			return true
		}
		return false
	}

	if lexer.Lookahead() != 0 && lexer.Column() == 0 {
		var indentLen uint32

		// Indent/dedent tokens are zero-width at column 0 (C/src/scanner.c:119-120).
		lexer.MarkEnd()

		for {
			ch := lexer.Lookahead()
			if ch == ' ' {
				indentLen++
				lexer.Advance(true)
			} else if ch == '\t' {
				indentLen += 8
				lexer.Advance(true)
			} else {
				break
			}
		}

		top := uint32(state.indents[len(state.indents)-1])
		if indentLen > top && caddyValid(validSymbols, caddyTokIndent) {
			// tree-sitter-caddy commit f784fd1: only grow the indent stack
			// while it stays below caddyMaxIndentDepth, guarding against
			// unbounded memory growth from pathological indentation.
			if len(state.indents) < caddyMaxIndentDepth {
				state.indents = append(state.indents, uint16(indentLen))
				lexer.SetResultSymbol(syms[caddyTokIndent])
				return true
			}
		}
		if indentLen < top && caddyValid(validSymbols, caddyTokDedent) {
			state.indents = state.indents[:len(state.indents)-1]
			lexer.SetResultSymbol(syms[caddyTokDedent])
			return true
		}
	}

	return false
}

func (s CaddyExternalScanner) symbolTable() *[caddyTokenCount]gotreesitter.Symbol {
	if s.symbols == ([caddyTokenCount]gotreesitter.Symbol{}) {
		return &caddyDefaultSymTable
	}
	return &s.symbols
}

func caddyValid(validSymbols []bool, idx int) bool {
	return idx >= 0 && idx < len(validSymbols) && validSymbols[idx]
}
