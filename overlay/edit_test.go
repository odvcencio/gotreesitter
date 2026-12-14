package overlay

import (
	"bytes"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func pt(row, col uint32) gotreesitter.Point {
	return gotreesitter.Point{Row: row, Column: col}
}

// spanEdit returns the single edit that turns oldSource into newSource.
//
// The edit starts after the common prefix of the two sources and ends
// before their common suffix. The prefix is moved back until it sits on
// a UTF-8 rune start in both sources, and the suffix is shrunk until
// its first byte is a rune start, so an edit never begins or ends in
// the middle of a multi-byte character. Prefix and suffix never overlap
// in either source.
//
// Points use byte columns: Row counts the newlines before the offset
// and Column counts bytes since the last newline (or since the start).
func spanEdit(oldSource, newSource []byte) gotreesitter.InputEdit {
	p, s := commonTrim(oldSource, newSource)

	startPoint := pointAt(oldSource[:p])
	oldEndPoint := advancePoint(startPoint, oldSource[p:len(oldSource)-s])
	newEndPoint := advancePoint(startPoint, newSource[p:len(newSource)-s])

	return gotreesitter.InputEdit{
		StartByte:   uint32(p),
		OldEndByte:  uint32(len(oldSource) - s),
		NewEndByte:  uint32(len(newSource) - s),
		StartPoint:  startPoint,
		OldEndPoint: oldEndPoint,
		NewEndPoint: newEndPoint,
	}
}

func TestSpanEdit(t *testing.T) {
	tests := []struct {
		name       string
		oldSource  string
		newSource  string
		startByte  uint32
		oldEndByte uint32
		newEndByte uint32
		startPoint gotreesitter.Point
		oldEnd     gotreesitter.Point
		newEnd     gotreesitter.Point
	}{
		{
			name:       "identical",
			oldSource:  "abc\ndef",
			newSource:  "abc\ndef",
			startByte:  7,
			oldEndByte: 7,
			newEndByte: 7,
			startPoint: pt(1, 3),
			oldEnd:     pt(1, 3),
			newEnd:     pt(1, 3),
		},
		{
			name:       "both empty",
			oldSource:  "",
			newSource:  "",
			startByte:  0,
			oldEndByte: 0,
			newEndByte: 0,
			startPoint: pt(0, 0),
			oldEnd:     pt(0, 0),
			newEnd:     pt(0, 0),
		},
		{
			name:       "insertion in the middle",
			oldSource:  "abcd",
			newSource:  "abXYcd",
			startByte:  2,
			oldEndByte: 2,
			newEndByte: 4,
			startPoint: pt(0, 2),
			oldEnd:     pt(0, 2),
			newEnd:     pt(0, 4),
		},
		{
			name:       "deletion",
			oldSource:  "abXYcd",
			newSource:  "abcd",
			startByte:  2,
			oldEndByte: 4,
			newEndByte: 2,
			startPoint: pt(0, 2),
			oldEnd:     pt(0, 4),
			newEnd:     pt(0, 2),
		},
		{
			name:       "replacement",
			oldSource:  "abXXcd",
			newSource:  "abYYcd",
			startByte:  2,
			oldEndByte: 4,
			newEndByte: 4,
			startPoint: pt(0, 2),
			oldEnd:     pt(0, 4),
			newEnd:     pt(0, 4),
		},
		{
			name:       "change at byte zero",
			oldSource:  "abc",
			newSource:  "xbc",
			startByte:  0,
			oldEndByte: 1,
			newEndByte: 1,
			startPoint: pt(0, 0),
			oldEnd:     pt(0, 1),
			newEnd:     pt(0, 1),
		},
		{
			name:       "change at the end",
			oldSource:  "abc",
			newSource:  "abx",
			startByte:  2,
			oldEndByte: 3,
			newEndByte: 3,
			startPoint: pt(0, 2),
			oldEnd:     pt(0, 3),
			newEnd:     pt(0, 3),
		},
		{
			name:       "old empty",
			oldSource:  "",
			newSource:  "ab\nc",
			startByte:  0,
			oldEndByte: 0,
			newEndByte: 4,
			startPoint: pt(0, 0),
			oldEnd:     pt(0, 0),
			newEnd:     pt(1, 1),
		},
		{
			name:       "new empty",
			oldSource:  "ab\nc",
			newSource:  "",
			startByte:  0,
			oldEndByte: 4,
			newEndByte: 0,
			startPoint: pt(0, 0),
			oldEnd:     pt(1, 1),
			newEnd:     pt(0, 0),
		},
		{
			name:       "no trailing newline across lines",
			oldSource:  "one\ntwo\nthree",
			newSource:  "one\nTWO\nthree",
			startByte:  4,
			oldEndByte: 7,
			newEndByte: 7,
			startPoint: pt(1, 0),
			oldEnd:     pt(1, 3),
			newEnd:     pt(1, 3),
		},
		{
			name:       "inserted line changes rows",
			oldSource:  "a\nb",
			newSource:  "a\nXY\nb",
			startByte:  2,
			oldEndByte: 2,
			newEndByte: 5,
			startPoint: pt(1, 0),
			oldEnd:     pt(1, 0),
			newEnd:     pt(2, 0),
		},
		{
			name:       "edit inside a multibyte character",
			oldSource:  "aé",
			newSource:  "aè",
			startByte:  1,
			oldEndByte: 3,
			newEndByte: 3,
			startPoint: pt(0, 1),
			oldEnd:     pt(0, 3),
			newEnd:     pt(0, 3),
		},
		{
			name:       "repeated bytes would overlap",
			oldSource:  "aaa",
			newSource:  "aa",
			startByte:  2,
			oldEndByte: 3,
			newEndByte: 2,
			startPoint: pt(0, 2),
			oldEnd:     pt(0, 3),
			newEnd:     pt(0, 2),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			oldSource := []byte(tc.oldSource)
			newSource := []byte(tc.newSource)
			edit := spanEdit(oldSource, newSource)

			if edit.StartByte != tc.startByte || edit.OldEndByte != tc.oldEndByte || edit.NewEndByte != tc.newEndByte {
				t.Errorf("bytes: got (%d, %d, %d), want (%d, %d, %d)",
					edit.StartByte, edit.OldEndByte, edit.NewEndByte,
					tc.startByte, tc.oldEndByte, tc.newEndByte)
			}
			if edit.StartPoint != tc.startPoint || edit.OldEndPoint != tc.oldEnd || edit.NewEndPoint != tc.newEnd {
				t.Errorf("points: got (%v, %v, %v), want (%v, %v, %v)",
					edit.StartPoint, edit.OldEndPoint, edit.NewEndPoint,
					tc.startPoint, tc.oldEnd, tc.newEnd)
			}

			var rebuilt []byte
			rebuilt = append(rebuilt, oldSource[:edit.StartByte]...)
			rebuilt = append(rebuilt, newSource[edit.StartByte:edit.NewEndByte]...)
			rebuilt = append(rebuilt, oldSource[edit.OldEndByte:]...)
			if !bytes.Equal(rebuilt, newSource) {
				t.Errorf("reconstruction: got %q, want %q (edit %+v)", rebuilt, newSource, edit)
			}
		})
	}
}

func TestSpanEdits(t *testing.T) {
	// A 3000-line file with one changed line in the middle.
	var bigOld, bigNew strings.Builder
	for i := 0; i < 3000; i++ {
		fmt.Fprintf(&bigOld, "line%04d\n", i)
		if i == 1500 {
			bigNew.WriteString("changed1500\n")
		} else {
			fmt.Fprintf(&bigNew, "line%04d\n", i)
		}
	}
	// 200 lines with every fifth line changed: 40 separate changes,
	// which the 32-hunk cap must merge down to 32.
	var capOld, capNew strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&capOld, "line%03d\n", i)
		if i%5 == 2 {
			fmt.Fprintf(&capNew, "changed%03d\n", i)
		} else {
			fmt.Fprintf(&capNew, "line%03d\n", i)
		}
	}

	tests := []struct {
		name      string
		oldSource string
		newSource string
		want      int
	}{
		{name: "identical", oldSource: "a\nb\nc\n", newSource: "a\nb\nc\n", want: 0},
		{name: "single change", oldSource: "one\ntwo\nthree\n", newSource: "one\nTWO\nthree\n", want: 1},
		{
			name:      "two distant changes",
			oldSource: "a0\nb1\nc2\nd3\ne4\nf5\ng6\nh7\ni8\nj9\n",
			newSource: "a0\nB1\nc2\nd3\ne4\nf5\ng6\nH7\ni8\nj9\n",
			want:      2,
		},
		{
			name:      "three changes",
			oldSource: "a0\nb1\nc2\nd3\ne4\nf5\ng6\nh7\ni8\nj9\nk10\nl11\n",
			newSource: "a0\nB1\nc2\nd3\ne4\nF5\ng6\nh7\ni8\nJ9\nk10\nl11\n",
			want:      3,
		},
		{name: "insertion at the start", oldSource: "b\nc\nd\ne\n", newSource: "a\nb\nc\nd\ne\n", want: 1},
		{name: "insertion at the end", oldSource: "a\nb\nc\nd\n", newSource: "a\nb\nc\nd\ne\n", want: 1},
		{
			name:      "insertion at start and end",
			oldSource: "b\nc\nd\ne\n",
			newSource: "a\nb\nc\nd\nz\n",
			want:      2,
		},
		{
			name:      "deletion of lines",
			oldSource: "a\nb\nc\nd\ne\nf\ng\nh\n",
			newSource: "a\nb\ne\nf\ng\nh\n",
			want:      1,
		},
		{name: "everything changed", oldSource: "a\nb\nc\n", newSource: "x\ny\nz\n", want: 1},
		{
			name:      "CRLF line endings",
			oldSource: "a\r\nb\r\nc\r\nd\r\ne\r\nf\r\n",
			newSource: "a\r\nB\r\nc\r\nd\r\nE\r\nf\r\n",
			want:      2,
		},
		{name: "no trailing newline", oldSource: "one\ntwo\nthree", newSource: "one\nTWO\nthree", want: 1},
		{name: "empty old", oldSource: "", newSource: "a\nb\n", want: 1},
		{name: "empty new", oldSource: "a\nb\n", newSource: "", want: 1},
		{
			name:      "changes separated by one matched line merge",
			oldSource: "a\nb\nc\nd\ne\nf\n",
			newSource: "a\nB\nc\nD\ne\nf\n",
			want:      1,
		},
		{
			name:      "multibyte changes",
			oldSource: "a\u00e9\nb\nc\nd\ne\u00e9\nf\n",
			newSource: "a\u00e8\nb\nc\nd\ne\u00e8\nf\n",
			want:      2,
		},
		{name: "3000 lines one change", oldSource: bigOld.String(), newSource: bigNew.String(), want: 1},
		{name: "exceeds 32 hunk cap", oldSource: capOld.String(), newSource: capNew.String(), want: 32},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			oldSource := []byte(tc.oldSource)
			newSource := []byte(tc.newSource)
			hunks := spanEdits(oldSource, newSource)

			if len(hunks) != tc.want {
				t.Errorf("hunk count: got %d (%+v), want %d", len(hunks), hunks, tc.want)
			}
			if len(hunks) > 32 {
				t.Errorf("hunk count %d exceeds 32", len(hunks))
			}

			var rebuilt []byte
			pos := 0
			for i, h := range hunks {
				if h.start < pos || h.oldEnd < h.start || h.oldEnd > len(oldSource) ||
					h.newStart < 0 || h.newEnd < h.newStart || h.newEnd > len(newSource) {
					t.Errorf("hunk %d out of order or out of bounds: %+v", i, h)
				}
				if i > 0 {
					prev := hunks[i-1]
					if h.start <= prev.oldEnd {
						t.Errorf("hunks %d and %d not separated by an unchanged byte in old: %+v then %+v", i-1, i, prev, h)
					}
					if h.newStart <= prev.newEnd {
						t.Errorf("hunks %d and %d not separated by an unchanged byte in new: %+v then %+v", i-1, i, prev, h)
					}
				}
				if !isRuneStartAt(oldSource, h.start) || !isRuneStartAt(oldSource, h.oldEnd) ||
					!isRuneStartAt(newSource, h.newStart) || !isRuneStartAt(newSource, h.newEnd) {
					t.Errorf("hunk %d cuts a rune: %+v", i, h)
				}
				rebuilt = append(rebuilt, oldSource[pos:h.start]...)
				rebuilt = append(rebuilt, newSource[h.newStart:h.newEnd]...)
				pos = h.oldEnd
			}
			rebuilt = append(rebuilt, oldSource[pos:]...)
			if !bytes.Equal(rebuilt, newSource) {
				t.Errorf("applying hunks does not reproduce new: got %q, want %q (hunks %+v)", rebuilt, newSource, hunks)
			}
		})
	}
}

// TestSpanEditsRandomPairs checks reconstruction on many deterministic
// pseudo-random line pairs drawn from a small pool (so repeated lines
// exercise the diff's choices).
func TestSpanEditsRandomPairs(t *testing.T) {
	rng := rand.New(rand.NewSource(20260729))
	pool := []string{"alpha\n", "beta\n", "\n", "}\n", "gamma\n", "x := 1\n"}
	for iter := 0; iter < 300; iter++ {
		var oldLines []string
		for i, n := 0, rng.Intn(41); i < n; i++ {
			oldLines = append(oldLines, pool[rng.Intn(len(pool))])
		}
		var newLines []string
		for _, ln := range oldLines {
			switch rng.Intn(10) {
			case 0, 1: // delete the line
			case 2, 3: // replace the line
				newLines = append(newLines, fmt.Sprintf("changed%d-%d\n", iter, len(newLines)))
			default:
				newLines = append(newLines, ln)
			}
			if rng.Intn(10) == 4 {
				newLines = append(newLines, pool[rng.Intn(len(pool))])
			}
		}
		if rng.Intn(3) == 0 {
			newLines = append(newLines, pool[rng.Intn(len(pool))])
		}
		oldSource := strings.Join(oldLines, "")
		newSource := strings.Join(newLines, "")
		if rng.Intn(4) == 0 {
			oldSource = strings.TrimSuffix(oldSource, "\n")
		}
		if rng.Intn(4) == 0 {
			newSource = strings.TrimSuffix(newSource, "\n")
		}

		oldB, newB := []byte(oldSource), []byte(newSource)
		hunks := spanEdits(oldB, newB)
		if len(hunks) > 32 {
			t.Fatalf("iter %d: %d hunks exceeds 32\nold %q\nnew %q", iter, len(hunks), oldSource, newSource)
		}
		var rebuilt []byte
		pos := 0
		for i, h := range hunks {
			if h.start < pos || h.oldEnd < h.start || h.oldEnd > len(oldB) ||
				h.newEnd < h.newStart || h.newEnd > len(newB) {
				t.Fatalf("iter %d: hunk %d out of order or bounds %+v\nold %q\nnew %q", iter, i, h, oldSource, newSource)
			}
			if i > 0 {
				prev := hunks[i-1]
				if h.start <= prev.oldEnd || h.newStart <= prev.newEnd {
					t.Fatalf("iter %d: hunks %d/%d not separated %+v then %+v\nold %q\nnew %q", iter, i-1, i, prev, h, oldSource, newSource)
				}
			}
			rebuilt = append(rebuilt, oldB[pos:h.start]...)
			rebuilt = append(rebuilt, newB[h.newStart:h.newEnd]...)
			pos = h.oldEnd
		}
		rebuilt = append(rebuilt, oldB[pos:]...)
		if !bytes.Equal(rebuilt, newB) {
			t.Fatalf("iter %d: applying hunks does not reproduce new\nold %q\nnew %q\ngot %q\nhunks %+v", iter, oldSource, newSource, rebuilt, hunks)
		}
	}
}

// TestSpanEditsCapsReturnSingleHunk covers the two caps that fall back
// to a single hunk: a window over the 2000-line cap (built so the
// first and last lines differ, hence trimming cannot shrink the
// window) and a pair whose line edit distance exceeds 256. Both must
// return the single hunk and still reconstruct new exactly.
func TestSpanEditsCapsReturnSingleHunk(t *testing.T) {
	reconstruct := func(t *testing.T, oldSource, newSource []byte, hunks []hunk) {
		t.Helper()
		var rebuilt []byte
		pos := 0
		for _, h := range hunks {
			rebuilt = append(rebuilt, oldSource[pos:h.start]...)
			rebuilt = append(rebuilt, newSource[h.newStart:h.newEnd]...)
			pos = h.oldEnd
		}
		rebuilt = append(rebuilt, oldSource[pos:]...)
		if !bytes.Equal(rebuilt, newSource) {
			t.Fatalf("applying hunks does not reproduce new (%d hunks %+v)", len(hunks), hunks)
		}
	}

	t.Run("2500-line window differs at first and last line", func(t *testing.T) {
		var oldBuilder, newBuilder strings.Builder
		for i := 0; i < 2500; i++ {
			fmt.Fprintf(&oldBuilder, "line%04d\n", i)
			switch i {
			case 0:
				newBuilder.WriteString("changedfirst\n")
			case 2499:
				newBuilder.WriteString("changedlast\n")
			default:
				fmt.Fprintf(&newBuilder, "line%04d\n", i)
			}
		}
		oldSource := []byte(oldBuilder.String())
		newSource := []byte(newBuilder.String())
		hunks := spanEdits(oldSource, newSource)
		if len(hunks) != 1 {
			t.Fatalf("over-cap window: got %d hunks %+v, want the single hunk", len(hunks), hunks)
		}
		reconstruct(t, oldSource, newSource, hunks)
	})

	t.Run("edit distance over 256", func(t *testing.T) {
		var oldBuilder, newBuilder strings.Builder
		// 600 replaced lines: 600 deletions plus 600 insertions is
		// an edit distance of 1200, over the 256 cap.
		for i := 0; i < 600; i++ {
			fmt.Fprintf(&oldBuilder, "old%03d\n", i)
			fmt.Fprintf(&newBuilder, "new%03d\n", i)
		}
		oldSource := []byte(oldBuilder.String())
		newSource := []byte(newBuilder.String())
		hunks := spanEdits(oldSource, newSource)
		if len(hunks) != 1 {
			t.Fatalf("over-cap edit distance: got %d hunks %+v, want the single hunk", len(hunks), hunks)
		}
		reconstruct(t, oldSource, newSource, hunks)
	})
}
