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
	stale := errors.New("stale error from an earlier cell")
	rec.err = stale
	_, err := measureRecorded(rec, func() func() (*gts.Tree, bool) {
		return func() (*gts.Tree, bool) { return nil, false }
	})
	if errors.Is(err, stale) {
		t.Fatalf("stale error from an earlier cell leaked into a clean call: %v", err)
	}
	if err != nil {
		t.Fatalf("measureRecorded returned %v for a clean call, want nil", err)
	}
}
