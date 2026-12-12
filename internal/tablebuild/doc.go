// Package tablebuild builds the parse tables of a tree-sitter grammar the way
// the tree-sitter generator (release v0.27.1, crates/generate) builds them. It
// is a function-by-function port. Each Go function sits beside a comment that
// names the generator function it ports as "file.rs: fn name", in the order of
// the Rust file, so that the two can be read side by side. The tree-sitter
// generator is MIT-licensed; LICENSE in this folder holds its notice.
//
// The package reads what internal/lexbuild prepares. lexbuild ports the
// generator's front end up to flattening and token expansion; this package
// ports the rest of the prepared grammar:
//
//	prepare_grammar/extract_default_aliases.rs: fn extract_default_aliases (aliases.go)
//	prepare_grammar/process_inlines.rs: fn process_inlines (inlines.go)
//	node_types.rs: fn get_variable_info, fn get_supertype_symbol_map (varinfo.go)
//	prepare_grammar.rs: fn prepare_grammar, the last two steps (prepare.go)
//
// and the canonical LR(1) search that builds the raw parse table:
//
//	build_tables/item.rs: item keys, parse items, lookahead sets, item sets (item.go)
//	build_tables/item_set_builder.rs: fn new, transitive_closure, add_item (closure.go)
//	build_tables/build_parse_table.rs: fn build, add_parse_state, add_actions (parse_table.go)
//	build_tables/build_parse_table.rs: fn handle_conflict, compare_precedence,
//	  get_auxiliary_node_info (conflict.go)
//	build_tables/build_parse_table.rs: fn get_production_id (prodinfo.go)
//	build_tables.rs: fn build_tables up to populate_used_symbols, fn
//	  populate_error_state, fn populate_used_symbols (error_state.go)
//
// The parse table that BuildRawTables returns is the generator's table
// before ActionListPool::intern_table and minimize_parse_table: states in
// the order the search creates them, production infos in the order the
// search first reduces them, and the used symbols.
//
// The passes after the search:
//
//	tables.rs: struct ActionListId, struct ActionListPool (intern_table,
//	  canonicalize), ParseState::referenced_states,
//	  update_nonterminal_references, remap_terminal_references (action_lists.go)
//	build_tables/minimize_parse_table.rs: fn minimize_parse_table,
//	  remove_unit_reductions (unit_reductions.go), merge_compatible_states,
//	  states_conflict, state_successors_differ, entries_conflict,
//	  token_conflicts (merge.go), remove_unused_states,
//	  reorder_states_by_descending_size (reorder.go)
//	dedup.rs: fn split_state_id_groups (merge.go)
//	build_tables.rs: fn build_tables after populate_used_symbols, fn
//	  mark_fragile_tokens (build_tables.go)
//	build_tables/build_lex_table.rs: fn build_lex_table, the part that reads
//	  the parse states; build_tables.rs: fn populate_external_lex_states
//	  (lex.go)
//	core::slice::sort::unstable (Rust standard library): the sort of
//	  reorder_states_by_descending_size (width_order.go)
//
// internal/lexbuild ports the rest of the lex stage: merge_token_set and the
// lex table builder, minimize_lex_table, sort_states, the large character
// sets, and the overlap test that mark_fragile_tokens reads
// (lexbuild.Analysis.Fragile). The generator chains the reserved words of a
// parse state to its terminal entries before it merges token sets; lex.go
// builds those sets, because the parse states live here.
//
// Then the numbering of render.rs (layout.go, and lex_layout.go for the lex
// functions, the lex modes and the external scanner tables), with a
// conversion of its result into a *gotreesitter.Language (language.go).
// BuildTables with OptMergeStates and RenderTables give the tables of the
// generator's parser.c; with OptLevel 0 they give the tables that the
// generator writes with --disable-optimizations. Render numbers the parse
// table alone.
//
// The subpackage ref reads the output of the unmodified generator (parser.c,
// parser-noopt.c and the node types file) as canonical records per layer, and
// names the first record where a build differs from it.
//
// # Order
//
// Where the generator iterates a hash map or orders by an interned string id,
// the port iterates in a defined order and the comment at that place says why
// the order cannot change a result. One case reaches a value: the generator
// orders the child types of a variable (node_types.rs: enum ChildType, derived
// Ord) by the intern id of an alias name, that is by the position where the
// grammar reader first met the string. The port orders aliases by name. The
// lists hold the same members; every reader of them (node types, the
// supertype map of render.rs, the production infos of build_parse_table.rs)
// uses them as sets.
//
// # Size limits
//
// The passes of this package are polynomial in the size of the prepared
// grammar, except the expansion of inline rules, which can grow exponentially
// with the number of inlined steps in one production, and the canonical
// LR(1) search, whose state count can grow exponentially with the grammar.
// The inline expansion counts the production steps it builds and the steps
// of its work list, and refuses a production built by inlining that is
// wider than the uint16 child count of a reduce action before allocating
// it. The item keys count their (production, dot) pairs before allocating
// them. The closure precomputation counts its follow frames, production
// inspections, inline alternatives and membership probes, and checks its
// retained additions before appending each one. The removal of redundant
// default aliases compares each
// aliased step with every other production of its rule, so it is quadratic
// in the productions of one rule; it counts its comparisons. The search
// counts the states it creates, the table entries it writes, the items its
// closures insert and the distinct lookahead sets it interns. The merge of
// compatible states compares the states of one core in pairs, so it is
// quadratic in the states of one core, and it repeats its split until no
// group splits; it counts the pairs it compares and the states and groups
// each split visits. The marking of fragile tokens compares the valid
// terminals of each state in pairs; it counts the square of their number
// per state. Each count returns a *lexbuild.SizeError before it passes its
// limit:
//
//	production steps built by inlining: 1,048,576
//	production steps held while inlining one step of one production: 1,048,576
//	steps in one production built by inlining: 65,535
//	steps of the inline work list: 67,108,864
//	steps compared while removing redundant default aliases: 1,073,741,824
//	(production, dot) item keys: 8,388,608
//	steps of the closure precomputation: 67,108,864
//	closure additions retained by the closure precomputation: 8,388,608
//	parse states before merging: 524,288
//	entries of the parse table before merging: 33,554,432
//	item insertions by the closures of the parse states: 268,435,456
//	distinct lookahead sets: 262,144
//	state pairs compared and states visited while merging parse states: 1,073,741,824
//	terminal pairs compared while marking fragile tokens: 1,073,741,824
//
// The limits were not all measured over the bundled grammars. Two of them
// were raised after measuring seven grammars with every limit lifted
// (TestBudgetProbe_RealGrammars): the merge work reaches 325,970,969 on ada
// and the entries of the parse table reach 14,799,182 on nim, so each of
// those two limits is the next power of two at least twice the largest
// measured peak. No other measured grammar passes any other limit of this
// package or of internal/lexbuild. The item-key and closure-precomputation
// limits were set from the same probe: over those seven grammars the
// (production, dot) pairs reach 70,728 on scala, the steps of the closure
// precomputation reach 1,310,050 on verilog and its retained additions
// 76,270 on verilog, so each limit is more than 50 times the largest
// measured peak. The production-width limit is the uint16 child count
// of a reduce action. The limits for production steps built by
// inlining and for production steps held while inlining one step of
// one production equal lexbuild's limit on the production steps
// retained while flattening rules. On the pinned grammar of the
// largest reference grammar (116 rules, 7 inlined) the values reached
// are: production steps built by inlining 705,
// production steps held while inlining one step of one production 12,
// steps in one production built by inlining 6,
// steps of the inline work list 2,319, and
// steps compared while removing redundant default aliases 173
// (TestL1 prints them), and the search reaches 7,906 states, 160,191
// entries, 363,376 closure insertions
// and 309 lookahead sets (TestL2 prints them); each limit of the search is
// more than 50 times that grammar's value. Its merge counts 414,621 (TestL4
// prints it), about 1/2,590 of the limit; each count costs at most one
// comparison of two states' entries. The marking of fragile tokens counts
// 750,424 on that grammar and 1,767,054 on the largest count of the reference
// set (markdown_inline; TestL5 prints them), about 1/600 of the limit. At the limits the
// entries alone take about 2.4 GB (about 72 bytes each); this is an estimate
// from the type sizes, not a measurement. The other passes of the lex stage
// are linear in the parse states and their entries, or count their work
// against the budgets of internal/lexbuild (the grouping of token sets, the
// lex states, the rendering of lex states).
package tablebuild
