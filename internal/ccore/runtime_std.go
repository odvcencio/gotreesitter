//go:build !tinygo

package ccore

import "time"

// poolTimer is protected by pool.mu.
var poolTimer *time.Timer

// scheduleFinalizeDrain runs tryDrain asynchronously on standard Go runtimes so
// the single finalizer goroutine never blocks on a store drain.
func scheduleFinalizeDrain(c *storeCore) {
	go c.tryDrain()
}

func armPoolTimerLocked(_ int64) {
	if pool.bytes > 0 && poolTimer == nil {
		poolTimer = time.AfterFunc(poolIdle, func() { trimPool(time.Now().UnixNano()) })
	}
}

func rearmPoolTimerLocked() {
	poolTimer = nil
	if pool.bytes > 0 {
		poolTimer = time.AfterFunc(poolIdle, func() { trimPool(time.Now().UnixNano()) })
	}
}
