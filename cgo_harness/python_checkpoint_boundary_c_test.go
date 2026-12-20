//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"testing"
	"unsafe"

	"github.com/odvcencio/gotreesitter/cgo_harness/internal/scandiff"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
)

func TestPythonIndentCheckpointMatchesPinnedC(t *testing.T) {
	language := grammars.PythonLanguage()
	cLanguage, err := COracleLanguage("python")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{510, 511} {
		t.Run(strconv.Itoa(n)+" indents", func(t *testing.T) {
			state := make([]byte, 2+2*n) // no delimiters, then little-endian non-root indents
			for i := 1; i <= n; i++ {
				binary.LittleEndian.PutUint16(state[2*i:], uint16(i))
			}
			src := append([]byte{'\n'}, bytes.Repeat([]byte{' '}, n+1)...)
			src = append(src, 'x')

			scanner, err := newGoSide(language)
			if err != nil {
				t.Fatal(err)
			}
			defer scanner.sc.Close()
			valid := make([]bool, len(language.ExternalSymbols))
			if len(valid) <= 1 {
				t.Fatalf("Python external token mask has %d entries", len(valid))
			}
			valid[1] = true // INDENT
			var goOut ccore.ExtScan
			if !scanner.sc.Scan(src, 0, 0, 0, state, valid, scanner.buf, &goOut) {
				t.Fatal("Go scanner rejected INDENT")
			}

			driver, err := scandiff.New(unsafe.Pointer(cLanguage.Inner), "", "")
			if err != nil {
				t.Fatal(err)
			}
			defer driver.Close()
			driver.SetSource(src)
			cOut := driver.Call(0, 0, 0, valid, state)
			if cOut.Crash != 0 || cOut.InvalidInput != "" || cOut.GuardFailed {
				t.Fatalf("pinned C scanner did not complete: %+v", cOut)
			}
			if !cOut.Found {
				t.Fatal("pinned C scanner rejected INDENT")
			}

			if goOut.StateLen != int(scandiff.MaxStateLen) || cOut.StateLen != int64(scandiff.MaxStateLen) || int64(len(cOut.State)) != cOut.StateLen {
				t.Fatalf("serialized lengths Go=%d C=%d (returned %d bytes), want %d", goOut.StateLen, cOut.StateLen, len(cOut.State), scandiff.MaxStateLen)
			}
			goState := scanner.buf[:goOut.StateLen]
			if !bytes.Equal(goState, cOut.State) {
				t.Fatalf("serialized states differ (Go %d bytes, C %d bytes)", len(goState), len(cOut.State))
			}
			if got := binary.LittleEndian.Uint16(goState[len(goState)-2:]); got != 511 {
				t.Errorf("final serialized indent = %d, want 511", got)
			}
			if goOut.CheckpointIncomplete != (n == 511) {
				t.Errorf("Go CheckpointIncomplete = %t for %d prior indents, want %t", goOut.CheckpointIncomplete, n, n == 511)
			}
		})
	}
}
