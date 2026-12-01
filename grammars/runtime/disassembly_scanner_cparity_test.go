//go:build (!grammar_subset || grammar_subset_disassembly) && !gotreesitter_no_copyleft

package grammarruntime

import (
	"sync"
	"testing"
)

func TestDisassemblyScannerCParityReproducers(t *testing.T) {
	sc := DisassemblyExternalScanner{}

	t.Run("serialize-deserialize-per-instance-state", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)

		// Zero state serializes to 0 bytes.
		var buf [16]byte
		if n := sc.Serialize(payload, buf[:]); n != 0 {
			t.Fatalf("zero state Serialize = %d, want 0", n)
		}

		// Scanning hex bytes updates expectedBytesCount and expectedBytesWidth.
		lexer := newPortParityLexer([]byte("48 89 e5  mov rbp, rsp\n"), 0, 0, 0)
		valid := []bool{false, true, true, false}
		if sc.Scan(payload, lexer, valid) {
			t.Fatal("hex bytes line prefix must return false for instruction")
		}
		n := sc.Serialize(payload, buf[:])
		if n != 8 {
			t.Fatalf("non-zero state Serialize = %d, want 8", n)
		}

		// Restore into an independent instance and verify memory dump recognition.
		payload2 := sc.Create()
		defer sc.Destroy(payload2)
		sc.Deserialize(payload2, buf[:n])
		st1 := payload.(*disasmState)
		st2 := payload2.(*disasmState)
		if *st1 != *st2 || st2.expectedBytesCount == 0 || st2.expectedBytesWidth == 0 {
			t.Fatalf("round-trip mismatch: st1=%+v st2=%+v", *st1, *st2)
		}

		// Empty or short Deserialize resets cleanly.
		sc.Deserialize(payload2, []byte{1, 2, 3})
		if st2.expectedBytesCount != 0 || st2.expectedBytesWidth != 0 {
			t.Fatalf("short Deserialize left stale state: %+v", *st2)
		}
		sc.Deserialize(payload2, nil)
		if st2.expectedBytesCount != 0 || st2.expectedBytesWidth != 0 {
			t.Fatalf("empty Deserialize left stale state: %+v", *st2)
		}
	})

	t.Run("empty-and-no-newline-inputs", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)

		// Empty input for CODE_IDENTIFIER returns false cleanly.
		lexer := newPortParityLexer(nil, 0, 0, 0)
		if sc.Scan(payload, lexer, []bool{true, false, false, false}) {
			t.Fatal("CODE_IDENTIFIER on empty input must return false")
		}

		// Empty input for ASSEMBLY_INSTRUCTION with non-zero expectedBytesCount
		// returns false cleanly and resets state.
		sc.Deserialize(payload, []byte{4, 0, 0, 0, 2, 0, 0, 0})
		valid := []bool{false, true, true, false}
		lexer = newPortParityLexer(nil, 0, 0, 0)
		if sc.Scan(payload, lexer, valid) {
			t.Fatal("ASSEMBLY_INSTRUCTION on empty input with expectedBytesCount=4 must return false")
		}
		st := payload.(*disasmState)
		if st.expectedBytesCount != 0 || st.expectedBytesWidth != 0 {
			t.Fatalf("empty input did not reset state: %+v", *st)
		}

		// Instruction without trailing newline matches cleanly.
		lexer = newPortParityLexer([]byte("nop"), 0, 0, 0)
		if !sc.Scan(payload, lexer, valid) {
			t.Fatal("instruction without trailing newline must match")
		}
		tok, ok := portParityLexerToken(lexer)
		if !ok || tok.Symbol != disasmDefaultSymTable[disasmTokInstruction] || tok.EndByte != 3 {
			t.Fatalf("got tok=%+v ok=%v", tok, ok)
		}
	})

	t.Run("concurrent-instances-are-race-free", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 100; i++ {
					p := sc.Create()
					valid := []bool{false, true, true, false}
					l1 := newPortParityLexer([]byte("55 48 89 e5  ....\n"), 0, 0, 0)
					_ = sc.Scan(p, l1, valid)
					var buf [8]byte
					n := sc.Serialize(p, buf[:])
					sc.Deserialize(p, buf[:n])
					l2 := newPortParityLexer([]byte("...."), 0, 0, 0)
					_ = sc.Scan(p, l2, valid)
					sc.Destroy(p)
				}
			}()
		}
		wg.Wait()
	})
}
