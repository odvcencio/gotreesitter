package main

import (
	"os/exec"
	"testing"
	"time"
)

func TestCombinedOutputWithTimeoutChildHoldsPipe_Scenario(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	old := commandWaitDelay
	commandWaitDelay = 500 * time.Millisecond
	defer func() { commandWaitDelay = old }()

	start := time.Now()
	_, err := combinedOutputWithTimeout(200*time.Millisecond, "sh", "-c", "sleep 60 & echo started; sleep 60")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("combinedOutputWithTimeout succeeded, want a timeout error")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("combinedOutputWithTimeout returned after %s, want within a few seconds", elapsed)
	}
}
