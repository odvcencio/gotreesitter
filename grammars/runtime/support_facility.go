//go:build !grammar_subset || grammar_subset_facility

package grammarruntime

import "sync"

var facilityRuntimeOnce sync.Once

// RegisterFacilitySupport registers the runtime support for facility.
func RegisterFacilitySupport() {
	facilityRuntimeOnce.Do(func() {
		registerFacilityLexExact()
	})
}
