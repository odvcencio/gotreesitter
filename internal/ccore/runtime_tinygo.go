//go:build tinygo

package ccore

// scheduleFinalizeDrain runs tryDrain synchronously under TinyGo so builds with
// -scheduler=none compile without goroutine support. tryDrain acquires the store
// lease with TryLock and never blocks.
func scheduleFinalizeDrain(c *storeCore) {
	c.tryDrain()
}

// armPoolTimerLocked trims expired pages inline under TinyGo instead of arming
// a time.AfterFunc timer goroutine, keeping -scheduler=none builds goroutine-free.
func armPoolTimerLocked(now int64) {
	if pool.bytes > 0 {
		trimPoolLocked(now)
	}
}

func rearmPoolTimerLocked() {}
