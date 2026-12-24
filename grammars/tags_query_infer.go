package grammars

import (
	"strings"
	"sync"

	"github.com/odvcencio/gotreesitter"
)

type tagsQueryPattern struct {
	Query   string
	Symbols []string
}

// inferredTagsQueryCache caches inferredTagsQuery's result by language
// name. Each value also records the registration generation
// (LangEntry.gen) of the entry it was inferred for: Register drops a
// re-registered name's entry, but a stale copy taken before the
// re-registration carries the old generation, so a cached value whose
// gen differs from the entry's gen is treated as a miss and recomputed.
// Keying on gen instead of the loaded *Language means a cached value
// never keeps a grammar alive after the loader evicts it (and a hit
// needs no loader call at all, so an evicted grammar is not reloaded).
var inferredTagsQueryCache sync.Map // map[string]inferredTagsQueryCacheEntry

type inferredTagsQueryCacheEntry struct {
	gen   uint64
	query string
}

// inferredTagsQueryOverrides holds the tags queries of the languages for which the shared
// table below misses or misnames definitions. Those of the most used languages are in
// tags_query_core.go.
//
// Impossible-pattern fixes (2026-08-11): C rejects a whole query if one of its patterns can
// never match in the grammar ("Impossible pattern"), and it reports only the first such
// pattern. The queries of go, python, javascript, typescript, tsx, rust, java, c, cpp,
// c_sharp and lua were then checked pattern by pattern; the test file
// roottest/query/query_impossible_pattern_test.go lists what was removed.
// TestOutlineOracleDifferential in cgo_harness compiles these queries in C and compares what
// they find.
var inferredTagsQueryOverrides = map[string]string{
	"less": "(call_expression name: (function_name) @name) @reference.call",
	// BitBake uses python_identifier (not identifier) inside embedded Python calls
	// and python_function_definition, so the shared (call (identifier)) rule is an
	// impossible pattern for it.
	"bitbake": strings.Join([]string{
		"(function_definition (identifier) @name) @definition.function",
		"(python_function_definition name: (python_identifier) @name) @definition.function",
		"(call function: (python_identifier) @name) @reference.call",
		"(call function: (attribute attribute: (python_identifier) @name)) @reference.call",
	}, "\n"),
	// Cairo 0's type_definition holds an identifier (not type_identifier), so the
	// shared (type_definition (type_identifier)) rule is an impossible pattern for it.
	"cairo": strings.Join([]string{
		"(function_definition (identifier) @name) @definition.function",
		"(struct_definition (identifier) @name) @definition.struct",
		"(struct_item name: (type_identifier) @name) @definition.struct",
		"(enum_item name: (type_identifier) @name) @definition.type",
		"(trait_item name: (type_identifier) @name) @definition.interface",
		"(type_definition (identifier) @name) @definition.type",
		"(type_item name: (type_identifier) @name) @definition.type",
		"(call_expression function: (identifier) @name) @reference.call",
	}, "\n"),
	// Gleam's type_definition holds a type_name, not a bare type_identifier, so
	// the shared type_definition rule is an impossible pattern for it. These
	// rows follow the upstream tags query without its predicates.
	"gleam": strings.Join([]string{
		"(function name: (identifier) @name) @definition.function",
		"(external_function name: (identifier) @name) @definition.function",
		"(type_definition (type_name name: (type_identifier) @name)) @definition.type",
		"(external_type (type_name name: (type_identifier) @name)) @definition.type",
		"(function_call function: (identifier) @name) @reference.call",
	}, "\n"),
	// Hack's call_expression wraps callee names in qualified_identifier or
	// scoped_identifier, never a direct bare identifier, so the shared
	// (call_expression (identifier) @name) pattern is impossible in C.
	"hack": strings.Join([]string{
		"(function_declaration (identifier) @name) @definition.function",
		"(method_declaration (identifier) @name) @definition.method",
		"(class_declaration (identifier) @name) @definition.class",
		"(interface_declaration (identifier) @name) @definition.interface",
		"(enum_declaration (identifier) @name) @definition.type",
		"(call_expression (qualified_identifier (identifier) @name)) @reference.call",
		"(call_expression (scoped_identifier (identifier) @name)) @reference.call",
	}, "\n"),
	// Cap’n Proto uses distinct direct names for its declarations. Its
	// type_definition leaf has no children and cannot match the inferred rule.
	"capnp": strings.Join([]string{
		"(struct (type_identifier) @name) @definition.type",
		"(interface (type_identifier) @name) @definition.type",
		"(enum (enum_identifier) @name) @definition.type",
		"(const (const_identifier) @name) @definition.constant",
		"(method (method_identifier) @name) @definition.method",
	}, "\n"),
	"go": strings.Join([]string{
		"(function_declaration name: (identifier) @name) @definition.function",
		"(method_declaration name: (field_identifier) @name) @definition.method",
		// Type declarations. Each type_spec is claimed by exactly one
		// pattern, because two kinds at one span would be an OmittedConflict.
		// The struct and interface rows key on the type_spec's "type" field;
		// the third row lists every other type form explicitly, since a
		// tags query has no negation. A type_alias node ("type A = B") is
		// its own node type. Interface methods are method_elem nodes.
		//
		// Not captured: struct fields, package-level var and const. One
		// field_declaration or var_spec/const_spec can bind several names
		// ("Key, Value string"), and a node with two names is an
		// OmittedNameConflict, so no single pattern can name it correctly.
		"(type_spec name: (type_identifier) @name type: (struct_type)) @definition.struct",
		"(type_spec name: (type_identifier) @name type: (interface_type)) @definition.interface",
		"(type_spec name: (type_identifier) @name type: [(type_identifier) (qualified_type) (generic_type) (pointer_type) (array_type) (slice_type) (map_type) (channel_type) (function_type) (parenthesized_type)]) @definition.type",
		"(type_alias name: (type_identifier) @name) @definition.type",
		"(method_elem name: (field_identifier) @name) @definition.method",
		"(call_expression function: (identifier) @name) @reference.call",
		"(call_expression function: (selector_expression field: (field_identifier) @name)) @reference.call",
	}, "\n"),

	"python": pythonTagsQuery + `
(class_definition name: (identifier) @name) @definition.class
(type_alias_statement left: (type (identifier) @name)) @definition.type`,
	"starlark": pythonTagsQuery,
	"mojo": pythonTagsQuery + `
(struct_definition name: (identifier) @name) @definition.struct
(trait_definition name: (identifier) @name) @definition.interface
(type_alias_statement . (type (identifier) @name)) @definition.type`,
	"javascript": javascriptTagsQuery + `
(class_declaration name: (identifier) @name) @definition.class
(field_definition property: [(property_identifier) (private_property_identifier)] @name value: [(arrow_function) (function_expression)]) @definition.method`,
	"typescript": javascriptTagsQuery + typescriptTagsQuery,
	"tsx":        javascriptTagsQuery + typescriptTagsQuery,
	"java": javaTagsQuery + `
(record_declaration name: (identifier) @name) @definition.class
(annotation_type_declaration name: (identifier) @name) @definition.interface
(annotation_type_element_declaration name: (identifier) @name) @definition.method
(compact_constructor_declaration name: (identifier) @name) @definition.constructor`,
	"apex":    javaTagsQuery,
	"rust":    rustTagsQuery,
	"c_sharp": csharpTagsQuery,
	"c":       cTagsQuery,
	"glsl":    cTagsQuery,
	"objc": cTagsQuery + `
(class_interface . (identifier) @name) @definition.class
(class_implementation . (identifier) @name) @definition.class
(protocol_declaration . (identifier) @name) @definition.interface
(method_declaration (method_type) . (identifier) @name) @definition.method
(method_definition (method_type) . (identifier) @name) @definition.method
(message_expression receiver: (_) . method: (identifier) @name) @reference.call`,
	"cpp": cTagsQuery + cppTagsQuery,
	// These three grammars extend the one of C++.
	"arduino": cTagsQuery + cppTagsQuery,
	"cuda":    cTagsQuery + cppTagsQuery,
	"hlsl":    cTagsQuery + cppTagsQuery,
	// VHDL's interface_declaration holds an identifier_list rather than a direct
	// identifier child, so the shared interface_declaration pattern is impossible.
	"vhdl": strings.Join([]string{
		"(entity_declaration entity: (identifier) @name) @definition.module",
		"(architecture_definition architecture: (identifier) @name) @definition.module",
		"(package_declaration package: (identifier) @name) @definition.module",
		"(component_declaration component: (identifier) @name) @definition.class",
		"(function_specification function: (identifier) @name) @definition.function",
		"(procedure_specification procedure: (identifier) @name) @definition.function",
		"(type_declaration type: (identifier) @name) @definition.type",
		"(subtype_declaration type: (identifier) @name) @definition.type",
		"(interface_declaration (identifier_list (identifier) @name)) @definition.interface",
	}, "\n"),

	// --- stage-5 coverage growth overrides (2026-08-11) ---
	//
	// Every row below was verified against this repository's OWN compiled
	// grammar blob, not upstream tree-sitter: a real snippet was parsed,
	// Node.SExpr(lang) was read to confirm the exact child shape, and the
	// candidate pattern was run in isolation through gotreesitter.NewTagger
	// to confirm it fires exactly once per definition with the expected
	// name text and no duplicate/conflicting capture.

	// PHP: the grammar has no plain "identifier" symbol at all (verified:
	// SymbolByName("identifier") absent) -- every name-bearing leaf is
	// "name" instead, which is why every shared-table pattern silently
	// gated PHP to an empty query. All seven shapes below are direct
	// children of their definition node in this grammar; enum_declaration
	// keeps the definition.type suffix on purpose so the existing
	// outlineKindRefinement row ("enum_declaration" -> "enum") applies
	// without a new table entry.
	"php": strings.Join([]string{
		"(function_definition (name) @name) @definition.function",
		"(method_declaration (name) @name) @definition.method",
		"(class_declaration (name) @name) @definition.class",
		"(interface_declaration (name) @name) @definition.interface",
		"(trait_declaration (name) @name) @definition.trait",
		"(enum_declaration (name) @name) @definition.type",
		"(enum_case (name) @name) @definition.enum_member",
		"(function_call_expression function: [(name) @name (qualified_name (name) @name)]) @reference.call",
		"(member_call_expression name: (name) @name) @reference.call",
		"(nullsafe_member_call_expression name: (name) @name) @reference.call",
		"(scoped_call_expression name: (name) @name) @reference.call",
		"(object_creation_expression [(name) @name (qualified_name (name) @name)]) @reference.class",
		"(namespace_definition name: (namespace_name) @name) @definition.module",
	}, "\n"),

	// Erlang: function clauses nest the name one level inside
	// function_clause; a bare record_decl's own name is its only direct
	// atom child (field atoms sit inside their own record_field wrapper,
	// never a direct child of record_decl, so there is no ambiguity to
	// anchor against). definition.record is used directly rather than
	// definition.type plus an outlineKindRefinement row: the core
	// outline.go tables are out of scope for this change, and
	// "record_decl" is Erlang-unique (verified via SymbolByName across
	// every registered language) so a direct kind loses nothing.
	"erlang": strings.Join([]string{
		"(fun_decl (function_clause (atom) @name)) @definition.function",
		"(record_decl (atom) @name) @definition.record",
		"(call expr: (atom) @name) @reference.call",
	}, "\n"),

	// OCaml: "name"/"pattern" fields resolve type_binding and let_binding
	// precisely (verified present via lang.FieldNames); module_binding and
	// class_binding do not carry a "name" field in this grammar, so those
	// two stay positional (verified: exactly one direct name-shaped child,
	// with no other candidate at that depth). let_binding covers both
	// functions and plain values -- OCaml's grammar does not distinguish
	// them structurally -- so "function" is used uniformly, matching the
	// upstream tree-sitter-ocaml tags convention.
	"ocaml": strings.Join([]string{
		"(type_definition (type_binding name: (type_constructor) @name)) @definition.type",
		"(value_definition (let_binding pattern: (value_name) @name)) @definition.function",
		"(module_definition (module_binding (module_name) @name)) @definition.module",
		"(exception_definition (constructor_declaration (constructor_name) @name)) @definition.exception",
		"(class_definition (class_binding (class_name) @name)) @definition.class",
		"(method_definition (method_name) @name) @definition.method",
		"(application_expression function: (value_path (value_name) @name)) @reference.call",
		"(application_expression function: (method_invocation method: (method_name) @name)) @reference.call",
	}, "\n"),

	// F#'s type_definition wraps its name in a concrete _type_defn_body subtype
	// -> type_name rather than holding a direct identifier child, so the shared
	// type_definition pattern is impossible.
	"fsharp": strings.Join([]string{
		"(type_definition [(record_type_defn (type_name type_name: (long_identifier) @name)) (union_type_defn (type_name type_name: (long_identifier) @name)) (enum_type_defn (type_name type_name: (long_identifier) @name)) (type_abbrev_defn (type_name type_name: (long_identifier) @name)) (anon_type_defn (type_name type_name: (long_identifier) @name)) (interface_type_defn (type_name type_name: (long_identifier) @name)) (delegate_type_defn (type_name type_name: (long_identifier) @name)) (type_declaration (type_name type_name: (long_identifier) @name))]) @definition.type",
		"(function_or_value_defn (function_declaration_left (identifier) @name)) @definition.function",
		"(named_module name: (long_identifier) @name) @definition.module",
		"(namespace name: (long_identifier) @name) @definition.module",
		"(module_defn (identifier) @name) @definition.module",
		"(exception_definition exception_name: (long_identifier) @name) @definition.exception",
		"(application_expression . (long_identifier_or_op . (identifier) @name .)) @reference.call",
		"(application_expression . (long_identifier_or_op (long_identifier (identifier) @name .))) @reference.call",
	}, "\n"),

	// Bash and fish both expose a "name" field on function_definition.
	"bash": strings.Join([]string{
		"(function_definition name: (word) @name) @definition.function",
		"(command name: (command_name (word) @name)) @reference.call",
	}, "\n"),
	"fish": strings.Join([]string{
		"(function_definition name: (word) @name) @definition.function",
		"(command name: (word) @name) @reference.call",
	}, "\n"),

	// GraphQL: no fields at all in this grammar (verified: lang.FieldNames
	// is empty), so every row is positional. Each definition node's own
	// "name" is always its first-reachable direct or one-level-nested
	// (name) node; member names (enum values) sit one level deeper still
	// and cannot collide with the parent's own name capture because the
	// parent pattern only looks at direct children.
	// enum_type_definition uses definition.enum directly (not
	// definition.type plus a refinement row): the core outline.go tables
	// are out of scope for this change, and "enum_type_definition" is
	// GraphQL-unique (verified via SymbolByName across every registered
	// language), so a direct kind loses nothing.
	"graphql": strings.Join([]string{
		"(object_type_definition (name) @name) @definition.type",
		"(interface_type_definition (name) @name) @definition.interface",
		"(enum_type_definition (name) @name) @definition.enum",
		"(enum_value_definition (enum_value (name) @name)) @definition.enum_member",
		"(input_object_type_definition (name) @name) @definition.type",
		"(union_type_definition (name) @name) @definition.union",
		"(scalar_type_definition (name) @name) @definition.scalar",
		"(directive_definition (name) @name) @definition.directive",
	}, "\n"),

	// Ruby: class/module name through the "constant" node type; the "left"
	// field on assignment excludes a plain read of a constant on the right
	// -- verified both directions with "CONST = 1" and "x = CONST" snippets
	// -- so only genuine constant bindings are captured.
	"ruby": strings.Join([]string{
		"(class (constant) @name) @definition.class",
		"(module (constant) @name) @definition.module",
		"(method (identifier) @name) @definition.method",
		"(singleton_method (identifier) @name) @definition.method",
		"(assignment left: (constant) @name) @definition.constant",
		"(class name: (scope_resolution name: (constant) @name)) @definition.class",
		"(module name: (scope_resolution name: (constant) @name)) @definition.module",
		"(method name: [(constant) (setter) (operator)] @name) @definition.method",
		"(singleton_method name: [(constant) (setter) (operator)] @name) @definition.method",
		"(call method: [(identifier) (constant)] @name) @reference.call",
	}, "\n"),

	// Kotlin: class_declaration is reused for classes, interfaces, AND enum
	// classes, distinguished only by an anonymous keyword token or body
	// node type -- there is no per-shape node type the way Java has. The
	// three rows below are mutually exclusive by construction: "interface"
	// only ever appears on an interface; enum_class_body only ever appears
	// on an enum class; requiring (class_body), which enum classes never
	// carry, keeps the plain "class" row from also firing (and thereby
	// conflicting) on an enum class. Verified on interface+class+enum-class
	// source together with zero OmittedConflict. Function/method names use
	// "simple_identifier", never "identifier", which is why the shared
	// table's function_declaration rows never fired for Kotlin.
	"kotlin": strings.Join([]string{
		`(class_declaration "interface" (type_identifier) @name) @definition.interface`,
		"(class_declaration (type_identifier) @name (enum_class_body)) @definition.enum",
		`(class_declaration "class" (type_identifier) @name (class_body)) @definition.class`,
		"(object_declaration (type_identifier) @name) @definition.object",
		"(function_declaration (simple_identifier) @name) @definition.function",
		"(enum_entry (simple_identifier) @name) @definition.enum_member",
		"(type_alias (type_identifier) @name) @definition.type",
		"(call_expression . (simple_identifier) @name) @reference.call",
		"(call_expression . (navigation_expression (navigation_suffix (simple_identifier) @name))) @reference.call",
		`(class_declaration "class" (type_identifier) @name .) @definition.class`,
		`(class_declaration "class" (type_identifier) @name [(primary_constructor) (delegation_specifier) (type_parameters) (type_constraints)] .) @definition.class`,
	}, "\n"),

	// Swift: the same class_declaration reuse as Kotlin (class, struct, AND
	// enum all parse as class_declaration), disambiguated the same way by
	// keyword token plus body node type. Constructors (init_declaration)
	// carry no name distinct from the fixed "init" keyword, so -- as with
	// Kotlin -- they are not captured; there is nothing to name that is not
	// already guessing.
	"swift": strings.Join([]string{
		"(protocol_declaration (type_identifier) @name) @definition.interface",
		`(class_declaration "class" (type_identifier) @name (class_body)) @definition.class`,
		`(class_declaration "struct" (type_identifier) @name (class_body)) @definition.struct`,
		"(class_declaration (type_identifier) @name (enum_class_body)) @definition.enum",
		"(protocol_function_declaration (simple_identifier) @name) @definition.method",
		"(function_declaration (simple_identifier) @name) @definition.function",
		"(enum_entry (simple_identifier) @name) @definition.enum_member",
		"(call_expression . (simple_identifier) @name) @reference.call",
		"(call_expression . (navigation_expression suffix: (navigation_suffix suffix: (simple_identifier) @name))) @reference.call",
		`(init_declaration "init" @name) @definition.constructor`,
		"(typealias_declaration . name: (type_identifier) @name) @definition.type",
	}, "\n"),

	// Scala: trait/class/object/enum/function/def all carry an explicit
	// "name:" field (verified via lang.FieldNames and firing witnesses),
	// so every row below is field-constrained and unambiguous by
	// construction; no anchor or body-shape disambiguation is needed the
	// way Kotlin and Swift require.
	"scala": strings.Join([]string{
		"(trait_definition name: (identifier) @name) @definition.interface",
		"(class_definition name: (identifier) @name) @definition.class",
		"(object_definition name: (identifier) @name) @definition.object",
		"(enum_definition name: (identifier) @name) @definition.enum",
		"(function_declaration name: (identifier) @name) @definition.function",
		"(function_definition name: (identifier) @name) @definition.function",
		"(simple_enum_case (identifier) @name) @definition.enum_member",
		"(call_expression function: [(identifier) @name (field_expression field: (identifier) @name)]) @reference.call",
		"(call_expression function: (generic_function function: [(identifier) @name (field_expression field: (identifier) @name)])) @reference.call",
		"(instance_expression (type_identifier) @name) @reference.class",
		"(type_definition name: (type_identifier) @name) @definition.type",
	}, "\n"),

	// Dart: class_definition already fires through the shared table, but
	// method/constructor/getter names live under function_signature /
	// constructor_signature / getter_signature -- none of which the shared
	// table names -- and enum_declaration's own name needs anchoring away
	// from enum_body's member identifiers (verified: enum_constant's
	// identifier sits one level deeper, inside enum_body, never a direct
	// child of enum_declaration, so no anchor is actually required, but the
	// direct-child requirement alone is what keeps this safe).
	"dart": strings.Join([]string{
		"(class_definition (identifier) @name) @definition.class",
		"(enum_declaration (identifier) @name) @definition.type",
		"(enum_constant (identifier) @name) @definition.enum_member",
		"(mixin_declaration (identifier) @name) @definition.mixin",
		"(function_signature (identifier) @name) @definition.function",
		"(constructor_signature (identifier) @name . (formal_parameter_list)) @definition.constructor",
		"(getter_signature (identifier) @name) @definition.method",
		"(constant_constructor_signature (identifier) @name . (formal_parameter_list)) @definition.constructor",
		"(factory_constructor_signature (identifier) @name . (formal_parameter_list)) @definition.constructor",
		"((identifier) @name @reference.call . (selector (argument_part)))",
		"((selector (unconditional_assignable_selector (identifier) @name)) @reference.call . (selector (argument_part)))",
		"((selector (conditional_assignable_selector (identifier) @name)) @reference.call . (selector (argument_part)))",
		"((unconditional_assignable_selector (identifier) @name) @reference.call . (selector (argument_part)))",
		"(cascade_section (cascade_selector (identifier) @name) . (argument_part)) @reference.call",
		"(new_expression (type_identifier) @name) @reference.class",
		"(setter_signature name: (identifier) @name) @definition.method",
	}, "\n"),

	// Zig: struct/enum literals carry no name of their own -- the name
	// comes from the surrounding "const X = struct {...}" variable
	// binding, so the pattern anchors on variable_declaration and checks
	// the value's shape. function_declaration needs the leading anchor
	// because a user-defined return type parses as a second, later
	// (identifier) sibling (e.g. "fn init(...) Point"); without the anchor
	// the two identifiers share one span with different names and both are
	// dropped as OmittedNameConflict -- verified both with and without the
	// anchor on that exact shape.
	"zig": strings.Join([]string{
		"(variable_declaration (identifier) @name (struct_declaration)) @definition.type",
		"(variable_declaration (identifier) @name (enum_declaration)) @definition.enum",
		"(function_declaration . (identifier) @name) @definition.function",
		"(call_expression function: [(identifier) @name (field_expression member: (identifier) @name)]) @reference.call",
	}, "\n"),

	// Elixir: defmodule/def/defp/defmacro are ordinary calls, not distinct
	// node types (the grammar has no "module"/"function definition" node
	// at all) -- the same shape as Clojure. #eq?/#any-of? predicates on the
	// call's own head identifier are the only way to name the construct
	// without guessing; verified the predicate engine matches this
	// repository's compiled grammar output (anchors and #eq?/#any-of? all
	// fire as expected).
	"elixir": strings.Join([]string{
		`(call (identifier) @_head (arguments (alias) @name) (#eq? @_head "defmodule")) @definition.module`,
		`(call (identifier) @_head (arguments (call (identifier) @name)) (#any-of? @_head "def" "defp" "defmacro")) @definition.function`,
		// Every construct is a "call" node in this grammar, so the macros
		// that define or import something are left out by name.
		`((call (identifier) @name) @reference.call (#not-any-of? @name "def" "defp" "defmacro" "defmacrop" "defguard" "defguardp" "defdelegate" "defmodule" "defprotocol" "defimpl" "defstruct" "defexception" "alias" "import" "require" "use"))`,
		"(call target: (dot right: (identifier) @name)) @reference.call",
	}, "\n"),

	// Julia: every definition wraps its name one to two levels deep
	// (module_definition direct; struct/abstract through type_head;
	// function through a call-shaped signature, mirroring how a Julia
	// function header actually parses). const_statement is anchored to the
	// assignment's first child so a constant that reads another constant
	// on its right-hand side is never mistaken for a second definition.
	"julia": strings.Join([]string{
		"(module_definition (identifier) @name) @definition.module",
		"(struct_definition (type_head (identifier) @name)) @definition.type",
		"(abstract_definition (type_head (identifier) @name)) @definition.type",
		"(function_definition (signature (call_expression (identifier) @name))) @definition.function",
		"(const_statement (assignment . (identifier) @name)) @definition.constant",
	}, "\n"),

	// Groovy: class_definition already fires through the shared table, but
	// function_definition needs the trailing anchor -- a typed method like
	// "String greet()" parses return type and name as two sibling
	// (identifier) nodes in that order, so an unanchored pattern captures
	// "String" (or drops both to OmittedNameConflict once both identifiers
	// match); anchoring the name immediately before parameter_list
	// resolves it to the actual method/function name in both the typed and
	// untyped ("def standalone()") cases.
	"groovy": strings.Join([]string{
		"(class_definition (identifier) @name) @definition.class",
		"(function_definition (identifier) @name . (parameter_list)) @definition.function",
		"(function_call function: [(identifier) @name (dotted_identifier (identifier) @name .)]) @reference.call",
		"(juxt_function_call function: [(identifier) @name (dotted_identifier (identifier) @name .)]) @reference.call",
	}, "\n"),

	// Solidity: contract/interface/library/struct/enum/function/modifier/
	// event all carry a "name:" field (verified via lang.FieldNames and a
	// firing witness covering all seven). Constructors are intentionally
	// not captured: constructor_definition has no name distinct from the
	// fixed "constructor" keyword.
	"solidity": strings.Join([]string{
		"(contract_declaration name: (identifier) @name) @definition.class",
		"(interface_declaration name: (identifier) @name) @definition.interface",
		"(library_declaration name: (identifier) @name) @definition.class",
		"(struct_declaration name: (identifier) @name) @definition.type",
		"(enum_declaration name: (identifier) @name) @definition.type",
		"(function_definition name: (identifier) @name) @definition.function",
		"(modifier_definition name: (identifier) @name) @definition.method",
		"(event_definition name: (identifier) @name) @definition.event",
		"(call_expression function: (expression [(identifier) @name (member_expression property: (identifier) @name)])) @reference.call",
		"(modifier_invocation (identifier) @name) @reference.call",
		"(new_expression name: (type_name (user_defined_type (identifier) @name))) @reference.class",
	}, "\n"),

	// Nim: type_declaration wraps the symbol name in type_symbol_declaration
	// one level deep, then the type's own shape (object_declaration versus
	// enum_declaration) as a second direct child -- both are checked so an
	// object type and an enum type resolve to different kinds without
	// touching the language-neutral refinement table. proc/func/method all
	// carry a direct (identifier) name child with no return-type collision
	// (the return type sits inside its own type_expression wrapper).
	"nim": strings.Join([]string{
		"(type_declaration (type_symbol_declaration (identifier) @name) (object_declaration)) @definition.type",
		"(type_declaration (type_symbol_declaration (identifier) @name) (enum_declaration)) @definition.enum",
		"(proc_declaration (identifier) @name) @definition.function",
		"(func_declaration (identifier) @name) @definition.function",
		"(method_declaration (identifier) @name) @definition.method",
		"(const_section (variable_declaration (symbol_declaration_list (symbol_declaration (identifier) @name)))) @definition.constant",
		// Carried over from the shared table's generic call reference so an
		// override does not regress reference coverage the shared inference
		// already gave Nim (the smoke sample is a single bare call with no
		// definitions at all, so this is what makes Nim's Tagger output
		// non-empty on that fixture).
		"(call (identifier) @name) @reference.call",
	}, "\n"),

	// Crystal: module_def/class_def/struct_def/const_assign all name
	// through a direct "constant" child, and because def/class_def/
	// struct_def/enum_def are distinct sibling node types (not one node
	// reused three ways, unlike Kotlin/Swift) there is no cross-kind
	// conflict to guard against. enum_def is the one exception -- its own
	// name and every member share the flat "constant" child shape, so only
	// the leading anchor distinguishes the enum's own name; members are not
	// captured (same structural limit as Thrift's enum_definition).
	"crystal": strings.Join([]string{
		"(module_def (constant) @name) @definition.module",
		"(class_def (constant) @name) @definition.class",
		"(struct_def (constant) @name) @definition.struct",
		"(enum_def . (constant) @name) @definition.enum",
		"(method_def (identifier) @name) @definition.method",
		"(const_assign (constant) @name) @definition.constant",
		"(call method: (identifier) @name) @reference.call",
	}, "\n"),

	// D: interface/class/function already fire through the shared table
	// (return types wrap in their own "type" node, never colliding with
	// the name identifier); struct_declaration is not in the shared table
	// at all, and enum_member needs its own row since the shared table has
	// no enum-member concept.
	"d": strings.Join([]string{
		"(interface_declaration (identifier) @name) @definition.interface",
		"(class_declaration (identifier) @name) @definition.class",
		"(struct_declaration (identifier) @name) @definition.struct",
		"(enum_declaration (identifier) @name) @definition.type",
		"(enum_member (identifier) @name) @definition.enum_member",
		"(function_declaration (identifier) @name) @definition.function",
		"(call_expression . (identifier) @name) @reference.call",
		"(call_expression . (type (identifier) @name .)) @reference.call",
		"(call_expression . (type (template_instance (identifier) @name) .)) @reference.call",
	}, "\n"),

	// V: interface/function(including methods, whose receiver is a nested
	// "receiver" node and never collides with the direct-child function
	// name) already fire through the shared table. struct_declaration and
	// const_declaration are not in the shared table; const_declaration
	// nests its name one level inside const_definition.
	"v": strings.Join([]string{
		"(interface_declaration (identifier) @name) @definition.interface",
		"(struct_declaration (identifier) @name) @definition.struct",
		"(enum_declaration (identifier) @name) @definition.type",
		"(enum_field_definition (identifier) @name) @definition.enum_member",
		"(function_declaration (identifier) @name) @definition.function",
		"(const_declaration (const_definition (identifier) @name)) @definition.constant",
		"(call_expression name: [(reference_expression (identifier) @name) (selector_expression field: (reference_expression (identifier) @name))]) @reference.call",
	}, "\n"),

	// Thrift: the shared table only ever reached the one function_definition
	// pattern (service methods), because it happens to also be shaped like
	// a generic "function_definition". struct/service/exception each name
	// through a direct, unambiguous first identifier child (body members
	// nest one level deeper and never collide); enum_definition repeats
	// its own name and every member as flat sibling identifiers with no
	// wrapping node at all, so -- as with Crystal -- only the leading
	// anchor is used and members are not captured. typedef_identifier is a
	// dedicated node type with no ambiguity.
	"thrift": strings.Join([]string{
		"(struct_definition (identifier) @name) @definition.type",
		"(enum_definition . (identifier) @name) @definition.enum",
		"(service_definition (identifier) @name) @definition.service",
		"(typedef_definition (typedef_identifier) @name) @definition.type",
		"(exception_definition (identifier) @name) @definition.exception",
		"(function_definition (identifier) @name) @definition.method",
	}, "\n"),

	// HCL / Terraform: every top-level construct is the same generic
	// "block" node (resource, variable, module, output, provider, locals,
	// terraform, data, ...); there is no per-kind node type to distinguish
	// them, and this grammar carries no fields at all. The name is
	// whichever label (a quoted string) sits immediately before
	// block_start -- always the LAST label regardless of how many labels
	// the block type takes (one for "variable", two for "resource"), which
	// is also Terraform's own addressing convention (TYPE.NAME). The
	// zero-label row (locals, terraform, ...) falls back to the block's own
	// type identifier. Recursive: nested blocks (e.g. "lifecycle {}" inside
	// a resource) get their own definition.block symbol nested as a child
	// by the outliner's ordinary byte-containment logic, with no new code.
	"hcl": strings.Join([]string{
		"(block (identifier) (string_lit (template_literal) @name) . (block_start)) @definition.block",
		"(block (identifier) @name . (block_start)) @definition.block",
	}, "\n"),

	// CMake: function()/macro() define their own name as the FIRST
	// argument in argument_list, with the parameter names following as
	// more arguments of the identical shape -- the leading anchor is
	// required, or the pattern also captures every parameter name at the
	// same span (verified: without the anchor, "greet" and "name" would
	// both bind to the definition and drop via OmittedNameConflict).
	"cmake": strings.Join([]string{
		"(function_def (function_command (function) (argument_list . (argument (unquoted_argument) @name)))) @definition.function",
		"(macro_def (macro_command (macro) (argument_list . (argument (unquoted_argument) @name)))) @definition.macro",
		"(normal_command (identifier) @name) @reference.call",
	}, "\n"),

	// PowerShell: function_name is a dedicated node type. class_statement's
	// own name is a direct (simple_name) child; a method's simple_name
	// sits one level inside class_method_definition instead, so the two
	// never collide. enum_statement's own name is likewise its own direct
	// (simple_name) child, distinct from each enum_member's nested one;
	// it uses definition.enum directly (not definition.type plus a
	// refinement row, since the core outline.go tables are out of scope
	// for this change). "enum_statement" is shared verbatim by Fortran,
	// PowerShell, and Smithy (verified via SymbolByName across every
	// registered language), all three for a genuine enum construct, so a
	// direct kind here loses nothing a refinement row would have added.
	"powershell": strings.Join([]string{
		"(function_statement (function_name) @name) @definition.function",
		"(class_statement (simple_name) @name) @definition.class",
		"(class_method_definition (simple_name) @name) @definition.method",
		"(enum_statement (simple_name) @name) @definition.enum",
		"(enum_member (simple_name) @name) @definition.enum_member",
		"(command command_name: (command_name) @name) @reference.call",
		"(invokation_expression (member_name (simple_name) @name)) @reference.call",
	}, "\n"),

	// SQL: create_index_statement and create_trigger_statement carry a
	// "name:" field that picks out the index/trigger identifier from a
	// second, unfielded identifier (the target table); the rest have no
	// field and are positional, verified as the sole direct-child
	// identifier for each (parameter, return-type, and body identifiers
	// all nest at least one level deeper).
	"sql": strings.Join([]string{
		"(create_table_statement (identifier) @name) @definition.type",
		"(create_view_statement (identifier) @name) @definition.type",
		"(create_function_statement (identifier) @name) @definition.function",
		"(create_index_statement name: (identifier) @name) @definition.index",
		"(create_type_statement (identifier) @name) @definition.type",
		"(create_sequence (identifier) @name) @definition.sequence",
		"(create_trigger_statement name: (identifier) @name) @definition.trigger",
		"(function_call function: [(identifier) @name (dotted_name (identifier) @name .)]) @reference.call",
	}, "\n"),

	// Protobuf: message/enum/service/rpc each wrap their name in a
	// dedicated *_name node, and enum_field is a direct, unambiguous child
	// of enum_body. definition.enum is used directly (not definition.type
	// plus refinement) because the bare node type "enum" is used as an
	// anonymous keyword token by 47 other grammars in this fleet -- adding
	// it to outlineKindRefinement would be a cross-language keyword
	// collision, not the genuine convention the refinement table is for.
	"proto": strings.Join([]string{
		"(message (message_name (identifier) @name)) @definition.message",
		"(enum (enum_name (identifier) @name)) @definition.enum",
		"(enum_field (identifier) @name) @definition.enum_member",
		"(service (service_name (identifier) @name)) @definition.service",
		"(rpc (rpc_name (identifier) @name)) @definition.rpc",
	}, "\n"),

	// Clojure, Common Lisp, and Scheme: none of these grammars gives a
	// definition its own node type (defn/def/defun-with-macro-body/define
	// are just s-expression lists), except Common Lisp's "defun", which
	// does get a dedicated node with a "function_name" field. The other
	// two are matched with #eq?/#any-of? predicates on the head symbol,
	// verified against this repository's compiled grammar output.
	"clojure": strings.Join([]string{
		`(list_lit . (sym_lit (sym_name) @_head) . (sym_lit (sym_name) @name) (#any-of? @_head "defn" "defn-")) @definition.function`,
		`(list_lit . (sym_lit (sym_name) @_head) . (sym_lit (sym_name) @name) (#eq? @_head "def")) @definition.variable`,
		`(list_lit . (sym_lit (sym_name) @_head) . (sym_lit (sym_name) @name) (#eq? @_head "defmacro")) @definition.macro`,
	}, "\n"),
	"commonlisp": strings.Join([]string{
		"(defun (defun_header function_name: (sym_lit) @name)) @definition.function",
		`(list_lit . (sym_lit) @_head . (sym_lit) @name (#eq? @_head "defvar")) @definition.variable`,
		`(list_lit . (sym_lit) @_head . (sym_lit) @name (#eq? @_head "defparameter")) @definition.variable`,
	}, "\n"),
	"scheme": strings.Join([]string{
		`(list . (symbol) @_head . (list . (symbol) @name) (#eq? @_head "define")) @definition.function`,
		`(list . (symbol) @_head . (symbol) @name (#eq? @_head "define")) @definition.variable`,
	}, "\n"),

	// CSS calls have a function_name child. The inferred identifier
	// pattern is impossible and causes pinned C to reject the query.
	"css": "(call_expression (function_name) @name) @reference.call",

	// Circom: a call has no property_identifier or member_expression callee.
	"circom": strings.Join([]string{
		"(function_definition (identifier) @name) @definition.function",
		"(call_expression (identifier) @name) @reference.call",
	}, "\n"),
	// Move: a call's callee is never a bare identifier.
	"move": strings.Join([]string{
		"(function_declaration (identifier) @name) @definition.function",
		"(enum_declaration (identifier) @name) @definition.type",
		"(call_expression function: (name_access_chain (identifier) @name .)) @reference.call",
		"(dot_expression field: (identifier) @name arguments: (_)) @reference.call",
	}, "\n"),
	// Prisma: a call has no property_identifier or member_expression callee.
	"prisma": strings.Join([]string{
		"(enum_declaration (identifier) @name) @definition.type",
		"(call_expression (identifier) @name) @reference.call",
	}, "\n"),
	// SCSS, as CSS: a call names its callee with function_name.
	"scss": "(call_expression (function_name) @name) @reference.call",
	// Templ: the method and short-variable rows and the bare field call
	// cannot occur.
	"templ": strings.Join([]string{
		"(function_declaration (identifier) @name) @definition.function",
		"(function_declaration (type_identifier) @name) @definition.function",
		"(method_declaration (field_identifier) @name) @definition.method",
		"(type_declaration (type_spec (type_identifier) @name)) @definition.type",
		"(type_declaration (type_alias (type_identifier) @name)) @definition.type",
		"(type_alias (type_identifier) @name) @definition.type",
		"(const_spec (identifier) @name) @definition.constant",
		"(var_spec (identifier) @name) @definition.variable",
		"(call_expression (identifier) @name) @reference.call",
		"(call_expression (selector_expression (field_identifier) @name)) @reference.call",
	}, "\n"),
	// AuthZed: a call's callee is never a bare field_identifier.
	"authzed": strings.Join([]string{
		"(call_expression (identifier) @name) @reference.call",
		"(call_expression (selector_expression (field_identifier) @name)) @reference.call",
	}, "\n"),
	// Bicep: a call's callee is never a bare property_identifier.
	"bicep": strings.Join([]string{
		"(call_expression (identifier) @name) @reference.call",
		"(call_expression (member_expression (property_identifier) @name)) @reference.call",
	}, "\n"),
	// GDScript names functions and classes with (name) rather than (identifier),
	// and method calls use attribute_call rather than (call (attribute ...)).
	"gdscript": strings.Join([]string{
		"(function_definition name: (name) @name) @definition.function",
		"(class_definition name: (name) @name) @definition.class",
		"(call (identifier) @name) @reference.call",
		"(attribute_call (identifier) @name) @reference.call",
	}, "\n"),
	// ReScript: a call_expression's callee is never a bare property_identifier,
	// so the shared (call_expression (property_identifier) @name) rule is an
	// impossible pattern on the C side.
	"rescript": "(call_expression (member_expression (property_identifier) @name)) @reference.call",

	// Lua: found via the cgo_harness C-oracle fleet census (log-only
	// FleetCensus subtest, GTS_PARITY_MODE=top50), not the CoreNine sweep --
	// Lua is not one of the core nine. The shared table's
	// "(function_definition (identifier) @name) @definition.function" row
	// gates in because Lua's grammar DEFINES a "function_definition" symbol,
	// but no production ever reaches it (verified: 0 matches on a real
	// firing witness with three function definitions), so it is an
	// impossible pattern on the C side, exactly like the core-nine dead
	// rows above. All of Lua's real function definitions -- free functions,
	// "local function", and "function table.field(...)" method syntax --
	// go through function_declaration; the dot_index_expression row picks
	// the LAST identifier (the field/method name, not the table) via the
	// trailing anchor, verified against "function obj.method(self) ... end".
	"lua": strings.Join([]string{
		"(function_declaration (identifier) @name) @definition.function",
		"(function_declaration (dot_index_expression (identifier) @name .)) @definition.method",
		"(function_declaration name: (method_index_expression method: (identifier) @name)) @definition.method",
		"(function_call name: [(identifier) @name (dot_index_expression field: (identifier) @name) (method_index_expression method: (identifier) @name)]) @reference.call",
	}, "\n"),

	// Without these entries the shared table gives the three languages
	// definitions but no calls.
	"luau": strings.Join([]string{
		"(function_declaration (identifier) @name) @definition.function",
		"(type_definition (identifier) @name) @definition.type",
		"(function_declaration name: [(dot_index_expression field: (identifier) @name) (method_index_expression method: (identifier) @name)]) @definition.method",
		"(function_call name: [(identifier) @name (dot_index_expression field: (identifier) @name) (method_index_expression method: (identifier) @name)]) @reference.call",
	}, "\n"),
	"teal": strings.Join([]string{
		"(interface_declaration (identifier) @name) @definition.interface",
		"(enum_declaration (identifier) @name) @definition.type",
		"(function_statement name: [(identifier) @name (function_name entry: (identifier) @name .)]) @definition.function",
		"(function_statement name: (function_name method: (identifier) @name)) @definition.method",
		"(record_declaration name: (identifier) @name) @definition.type",
		"(type_declaration name: (identifier) @name) @definition.type",
		"(function_call called_object: [(identifier) @name (index key: (identifier) @name) (method_index key: (identifier) @name)]) @reference.call",
	}, "\n"),
	"wgsl": strings.Join([]string{
		"(function_declaration (identifier) @name) @definition.function",
		"(type_constructor_or_function_call_expression (type_declaration (identifier) @name)) @reference.call",
	}, "\n"),
}

var inferredTagsQueryPatterns = []tagsQueryPattern{
	// Common definitions.
	{Query: "(function_declaration (identifier) @name) @definition.function", Symbols: []string{"function_declaration", "identifier"}},
	{Query: "(function_declaration (type_identifier) @name) @definition.function", Symbols: []string{"function_declaration", "type_identifier"}},
	{Query: "(function_definition (identifier) @name) @definition.function", Symbols: []string{"function_definition", "identifier"}},
	{Query: "(function_definition (field_identifier) @name) @definition.function", Symbols: []string{"function_definition", "field_identifier"}},
	{Query: "(function_definition (function_declarator (identifier) @name)) @definition.function", Symbols: []string{"function_definition", "function_declarator", "identifier"}},
	{Query: "(function_definition (function_declarator (field_identifier) @name)) @definition.function", Symbols: []string{"function_definition", "function_declarator", "field_identifier"}},
	{Query: "(method_declaration (identifier) @name) @definition.method", Symbols: []string{"method_declaration", "identifier"}},
	{Query: "(method_declaration (field_identifier) @name) @definition.method", Symbols: []string{"method_declaration", "field_identifier"}},
	{Query: "(method_definition (property_identifier) @name) @definition.method", Symbols: []string{"method_definition", "property_identifier"}},
	{Query: "(method_definition (identifier) @name) @definition.method", Symbols: []string{"method_definition", "identifier"}},
	{Query: "(class_declaration (identifier) @name) @definition.class", Symbols: []string{"class_declaration", "identifier"}},
	{Query: "(class_declaration (type_identifier) @name) @definition.class", Symbols: []string{"class_declaration", "type_identifier"}},
	{Query: "(class_definition (identifier) @name) @definition.class", Symbols: []string{"class_definition", "identifier"}},
	{Query: "(interface_declaration (identifier) @name) @definition.interface", Symbols: []string{"interface_declaration", "identifier"}},
	{Query: "(interface_declaration (type_identifier) @name) @definition.interface", Symbols: []string{"interface_declaration", "type_identifier"}},
	{Query: "(enum_declaration (identifier) @name) @definition.type", Symbols: []string{"enum_declaration", "identifier"}},
	{Query: "(enum_declaration (type_identifier) @name) @definition.type", Symbols: []string{"enum_declaration", "type_identifier"}},
	{Query: "(constructor_declaration (identifier) @name) @definition.constructor", Symbols: []string{"constructor_declaration", "identifier"}},
	{Query: "(type_definition (type_identifier) @name) @definition.type", Symbols: []string{"type_definition", "type_identifier"}},
	{Query: "(type_definition (identifier) @name) @definition.type", Symbols: []string{"type_definition", "identifier"}},
	{Query: "(type_declaration (type_spec (type_identifier) @name)) @definition.type", Symbols: []string{"type_declaration", "type_spec", "type_identifier"}},
	{Query: "(type_declaration (type_alias (type_identifier) @name)) @definition.type", Symbols: []string{"type_declaration", "type_alias", "type_identifier"}},
	{Query: "(function_item (identifier) @name) @definition.function", Symbols: []string{"function_item", "identifier"}},
	{Query: "(function_signature_item (identifier) @name) @definition.function", Symbols: []string{"function_signature_item", "identifier"}},
	{Query: "(struct_item (type_identifier) @name) @definition.type", Symbols: []string{"struct_item", "type_identifier"}},
	{Query: "(enum_item (type_identifier) @name) @definition.type", Symbols: []string{"enum_item", "type_identifier"}},
	{Query: "(trait_item (type_identifier) @name) @definition.type", Symbols: []string{"trait_item", "type_identifier"}},
	{Query: "(class_specifier (type_identifier) @name) @definition.class", Symbols: []string{"class_specifier", "type_identifier"}},
	{Query: "(struct_specifier (type_identifier) @name) @definition.type", Symbols: []string{"struct_specifier", "type_identifier"}},
	// A bare "type_alias" node (not wrapped in type_declaration, unlike Go's
	// shape above) whose first named child is the alias name. Verified
	// identical direct-child shape in Kotlin, Dart, and templ; the pattern
	// still fails closed for grammars that nest the name deeper (Gleam wraps
	// it in type_name, so it simply never matches there).
	{Query: "(type_alias (type_identifier) @name) @definition.type", Symbols: []string{"type_alias", "type_identifier"}},

	// Constants and variables.
	{Query: "(const_spec (identifier) @name) @definition.constant", Symbols: []string{"const_spec", "identifier"}},
	{Query: "(var_spec (identifier) @name) @definition.variable", Symbols: []string{"var_spec", "identifier"}},
	{Query: "(short_var_declaration (identifier) @name) @definition.variable", Symbols: []string{"short_var_declaration", "identifier"}},

	// Common call references.
	{Query: "(call_expression (identifier) @name) @reference.call", Symbols: []string{"call_expression", "identifier"}},
	{Query: "(call_expression (field_identifier) @name) @reference.call", Symbols: []string{"call_expression", "field_identifier"}},
	{Query: "(call_expression (property_identifier) @name) @reference.call", Symbols: []string{"call_expression", "property_identifier"}},
	{Query: "(call_expression (member_expression (property_identifier) @name)) @reference.call", Symbols: []string{"call_expression", "member_expression", "property_identifier"}},
	{Query: "(call_expression (selector_expression (field_identifier) @name)) @reference.call", Symbols: []string{"call_expression", "selector_expression", "field_identifier"}},
	{Query: "(call_expression (scoped_identifier (identifier) @name)) @reference.call", Symbols: []string{"call_expression", "scoped_identifier", "identifier"}},
	{Query: "(call (identifier) @name) @reference.call", Symbols: []string{"call", "identifier"}},
	{Query: "(call (attribute (identifier) @name)) @reference.call", Symbols: []string{"call", "attribute", "identifier"}},
	{Query: "(method_invocation (identifier) @name) @reference.call", Symbols: []string{"method_invocation", "identifier"}},
	{Query: "(macro_invocation (identifier) @name) @reference.call", Symbols: []string{"macro_invocation", "identifier"}},
}

func inferredTagsQuery(entry LangEntry) string {
	name := strings.TrimSpace(entry.Name)
	if name == "" {
		return ""
	}

	overrideQuery, hasOverride := inferredTagsQueryOverrides[name]
	if strings.TrimSpace(overrideQuery) == "" {
		hasOverride = false
		overrideQuery = ""
	}

	// An override is a per-name constant: return it before loading the
	// language (and without a cache entry), exactly as before the cache
	// was keyed on the loaded *Language. No loader call happens on this
	// path, and no grammar is kept alive by resolving an override.
	if hasOverride {
		return overrideQuery
	}

	// A cache hit is keyed on the registration generation alone, before
	// any loader call: the cached value holds no *Language, so it cannot
	// keep a grammar alive after the loader evicts it, and a hit does not
	// reload an evicted grammar.
	if entry.gen != 0 {
		if cached, ok := inferredTagsQueryCache.Load(name); ok {
			if hit, ok := cached.(inferredTagsQueryCacheEntry); ok && hit.gen == entry.gen {
				return hit.query
			}
		}
	}

	// Load the language (once, when a loader is present) so the query can
	// be inferred from its symbols.
	// A missing language is not cached: a later Register may supply one.
	var lang *gotreesitter.Language
	if entry.Language != nil {
		lang = entry.Language()
	}
	if lang == nil {
		return ""
	}

	hasSymbol := func(symbol string) bool {
		_, ok := lang.SymbolForName(symbol, true)
		return ok
	}

	lines := make([]string, 0, 32)
	seen := make(map[string]struct{}, len(inferredTagsQueryPatterns))
	for _, pattern := range inferredTagsQueryPatterns {
		missing := false
		for _, symbol := range pattern.Symbols {
			if !hasSymbol(symbol) {
				missing = true
				break
			}
		}
		if missing {
			continue
		}
		if _, ok := seen[pattern.Query]; ok {
			continue
		}
		seen[pattern.Query] = struct{}{}
		lines = append(lines, pattern.Query)
	}

	query := strings.Join(lines, "\n")
	// Store only if this entry is still the current registration for
	// the name at check time: a stale copy computes its own answer
	// and is never served the new one (a hit requires the cached gen
	// to equal the entry's), and a never-registered entry (gen 0) is
	// computed but not cached. A registration between that check and
	// the store can leave a value from the older generation in the
	// cache; such a value is never returned for the current registration,
	// and the next lookup through the current registration replaces it.
	if generationIsCurrent(entry.gen, name) {
		inferredTagsQueryCache.Store(name, inferredTagsQueryCacheEntry{gen: entry.gen, query: query})
	}
	return query
}
