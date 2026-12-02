//go:build !grammar_subset || grammar_subset_scala

package grammarruntime

import (
	"slices"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

func TestScalaScannerCheckpointCodec(t *testing.T) {
	scanner := ScalaExternalScanner{}
	tests := []scalaState{
		{lastIndentationSize: -1, lastColumn: -1},
		{lastIndentationSize: 7, lastNewlineCount: 3, lastColumn: 19},
		{indents: []int16{0, 2, 4, 32767}, lastIndentationSize: -32768, lastNewlineCount: 32767, lastColumn: -1},
		{lastIndentationSize: 2, lastColumn: 4, lastChar: 10, afterColonEol: 1},
		{lastIndentationSize: 2, lastColumn: 4, lastChar: 10, afterColonEol: 7},
	}
	for index := range tests {
		original := tests[index]
		buffer := make([]byte, 4096)
		size := scanner.Serialize(&original, buffer)
		if size == 0 {
			t.Fatalf("case %d did not produce a checkpoint", index)
		}
		restored := scalaState{indents: []int16{99}, lastIndentationSize: 99, lastNewlineCount: 99, lastColumn: 99}
		scanner.Deserialize(&restored, buffer[:size])
		if !scalaStatesEqual(restored, original) {
			t.Fatalf("case %d restored %+v, want %+v", index, restored, original)
		}
	}

	defaultState := scanner.Create().(*scalaState)
	if size := scanner.Serialize(defaultState, make([]byte, 4096)); size == 0 {
		t.Fatal("the default Scala state serialized as an absent checkpoint")
	}

	boundary := scalaState{indents: []int16{1, 2}, lastIndentationSize: 3, lastNewlineCount: 4, lastColumn: 5}
	required := scalaScannerCheckpointHeader + len(boundary.indents)*2
	if size := scanner.Serialize(&boundary, make([]byte, required)); size != required {
		t.Fatalf("exact-capacity checkpoint size = %d, want %d", size, required)
	}
	if size := scanner.Serialize(&boundary, make([]byte, required-1)); size != 0 {
		t.Fatalf("short checkpoint buffer produced %d bytes, want zero", size)
	}
	// C refuses a state above its 1024-byte buffer (scanner.c:166-168).
	maximum := scalaState{indents: make([]int16, (scalaScannerCTargetBuffer-scalaScannerCheckpointHeader)/2)}
	if size := scanner.Serialize(&maximum, make([]byte, 4096)); size != scalaScannerCTargetBuffer {
		t.Fatalf("maximum Scala checkpoint size = %d, want %d", size, scalaScannerCTargetBuffer)
	}
	overflow := scalaState{indents: make([]int16, len(maximum.indents)+1)}
	if size := scanner.Serialize(&overflow, make([]byte, 4096)); size != 0 {
		t.Fatalf("unrepresentable Scala state produced %d bytes, want zero", size)
	}
}

func TestScalaScannerCheckpointCodecIsInjective(t *testing.T) {
	states := []scalaState{
		{lastIndentationSize: -1, lastColumn: -1},
		{indents: []int16{0}, lastIndentationSize: -1, lastColumn: -1},
		{lastIndentationSize: 0, lastColumn: -1},
		{lastIndentationSize: -1, lastNewlineCount: 1, lastColumn: -1},
		{lastIndentationSize: -1, lastColumn: 0},
		{lastIndentationSize: -1, lastColumn: -1, lastChar: 1},
		{lastIndentationSize: -1, lastColumn: -1, afterColonEol: 1},
	}
	seen := make(map[string]int, len(states))
	for index := range states {
		buffer := make([]byte, 4096)
		size := (ScalaExternalScanner{}).Serialize(&states[index], buffer)
		if prior, exists := seen[string(buffer[:size])]; exists {
			t.Fatalf("states %d and %d produced the same checkpoint", prior, index)
		}
		seen[string(buffer[:size])] = index
	}
}

func TestScalaScannerCheckpointRestoreReusesIndentCapacity(t *testing.T) {
	original := scalaState{
		indents:             []int16{0, 2, 4, 6},
		lastIndentationSize: 8,
		lastNewlineCount:    2,
		lastColumn:          12,
	}
	buffer := make([]byte, 4096)
	scanner := ScalaExternalScanner{}
	size := scanner.Serialize(&original, buffer)
	restored := scalaState{indents: make([]int16, 0, len(original.indents))}

	allocations := testing.AllocsPerRun(1000, func() {
		scanner.Deserialize(&restored, buffer[:size])
	})
	if allocations != 0 {
		t.Fatalf("steady-state checkpoint restore allocations = %v, want zero", allocations)
	}
	if !scalaStatesEqual(restored, original) {
		t.Fatalf("restored state = %+v, want %+v", restored, original)
	}
}

func TestScalaScannerShortCheckpointResetsWithoutPanic(t *testing.T) {
	validState := scalaState{indents: []int16{2}, lastIndentationSize: 3, lastNewlineCount: 4, lastColumn: 5}
	valid := make([]byte, 4096)
	valid = valid[:(ScalaExternalScanner{}).Serialize(&validState, valid)]
	for _, checkpoint := range [][]byte{nil, valid[:1], valid[:scalaScannerCheckpointHeader-1]} {
		state := scalaState{indents: []int16{99}, lastIndentationSize: 99, lastNewlineCount: 99, lastColumn: 99, afterColonEol: 3}
		(ScalaExternalScanner{}).Deserialize(&state, checkpoint)
		want := scalaState{lastIndentationSize: -1, lastColumn: -1}
		if !scalaStatesEqual(state, want) {
			t.Fatalf("short checkpoint of %d bytes restored %+v, want %+v", len(checkpoint), state, want)
		}
	}
	// C ignores a trailing odd byte (scanner.c:219 integer division).
	state := scalaState{}
	(ScalaExternalScanner{}).Deserialize(&state, append(append([]byte(nil), valid...), 0))
	if !scalaStatesEqual(state, validState) {
		t.Fatalf("odd trailing byte restored %+v, want %+v", state, validState)
	}
}

func TestScalaScannerFailedScanRequiresEagerRollback(t *testing.T) {
	state := &scalaState{lastIndentationSize: 7, lastColumn: -1}
	valid := make([]bool, scaTokenCount)
	valid[scaTokAutoSemicolon] = true
	if (ScalaExternalScanner{}).Scan(state, newScalaExternalLexer([]byte("\n."), 0, 0, 0), valid) {
		t.Fatal("Scala automatic-semicolon rejection returned a token")
	}
	if state.lastIndentationSize != -1 {
		t.Fatalf("failed Scala scan preserved state unexpectedly: %+v", state)
	}
}

func scalaStatesEqual(left, right scalaState) bool {
	return slices.Equal(left.indents, right.indents) &&
		left.lastIndentationSize == right.lastIndentationSize &&
		left.lastNewlineCount == right.lastNewlineCount &&
		left.lastColumn == right.lastColumn &&
		left.lastChar == right.lastChar &&
		left.afterColonEol == right.afterColonEol
}

func newScalaExternalLexer(source []byte, pos int, row, col uint32) *gotreesitter.ExternalLexer {
	return scanner.NewHostLexer[*gotreesitter.ExternalLexer](source, pos, row, col)
}
