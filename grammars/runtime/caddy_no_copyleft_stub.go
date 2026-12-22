//go:build (!grammar_subset || grammar_subset_caddy) && gotreesitter_no_copyleft

package grammarruntime

// RegisterCaddySupport is a no-op under gotreesitter_no_copyleft: it keeps
// the symbol builtin_scanners_gen.go's unconditional call site needs, but
// drops caddy_scanner.go (excluded by this same build tag; see its header)
// and never registers the caddy external scanner or its generated lex
// tables, so the linker drops those tables too. The build embeds no caddy
// table, so only a program that imports the standalone grammars/caddy package,
// which brings its own table, can load the grammar. Every
// _newline/_indent/_dedent external token then goes unhandled, so caddy
// parses degrade instead of erroring. See docs/licensing.md.
func RegisterCaddySupport() {}
