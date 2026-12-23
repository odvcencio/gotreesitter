# Upstream grammar patches

These patches are narrow, pinned overlays applied by `cmd/ts2go` before it
extracts a grammar table. They exist only when an upstream grammar has a
confirmed correctness gap that must be shipped before its next release.

`tree-sitter-typescript-import-type.patch` closes confirmed gaps. It:

- adds the `import_type` production, including qualified generic imports;
- adds TypeScript variance annotations from upstream pull request 361;
- separates adjacent generic call signatures at a newline;
- permits a contextual `in` property after a newline in an object type;
- accepts predefined type keywords and `keyof` as required and optional tuple
  labels;
- accepts type arguments on tagged template calls, such as
  ``tag<string[]>`text` ``;
- accepts ES2018 tagged-template invalid backslash escapes (such as
  ``String.raw`\x` ``, ``String.raw`\u945` ``, and
  ``String.raw`C:\Users\a b\.t3\x` ``) via `_tagged_template_string` aliased
  to `template_string`, while keeping strict escapes in regular strings and
  untagged templates (#1669 / tree-sitter-javascript#337);
- accepts contextual `as` and `satisfies` bindings immediately after `let`
  (including `let as = 1;`, `let satisfies = 1;`, `let as: number = 1;`,
  `let as!: number;`, and `for (let as of/in xs) {}`) via hidden
  `_contextual_lexical_declaration` / `_contextual_variable_declarator`
  aliases, while preserving `as_expression` / `satisfies_expression` and
  static `{lexical_declaration, primary_expression}` precedence for normal
  `let` declarations (#2120); and
- accepts `unique` as an expression identifier while preserving `unique symbol`.

Required and optional tuple names use the identifier token, single-word
predefined type keywords, and `keyof`.
The conflicts preserve labeled `[symbol?: string]` and unlabeled `[symbol?]`.
Contextual names such as `get` and `async` stay identifiers in bare tuple
elements, including `[get?]`. The `keyof` operator still works in
`[keyof Shape]` and `[(keyof Shape)?]`. Regression coverage is tracked in
issues #1429 and #1431.

The call-signature rule uses its dedicated automatic-semicolon token. It does
not change the generic automatic-semicolon rule.

The patch applies to the TypeScript commit pinned in `../languages.lock`.
Regeneration fails if upstream changes the surrounding grammar shape. Remove
each source change after an upstream release includes the same behavior. Then,
refresh both TypeScript and TSX blobs and their parity fixtures.

`tree-sitter-tsx-jsx-text-ampersand.patch` keeps bare ampersands inside
JSX text, as TypeScript does. Complete HTML character references remain
separate tokens. The patch applies after the shared TypeScript patch and
changes only the TSX scanner. It preserves the Go runtime behavior covered
by issue #1242. Remove it when the pinned upstream scanner accepts the
same text and passes the entity boundary tests.

`tree-sitter-javascript-jsx-text-ampersand.patch` is the TSX JSX text patch
applied to the JavaScript scanner (`src/scanner.c`). It keeps a bare ampersand
inside JSX text, such as `<p>Org & Team</p>` and `<p>AT&T</p>`, and leaves a
complete HTML character reference such as `&amp;` as its own token. It changes
only the scanner, and the oracle builds and the Go scanner's C-faithful mode
follow it. Remove it when the pinned upstream scanner accepts the same text
and passes the entity boundary tests.

`tree-sitter-javascript-tagged-template-escapes.patch` adds ES2018
tagged-template invalid backslash escape support (`_tagged_template_string`,
aliased to `template_string` in `call_expression`) to `grammar.js` for
differential testing against the owned JavaScript Go DSL
(`grammargen/javascript_tablebuild.go`). The C oracle regenerates
`src/parser.c` with `tree-sitter 0.27.1` so both sides match
`TableBuilderTreeSitter`. Remove it when pinned upstream `tree-sitter-javascript`
resolves issue 337.

`tree-sitter-yaml-multiline-quoted-scalars.patch` repairs quoted scalar
continuation and termination after a line break. It applies to the YAML commit
pinned in `../languages.lock`. The YAML Go DSL and Go scanner contain the same
behavior. Keep the C oracle patch until the pinned upstream revision includes
the correction.

`tree-sitter-go-method-type-parameters.patch` adds an optional
`type_parameters` field (`$.type_parameter_list`) and the
`[$.type_parameter_declaration, $._simple_type]` conflict entry to
`method_declaration`, matching `tree-sitter/tree-sitter-go#198` on top of the
Go commit pinned in `../languages.lock`. The owned Go DSL
(`grammargen/go_grammar.go`, `applyGoMethodTypeParameters`) contains the same
overlay, and the C oracle regenerates `src/parser.c` with `tree-sitter 0.27.1`
so both sides match `TableBuilderTreeSitter`. Keep the C oracle patch until the
pinned upstream Go commit includes `type_parameters` on `method_declaration`.

`tree-sitter-go-syntax.patch` applies after the Go method patch. Its first hunk
allows the last `const_spec` to end directly before `)` while still requiring
a separator between specs, as in `tree-sitter/tree-sitter-go#206`. The Go DSL
uses `applyGoConstGroupTerminators` for the same rule. Remove this hunk when
the pinned Go grammar accepts `const ( F = 1 )` and `const ( G = 1; H = 2 )`
without accepting `const ( G = 1 H = 2 )`.

The next three hunks mirror `tree-sitter/tree-sitter-go#205` and
`applyGoEmptyInitializers`. The `if`, expression switch and type switch
headers accept a semicolon without a preceding simple statement. Remove
these hunks when the Go pin accepts empty initializers in all three headers
and still requires an `if` condition.

The last hunk mirrors `tree-sitter/tree-sitter-go#202` and
`applyGoNewExpressionArguments`. It accepts Go 1.26 expressions such as
`new(42)` while preferring a type when both readings are possible. That
upstream pull request was still open when checked on 14 December 2026, so
this hunk carries a grammar change ahead of upstream. Remove that hunk when
the pinned grammar handles these expressions itself.

The upstream pull requests `tree-sitter/tree-sitter-go#205` and
`tree-sitter/tree-sitter-go#206` were also open and not merged on
14 December 2026. Every hunk of this patch therefore carries a grammar change
ahead of upstream (#206, #205 and #202), and the patched `grammar.js` differs
from the pinned file only by the method patch and these three changes.

`tree-sitter-python-pep696-type-parameters.patch` adds PEP 696 type parameter
defaults (`[T = int]`, `[T: Bound = int]`, `[*Ts = *tuple[...]]`, `[**P = [...]]`)
to generic `function_definition`, `class_definition`, and `type_alias_statement`
declarations, matching `tree-sitter/tree-sitter-python#366` and the owned
Python DSL (`grammargen/python_tablebuild.go`, `applyPythonPEP696TypeParameterDefaults`).
The C oracle regenerates `src/parser.c` with `tree-sitter 0.27.1` so both sides
match `TableBuilderTreeSitter`. Remove this patch when the pinned upstream Python
grammar includes PEP 696 type parameter defaults.

`tree-sitter-make-function-variables.patch` accepts bare variable references
whose names also name builtin functions, such as `$(file)`, `${dir}` and
`$(foreach file,files,$(file))`. It aliases the existing function-name tokens
to `word` only inside a delimited variable reference, keeping function calls
and their argument boundaries intact. It also accepts `export` as a literal
target when a rule separator touches it, so `export:` has a `targets (word)`
node. GNU Make reads a whitespace-delimited `export` as a directive, so
`export : dep` and `export NAME := value` remain export directives.
A final comma in a function call can stand for an empty argument, as in
`$(if $(OPT),--opt $(OPT),)`. In recipes and `!=` shell assignments, `$$`
takes precedence as an escape. This leaves `$$(cmd 2>&1 | head -1)` to the
shell while keeping single-dollar Make references visible inside it.
Both the Go parser and the C oracle use this overlay.

The Make repository has no npm lockfile. Regeneration requires
`tree-sitter 0.24.7`, the version pinned by `cgo_harness/docker/Dockerfile`,
and rejects a different version. Both blob extraction and C-oracle loading apply the same
patch and generator. Remove the overlay after the pinned Make grammar includes
these corrections, then refresh the blob and run the Make
regression, corpus and Go/C parity tests.

`tree-sitter-fish-no-word-token.patch` drops `word: ($) => $.word` from the
pinned Fish grammar. With `word` set to `$.word`, tree-sitter sets
`keyword_capture_token = sym_word` and marks actions on statement-initial
commands non-reusable whenever external token `_begin_brace` is active, which
disables incremental subtree reuse across `program_repeat1` and `command`
nodes. Dropping `word` restores incremental subtree reuse while preserving the
symbol table, external scanner symbols, and Fish keyword tokenization via
maximal-munch lexical precedence. The owned Go DSL (`grammargen/fish_grammar.go`)
contains the same change, and the C oracle regenerates `src/parser.c` with
`tree-sitter 0.27.1` so both sides match `TableBuilderTreeSitter`.

The following six differential C-oracle overlays repair upstream C scanner
defects for `GrammarMaintenanceOwn` grammars whose canonical sources live in
`grammargen/<lang>_grammar.go` and `grammars/runtime/<lang>_scanner.go`. They
exist so `scandiff` and the graduation gate can differentially verify our Go
runtime without the upstream C scanner hanging, crashing, corrupting state, or
racing on globals; the four ABI-14 grammars (`cobol`, `disassembly`, `jsonnet`,
`rst`) also regenerate `src/parser.c` from `src/grammar.json` with pinned
`tree-sitter 0.27.1` (`--abi 15`) to match `internal/tablebuild`:

- `tree-sitter-cobol-scanner-eof.patch`: guards the columns 0–5 prefix loop
  with `!lexer->eof(lexer)` so short lines never infinite-loop, and fixes the
  keyword loop out-of-bounds read and `char` lookahead truncation.
- `tree-sitter-disassembly-scanner-state.patch`: moves `EXPECTED_BYTES_COUNT`
  and `EXPECTED_BYTES_WIDTH` out of file globals into a per-instance struct
  with 8-byte LE serialization and clean reset on empty `deserialize`.
- `tree-sitter-earthfile-scanner-fixes.patch`: handles `\v` (`0x0b`) and C
  locale ASCII space in the whitespace loop so vertical tabs never
  infinite-loop, and uses padding-free 5-byte LE serialization with canonical
  bool deserialization (`buffer[4] != 0`).
- `tree-sitter-jsonnet-scanner-state.patch`: moves `inside_node`,
  `ending_char`, and `level_count` out of file globals into a per-instance
  struct, resets all fields on empty/short `deserialize`, resets `ending_char`
  for `|||` block strings, and fixes `\` escape handling in string content.
- `tree-sitter-nickel-scanner-safety.patch`: adds empty-stack guards before
  `VEC_BACK`/`VEC_POP`, fixes `uint8_t` size overflow in `serialize` and
  `(uint8_t)` length truncation / `assert` abort in `deserialize`.
- `tree-sitter-rst-scanner-serialization.patch`: fixes the byte-count vs
  element-count bug in `rst_scanner_serialize` and the reversed `memcpy`
  arguments in `rst_scanner_deserialize`, using 4-byte LE `int32` stack
  encoding capped at `RST_SCANNER_STACK_MAX_CAPACITY`.
