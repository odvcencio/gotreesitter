//go:build !grammar_subset || grammar_subset_devicetree

package grammarruntime

import "sync"

var devicetreeRuntimeOnce sync.Once

// RegisterDevicetreeSupport registers the runtime support for devicetree.
func RegisterDevicetreeSupport() {
	devicetreeRuntimeOnce.Do(func() {
		registerDevicetreeLexExact()
	})
}
