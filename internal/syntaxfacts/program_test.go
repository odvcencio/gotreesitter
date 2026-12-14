package syntaxfacts

import (
	"reflect"
	"sync"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/declarationfacts"
)

func testGrammar() declarationfacts.Grammar {
	names := []string{"end", "function", "identifier", "list", "parameter", "call", "spread"}
	fields := map[string]uint16{"name": 1, "parameters": 2, "type": 3, "arguments": 4}
	return declarationfacts.Grammar{Names: names,
		Symbol: func(name string) (uint16, bool) {
			for i, n := range names {
				if n == name {
					return uint16(i), true
				}
			}
			return 0, false
		},
		Field: func(name string) (uint16, bool) { f, ok := fields[name]; return f, ok }}
}

func TestCompileOwnsRowsAndFailsClosed(t *testing.T) {
	g := testGrammar()
	sig := SignatureRule{NodeType: "function", Kind: "function", NameField: "name", NameNodeType: "identifier", ParametersField: "parameters", ListNodeTypes: []string{"list"}, Parameters: []ParameterRule{{NodeType: "parameter", NameField: "name", NameNodeType: "identifier", TypeField: "type"}}}
	args := CallArgumentRule{NodeType: "call", ArgumentsField: "arguments", ListNodeType: "list", SpreadNodeType: "spread", Kinds: []ExpressionKindRule{{NodeType: "identifier", Kind: "identifier"}}}
	p := CompileSignatures(g, []SignatureRule{sig})
	a := CompileArguments(g, []CallArgumentRule{args})
	sig.Parameters[0].TypeField = "absent"
	sig.ListNodeTypes[0] = "absent"
	args.Kinds[0].Kind = "changed"
	if p == nil || len(p.rules[1][0].parameters) != 1 || !p.rules[1][0].lists[3] || a.rules[5].kinds[2] != "identifier" {
		t.Fatal("rules were not owned")
	}
	if CompileSignatures(g, []SignatureRule{sig}) != nil {
		t.Fatal("unresolved signature compiled")
	}
	args.ArgumentsField = "absent"
	if CompileArguments(g, []CallArgumentRule{args}) != nil {
		t.Fatal("unresolved arguments compiled")
	}
	if CompileSignatures(g, nil) != nil || CompileArguments(g, nil) != nil {
		t.Fatal("empty rules compiled")
	}
	var signatures []SignatureFact
	var arguments []CallArgumentFact
	r := declarationfacts.Reader[int]{}
	ExtractSignatures(p, r, 0, nil, &signatures)
	ExtractArguments(a, r, 0, nil, nil, &arguments)
	ExtractSignatures((*Signatures)(nil), r, 1, nil, &signatures)
	ExtractArguments((*Arguments)(nil), r, 1, nil, nil, &arguments)
	ExtractSignatures(p, r, 1, nil, nil)
	ExtractArguments(a, r, 1, nil, nil, nil)
	if len(signatures) != 0 || len(arguments) != 0 {
		t.Fatal("nil extraction changed facts")
	}
}

func TestCompileNewSignatureFieldsFailClosed(t *testing.T) {
	g := testGrammar()
	good := SignatureRule{NodeType: "function", Kind: "function", NameField: "name", NameNodeType: "identifier", ParametersField: "parameters", ListNodeTypes: []string{"list"},
		Parameters: []ParameterRule{{NodeType: "parameter", NameField: "name", NameNodeType: "identifier", TypeField: "type"}}}
	if !ValidSignatureRule(g, good) {
		t.Fatal("base rule invalid")
	}
	for name, mutate := range map[string]func(*SignatureRule){
		"wrapper absent":        func(r *SignatureRule) { r.TypeWrapperNodeTypes = []string{"absent"} },
		"delegate without type": func(r *SignatureRule) { r.DelegateField = "name" },
		"delegate type only":    func(r *SignatureRule) { r.DelegateNodeTypes = []string{"function"} },
		"delegate field absent": func(r *SignatureRule) { r.DelegateField, r.DelegateNodeTypes = "absent", []string{"function"} },
		"delegate node absent":  func(r *SignatureRule) { r.DelegateField, r.DelegateNodeTypes = "name", []string{"absent"} },
		"single field absent":   func(r *SignatureRule) { r.SingleParameterField = "absent" },
		"parent field absent":   func(r *SignatureRule) { r.ParentChildField, r.ParentChildNodeType = "absent", "identifier" },
		"parent node absent":    func(r *SignatureRule) { r.ParentChildField, r.ParentChildNodeType = "name", "absent" },
		"variadic wrapper":      func(r *SignatureRule) { r.Parameters[0].VariadicNodeTypes = []string{"absent"} },
		"anonymous pattern":     func(r *SignatureRule) { r.Parameters[0].AnonymousPatterns = []string{"absent"} },
		"modifier absent":       func(r *SignatureRule) { r.ModifierNodeTypes = []string{"absent"} },
	} {
		t.Run(name, func(t *testing.T) {
			bad := good
			bad.Parameters = append([]ParameterRule(nil), good.Parameters...)
			mutate(&bad)
			if ValidSignatureRule(g, bad) {
				t.Fatal("invalid rule compiled")
			}
		})
	}
	ok := good
	ok.Parameters = []ParameterRule{{NodeType: "parameter", NameField: "name", NameNodeType: "identifier", TypeField: "type", TypeOptional: true, Optional: true, VariadicNodeTypes: []string{"spread"}, UnwrapVariadic: true, AnonymousPatterns: []string{"call"}}}
	ok.TypeWrapperNodeTypes, ok.DelegateField, ok.DelegateNodeTypes, ok.SingleParameterField = []string{"list"}, "name", []string{"function"}, "type"
	if !ValidSignatureRule(g, ok) {
		t.Fatal("valid extended rule failed to compile")
	}
}

func TestCompileParameterAndSpreadExtensionsFailClosed(t *testing.T) {
	g := testGrammar()
	good := SignatureRule{NodeType: "function", Kind: "function", NameField: "name", NameNodeType: "identifier", ParametersField: "parameters", ListNodeTypes: []string{"list"},
		Parameters: []ParameterRule{{NodeType: "identifier", NameSelf: true}, {NodeType: "parameter", NameNodeType: "identifier", NameNodeTypes: []string{"spread"}, VariadicNodeTypes: []string{"spread"}}}}
	if !ValidSignatureRule(g, good) {
		t.Fatal("untyped, unfielded parameter rows were rejected")
	}
	for name, mutate := range map[string]func(*SignatureRule){
		"name node with a field":    func(r *SignatureRule) { r.Parameters[0].NameField = "name" },
		"name node with a type":     func(r *SignatureRule) { r.Parameters[0].TypeField = "type" },
		"name node with extra type": func(r *SignatureRule) { r.Parameters[0].NameNodeTypes = []string{"spread"} },
		"absent name type":          func(r *SignatureRule) { r.Parameters[1].NameNodeTypes = []string{"absent"} },
		"absent variadic type":      func(r *SignatureRule) { r.Parameters[1].VariadicNodeTypes = []string{"absent"} },
	} {
		bad := good
		bad.Parameters = append([]ParameterRule(nil), good.Parameters...)
		mutate(&bad)
		if ValidSignatureRule(g, bad) {
			t.Errorf("%s: rule compiled", name)
		}
	}
	args := CallArgumentRule{NodeType: "call", ArgumentsField: "arguments", ListNodeType: "list", SpreadNodeType: "spread", SpreadNodeTypes: []string{"list"}}
	a := CompileArguments(g, []CallArgumentRule{args})
	args.SpreadNodeTypes[0] = "absent"
	if a == nil || !a.rules[5].spread[6] || !a.rules[5].spread[3] {
		t.Fatal("spread node types were not compiled and owned")
	}
	if ValidCallArgumentRule(g, args) {
		t.Fatal("unresolved spread node type compiled")
	}
}

func TestCompileUntypedParametersAndValueRows(t *testing.T) {
	g := testGrammar()
	good := SignatureRule{NodeType: "function", Kind: "function", NameField: "name", NameNodeType: "identifier", DelegateField: "type", DelegateNodeTypes: []string{"function"},
		ParametersField: "parameters", SingleParameterField: "name", ListNodeTypes: []string{"list"}, RequireContainer: true,
		Parameters: []ParameterRule{{NodeType: "identifier", NameSelf: true}, {NodeType: "parameter", NameNodeType: "identifier", Variadic: true}}}
	p := CompileSignatures(g, []SignatureRule{good})
	if p == nil {
		t.Fatal("untyped value row did not compile")
	}
	c := p.rules[1][0]
	if len(c.parameters[2]) != 1 || !c.parameters[2][0].self || c.parameters[2][0].typ != 0 || !c.parameters[4][0].variadic || c.delegate == 0 || c.single == 0 || !c.requireContainer {
		t.Fatalf("compiled row = %#v", c)
	}
	for name, mutate := range map[string]func(*SignatureRule){
		"value field without node": func(r *SignatureRule) { r.DelegateNodeTypes = nil },
		"value node without field": func(r *SignatureRule) { r.DelegateField = "" },
		"absent value node":        func(r *SignatureRule) { r.DelegateNodeTypes = []string{"absent"} },
		"absent alt field":         func(r *SignatureRule) { r.SingleParameterField = "absent" },
		"absent parent token":      func(r *SignatureRule) { r.ParentChildField, r.ParentChildNodeType = "name", "absent" },
		"self name with name field": func(r *SignatureRule) {
			r.Parameters = []ParameterRule{{NodeType: "identifier", NameSelf: true, NameField: "name", NameNodeType: "identifier"}}
		},
		"absent type field": func(r *SignatureRule) {
			r.Parameters = []ParameterRule{{NodeType: "parameter", NameNodeType: "identifier", TypeField: "absent"}}
		},
	} {
		bad := good
		mutate(&bad)
		if ValidSignatureRule(g, bad) {
			t.Errorf("%s: invalid row compiled", name)
		}
	}
	standalone := CallArgumentRule{NodeType: "call", ArgumentsField: "arguments", ListNodeType: "list", Standalone: true}
	if a := CompileArguments(g, []CallArgumentRule{standalone}); a == nil || !a.rules[5].standalone {
		t.Fatal("standalone flag lost")
	}
}

func TestSignaturesAndArgumentsConcurrentReaders(t *testing.T) {
	type node struct {
		symbol     uint16
		parent     int
		children   []int
		fields     []uint16
		start, end uint32
	}
	g := testGrammar()
	makeReader := func(nodes []node) declarationfacts.Reader[int] {
		return declarationfacts.Reader[int]{
			Language:   "unregistered",
			Symbol:     func(n int) uint16 { return nodes[n].symbol },
			Parent:     func(n int) int { return nodes[n].parent },
			ChildCount: func(n int) int { return len(nodes[n].children) },
			Child:      func(n, i int) int { return nodes[n].children[i] },
			Field:      func(n, i int) uint16 { return nodes[n].fields[i] },
			Missing:    func(int) bool { return false },
			Named:      func(int) bool { return true },
			Text:       func(n int, s []byte) string { return string(s[nodes[n].start:nodes[n].end]) },
			NodeType:   func(n int) string { return g.Names[nodes[n].symbol] },
			StartByte:  func(n int) uint32 { return nodes[n].start },
			EndByte:    func(n int) uint32 { return nodes[n].end },
		}
	}

	// function(name: identifier, parameters: list(parameter(name: identifier, type: identifier))) + call(arguments: list(identifier))
	srcA := "fnA(x int) call(a)"
	nodesA := []node{
		{},
		{symbol: 1, children: []int{2, 3, 7}, fields: []uint16{1, 2, 0}, start: 0, end: 18},
		{symbol: 2, parent: 1, start: 0, end: 3},
		{symbol: 3, parent: 1, children: []int{4}, fields: []uint16{0}, start: 3, end: 10},
		{symbol: 4, parent: 3, children: []int{5, 6}, fields: []uint16{1, 3}, start: 4, end: 9},
		{symbol: 2, parent: 4, start: 4, end: 5},
		{symbol: 2, parent: 4, start: 6, end: 9},
		{symbol: 5, parent: 1, children: []int{8}, fields: []uint16{4}, start: 11, end: 18},
		{symbol: 3, parent: 7, children: []int{9}, fields: []uint16{0}, start: 15, end: 18},
		{symbol: 2, parent: 8, start: 16, end: 17},
	}
	srcB := "fnB(y str) call(b, c)"
	nodesB := []node{
		{},
		{symbol: 1, children: []int{2, 3, 7}, fields: []uint16{1, 2, 0}, start: 0, end: 21},
		{symbol: 2, parent: 1, start: 0, end: 3},
		{symbol: 3, parent: 1, children: []int{4}, fields: []uint16{0}, start: 3, end: 10},
		{symbol: 4, parent: 3, children: []int{5, 6}, fields: []uint16{1, 3}, start: 4, end: 9},
		{symbol: 2, parent: 4, start: 4, end: 5},
		{symbol: 2, parent: 4, start: 6, end: 9},
		{symbol: 5, parent: 1, children: []int{8}, fields: []uint16{4}, start: 11, end: 21},
		{symbol: 3, parent: 7, children: []int{9, 10}, fields: []uint16{0, 0}, start: 15, end: 21},
		{symbol: 2, parent: 8, start: 16, end: 17},
		{symbol: 2, parent: 8, start: 19, end: 20},
	}

	sigs := CompileSignatures(g, []SignatureRule{{
		NodeType: "function", Kind: "function", NameField: "name", NameNodeType: "identifier",
		ParametersField: "parameters", ListNodeTypes: []string{"list"},
		Parameters: []ParameterRule{{NodeType: "parameter", NameField: "name", NameNodeType: "identifier", TypeField: "type"}},
	}})
	args := CompileArguments(g, []CallArgumentRule{{
		NodeType: "call", ArgumentsField: "arguments", ListNodeType: "list",
		Kinds: []ExpressionKindRule{{NodeType: "identifier", Kind: "identifier"}},
	}})
	rA, rB := makeReader(nodesA), makeReader(nodesB)
	accept := func(int, []byte) bool { return true }

	var wantSigA, wantSigB []SignatureFact
	var wantArgA, wantArgB []CallArgumentFact
	ExtractSignatures(sigs, rA, 1, []byte(srcA), &wantSigA)
	ExtractSignatures(sigs, rB, 1, []byte(srcB), &wantSigB)
	ExtractArguments(args, rA, 1, []byte(srcA), accept, &wantArgA)
	ExtractArguments(args, rB, 1, []byte(srcB), accept, &wantArgB)

	var wg sync.WaitGroup
	for gID := 0; gID < 8; gID++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				var gotSig []SignatureFact
				var gotArg []CallArgumentFact
				if (id+i)%2 == 0 {
					ExtractSignatures(sigs, rA, 1, []byte(srcA), &gotSig)
					ExtractArguments(args, rA, 1, []byte(srcA), accept, &gotArg)
					if !reflect.DeepEqual(gotSig, wantSigA) || !reflect.DeepEqual(gotArg, wantArgA) {
						t.Errorf("tree A mismatch: sig=%#v arg=%#v", gotSig, gotArg)
						return
					}
				} else {
					ExtractSignatures(sigs, rB, 1, []byte(srcB), &gotSig)
					ExtractArguments(args, rB, 1, []byte(srcB), accept, &gotArg)
					if !reflect.DeepEqual(gotSig, wantSigB) || !reflect.DeepEqual(gotArg, wantArgB) {
						t.Errorf("tree B mismatch: sig=%#v arg=%#v", gotSig, gotArg)
						return
					}
				}
			}
		}(gID)
	}
	wg.Wait()
}
