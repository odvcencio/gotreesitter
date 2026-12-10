package admission_test

import (
	"errors"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

func TestMeasureRecordedFailsOnCallError(t *testing.T) {
	rec := &callRecorder{}
	want := errors.New("parse failed")
	_, err := measureRecorded(rec, func() func() (*gts.Tree, bool) {
		return func() (*gts.Tree, bool) {
			rec.note(want)
			return nil, true
		}
	})
	if !errors.Is(err, want) {
		t.Fatalf("measureRecorded error = %v, want it to wrap %v", err, want)
	}
}

func TestMeasureRecordedPassesCleanCall(t *testing.T) {
	rec := &callRecorder{}
	rec.err = errors.New("stale error from an earlier cell")
	_, err := measureRecorded(rec, func() func() (*gts.Tree, bool) {
		return func() (*gts.Tree, bool) { return nil, false }
	})
	if errors.Is(err, rec.err) && rec.err != nil {
		t.Fatalf("stale error leaked: %v", err)
	}
}
