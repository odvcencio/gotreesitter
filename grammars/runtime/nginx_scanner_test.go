//go:build !grammar_subset || grammar_subset_nginx

package grammarruntime

import (
	"reflect"
	"testing"
)

// C stores one byte per indent (C/src/scanner.c:61-73), so an indent above 255
// loses its high bits. The Go port matches C rather than widening the state.
func TestNginxSerializeKeepsOneByteLikeC(t *testing.T) {
	scanner := NginxExternalScanner{}
	state := scanner.Create().(*nginxScannerState)
	state.indents = []uint16{0, 128, 300, 1024}

	buf := make([]byte, 64)
	n := scanner.Serialize(state, buf)
	if want := []byte{128, 44, 0}; !reflect.DeepEqual(buf[:n], want) {
		t.Fatalf("Serialize = %v, want %v", buf[:n], want)
	}

	restored := scanner.Create().(*nginxScannerState)
	scanner.Deserialize(restored, buf[:n])
	if want := []uint16{0, 128, 44, 0}; !reflect.DeepEqual(restored.indents, want) {
		t.Fatalf("Deserialize indents = %v, want %v", restored.indents, want)
	}
}

func TestNginxDeserializeLegacySingleByteState(t *testing.T) {
	scanner := NginxExternalScanner{}
	state := scanner.Create().(*nginxScannerState)

	legacy := []byte{2, 10, 255}
	scanner.Deserialize(state, legacy)

	want := []uint16{0, 2, 10, 255}
	if !reflect.DeepEqual(state.indents, want) {
		t.Fatalf("Deserialize legacy indents = %v, want %v", state.indents, want)
	}
}
