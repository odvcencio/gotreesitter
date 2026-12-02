package engine

// buildArithmeticLanguage constructs a hand-built LR grammar for simple
// arithmetic expressions:
//
//	expression -> NUMBER
//	expression -> expression PLUS NUMBER
//
// Symbols:
//
//	0: EOF
//	1: NUMBER (terminal, named)
//	2: PLUS "+" (terminal, anonymous)
//	3: expression (nonterminal, named)
//
// LR States (Tree-sitter C table layout: state 0 is the error state, state 1 is start):
//
//	State 0 (error):       no actions
//	State 1 (start):       NUMBER -> shift 2, expression -> goto 3
//	State 2 (saw NUMBER):  any -> reduce expression->NUMBER (1 child)
//	State 3 (saw expr):    PLUS -> shift 4, EOF -> accept
//	State 4 (saw expr +):  NUMBER -> shift 5
//	State 5 (saw e+N):     any -> reduce expression->expression PLUS NUMBER (3 children)
//
// Lexer DFA:
//
//	State 0: start (dispatches digits, '+', whitespace)
//	State 1: in number (accept Symbol 1)
//	State 2: saw '+' (accept Symbol 2)
//	State 3: whitespace (skip)
func buildArithmeticLanguage() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:               "arithmetic",
		SymbolCount:        4,
		TokenCount:         3,
		ExternalTokenCount: 0,
		StateCount:         6,
		LargeStateCount:    6,
		InitialState:       1,
		FieldCount:         0,
		ProductionIDCount:  2,

		SymbolNames: []string{"EOF", "NUMBER", "+", "expression"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "NUMBER", Visible: true, Named: true},
			{SymbolName: "+", Visible: true, Named: false},
			{SymbolName: "expression", Visible: true, Named: true},
		},
		FieldNames: []string{""},

		// ParseActions indexed by the action index stored in the parse table.
		// Nonterminal entries in ParseTable store direct target state IDs.
		//
		// Index 0: no-op / error (empty actions)
		// Index 1: Shift to state 2 (NUMBER in state 1)
		// Index 2: Reduce expression -> NUMBER (1 child, symbol 3, production 0)
		// Index 3: Shift to state 4 (PLUS in state 3)
		// Index 4: Accept (EOF in state 3)
		// Index 5: Shift to state 5 (NUMBER in state 4)
		// Index 6: Reduce expression -> expr PLUS NUMBER (3 children, symbol 3, production 1)
		ParseActions: []ParseActionEntry{
			// 0: error / no action
			{Actions: nil},
			// 1: shift to state 2
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},
			// 2: reduce expression -> NUMBER
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 3, ChildCount: 1, ProductionID: 0}}},
			// 3: shift to state 4
			{Actions: []ParseAction{{Type: ParseActionShift, State: 4}}},
			// 4: accept
			{Actions: []ParseAction{{Type: ParseActionAccept}}},
			// 5: shift to state 5
			{Actions: []ParseAction{{Type: ParseActionShift, State: 5}}},
			// 6: reduce expression -> expression PLUS NUMBER
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 3, ChildCount: 3, ProductionID: 1}}},
		},

		// Dense parse table: [state][terminal] -> action index, [state][nonterminal] -> target state
		// Columns: EOF(0), NUMBER(1), PLUS(2), expression(3)
		ParseTable: [][]uint16{
			// State 0: error state
			{0, 0, 0, 0},
			// State 1: shift NUMBER->2, goto expression->3
			{0, 1, 0, 3},
			// State 2: reduce on any terminal
			{2, 2, 2, 0},
			// State 3: accept on EOF, shift PLUS->4
			{4, 0, 3, 0},
			// State 4: shift NUMBER->5
			{0, 5, 0, 0},
			// State 5: reduce on any terminal
			{6, 6, 6, 0},
		},

		// All 6 parser states use the same lex DFA start state (0).
		LexModes: []LexMode{
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
		},

		// Lexer DFA for: NUMBER ([0-9]+), PLUS ('+'), whitespace (skip)
		LexStates: []LexState{
			// State 0: start
			{
				AcceptToken: 0,
				Skip:        false,
				Default:     -1,
				EOF:         -1,
				Transitions: []LexTransition{
					{Lo: '0', Hi: '9', NextState: 1},
					{Lo: '+', Hi: '+', NextState: 2},
					{Lo: ' ', Hi: ' ', NextState: 3},
					{Lo: '\t', Hi: '\t', NextState: 3},
					{Lo: '\n', Hi: '\n', NextState: 3},
				},
			},
			// State 1: in number (accept NUMBER = symbol 1)
			{
				AcceptToken: 1,
				Skip:        false,
				Default:     -1,
				EOF:         -1,
				Transitions: []LexTransition{
					{Lo: '0', Hi: '9', NextState: 1},
				},
			},
			// State 2: saw '+' (accept PLUS = symbol 2)
			{
				AcceptToken: 2,
				Skip:        false,
				Default:     -1,
				EOF:         -1,
				Transitions: nil,
			},
			// State 3: whitespace (skip)
			{
				AcceptToken: 0,
				Skip:        true,
				Default:     -1,
				EOF:         -1,
				Transitions: []LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 3},
					{Lo: '\t', Hi: '\t', NextState: 3},
					{Lo: '\n', Hi: '\n', NextState: 3},
				},
			},
		},
	})
}

// buildArithmeticRecoverLanguage is like buildArithmeticLanguage but adds a
// STAR token and a recover action in state 2. This lets tests verify that
// recovery can pop to an ancestor state and apply ParseActionRecover there.
func buildArithmeticRecoverLanguage() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:               "arithmetic_recover",
		SymbolCount:        5,
		TokenCount:         4,
		ExternalTokenCount: 0,
		StateCount:         6,
		LargeStateCount:    6,
		InitialState:       1,
		FieldCount:         0,
		ProductionIDCount:  2,

		SymbolNames: []string{"EOF", "NUMBER", "+", "*", "expression"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "NUMBER", Visible: true, Named: true},
			{SymbolName: "+", Visible: true, Named: false},
			{SymbolName: "*", Visible: true, Named: false},
			{SymbolName: "expression", Visible: true, Named: true},
		},
		FieldNames: []string{""},

		ParseActions: []ParseActionEntry{
			{Actions: nil}, // 0
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},                                   // 1
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 4, ChildCount: 1, ProductionID: 0}}}, // 2
			{Actions: []ParseAction{{Type: ParseActionShift, State: 4}}},                                   // 3
			{Actions: []ParseAction{{Type: ParseActionAccept}}},                                            // 4
			{Actions: []ParseAction{{Type: ParseActionShift, State: 5}}},                                   // 5
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 4, ChildCount: 3, ProductionID: 1}}}, // 6
			{Actions: []ParseAction{{Type: ParseActionRecover, State: 4}}},                                 // 7
		},

		// Columns: EOF(0), NUMBER(1), PLUS(2), STAR(3), expression(4)
		ParseTable: [][]uint16{
			{0, 0, 0, 0, 0}, // state 0 (error)
			{0, 1, 0, 0, 3}, // state 1 (start)
			{2, 2, 2, 2, 0}, // state 2
			{4, 0, 3, 7, 0}, // state 3
			{0, 5, 0, 0, 0}, // state 4
			{6, 6, 6, 6, 0}, // state 5
		},

		LexModes: []LexMode{
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
		},

		LexStates: []LexState{
			{
				AcceptToken: 0,
				Skip:        false,
				Default:     -1,
				EOF:         -1,
				Transitions: []LexTransition{
					{Lo: '0', Hi: '9', NextState: 1},
					{Lo: '+', Hi: '+', NextState: 2},
					{Lo: '*', Hi: '*', NextState: 4},
					{Lo: ' ', Hi: ' ', NextState: 3},
					{Lo: '\t', Hi: '\t', NextState: 3},
					{Lo: '\n', Hi: '\n', NextState: 3},
				},
			},
			{
				AcceptToken: 1,
				Skip:        false,
				Default:     -1,
				EOF:         -1,
				Transitions: []LexTransition{
					{Lo: '0', Hi: '9', NextState: 1},
				},
			},
			{
				AcceptToken: 2,
				Skip:        false,
				Default:     -1,
				EOF:         -1,
				Transitions: nil,
			},
			{
				AcceptToken: 0,
				Skip:        true,
				Default:     -1,
				EOF:         -1,
				Transitions: []LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 3},
					{Lo: '\t', Hi: '\t', NextState: 3},
					{Lo: '\n', Hi: '\n', NextState: 3},
				},
			},
			{
				AcceptToken: 3,
				Skip:        false,
				Default:     -1,
				EOF:         -1,
				Transitions: nil,
			},
		},
	})
}

// buildPrefixAcceptLanguage constructs a deliberately tiny GLR grammar whose
// state after "a" has a conflict on "b": reduce source -> "a" or shift "b".
// The reduced branch can accept immediately on the same "b" lookahead, while
// the shifted branch can still reduce source -> "a" "b" and accept at EOF.
func buildPrefixAcceptLanguage() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:               "prefix_accept",
		SymbolCount:        4,
		TokenCount:         3,
		ExternalTokenCount: 0,
		StateCount:         5,
		LargeStateCount:    5,
		InitialState:       1,
		FieldCount:         0,
		ProductionIDCount:  2,

		SymbolNames: []string{"EOF", "a", "b", "source"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "a", Visible: true, Named: false},
			{SymbolName: "b", Visible: true, Named: false},
			{SymbolName: "source", Visible: true, Named: true},
		},
		FieldNames: []string{""},

		ParseActions: []ParseActionEntry{
			{Actions: nil},
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 3, ChildCount: 1, ProductionID: 0}}},
			{Actions: []ParseAction{{Type: ParseActionShift, State: 3}}},
			{Actions: []ParseAction{{Type: ParseActionAccept}}},
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 3, ChildCount: 2, ProductionID: 1}}},
			{Actions: []ParseAction{
				{Type: ParseActionReduce, Symbol: 3, ChildCount: 1, ProductionID: 0},
				{Type: ParseActionShift, State: 3},
			}},
		},

		// Columns: EOF(0), a(1), b(2), source(3)
		ParseTable: [][]uint16{
			{0, 0, 0, 0}, // state 0 (error)
			{0, 1, 0, 4}, // state 1: shift "a"->2, goto source->4
			{2, 0, 6, 0}, // state 2: source -> "a", or conflict with "b"
			{5, 0, 0, 0}, // state 3: source -> "a" "b" at EOF
			{4, 0, 4, 0}, // state 4: accept at EOF, and prefix-accept on "b"
		},

		LexModes: []LexMode{
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
			{LexState: 0},
		},

		LexStates: []LexState{
			{
				AcceptToken: 0,
				Skip:        false,
				Default:     -1,
				EOF:         -1,
				Transitions: []LexTransition{
					{Lo: 'a', Hi: 'a', NextState: 1},
					{Lo: 'b', Hi: 'b', NextState: 2},
					{Lo: ' ', Hi: ' ', NextState: 3},
					{Lo: '\t', Hi: '\t', NextState: 3},
					{Lo: '\n', Hi: '\n', NextState: 3},
				},
			},
			{
				AcceptToken: 1,
				Skip:        false,
				Default:     -1,
				EOF:         -1,
			},
			{
				AcceptToken: 2,
				Skip:        false,
				Default:     -1,
				EOF:         -1,
			},
			{
				AcceptToken: 0,
				Skip:        true,
				Default:     -1,
				EOF:         -1,
				Transitions: []LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 3},
					{Lo: '\t', Hi: '\t', NextState: 3},
					{Lo: '\n', Hi: '\n', NextState: 3},
				},
			},
		},
	})
}

func buildKeywordStateLanguageDense() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:                "keyword_state_dense",
		SymbolCount:         4,
		TokenCount:          3,
		StateCount:          3,
		LargeStateCount:     3,
		KeywordCaptureToken: 1, // identifier
		KeywordLexStates: []LexState{
			{AcceptToken: 0},
			{AcceptToken: 1}, // capture token
			{AcceptToken: 2}, // keyword token
		},
		// columns: EOF(0), IDENT(1), KW_IF(2), stmt(3)
		ParseTable: [][]uint16{
			{0, 3, 4, 0}, // state 0: keyword allowed
			{0, 3, 0, 0}, // state 1: identifier-only
			{0, 0, 4, 0}, // state 2: keyword-only
		},
	})
}

func buildKeywordStateLanguageSmall() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:                "keyword_state_small",
		SymbolCount:         4,
		TokenCount:          3,
		StateCount:          2,
		LargeStateCount:     1,
		KeywordCaptureToken: 1, // identifier
		KeywordLexStates: []LexState{
			{AcceptToken: 0},
			{AcceptToken: 2}, // keyword token
		},
		// state 0 dense row: no keyword actions
		ParseTable: [][]uint16{
			{0, 3, 0, 0},
		},
		// state 1 uses small table and allows KW_IF (symbol 2).
		SmallParseTableMap: []uint32{0},
		SmallParseTable: []uint16{
			1, // group count
			4, // section action index
			1, // symbol count
			2, // KW_IF symbol
		},
	})
}
