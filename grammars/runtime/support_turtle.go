//go:build !grammar_subset || grammar_subset_turtle

package grammarruntime

import "sync"

var turtleRuntimeOnce sync.Once

// RegisterTurtleSupport registers the runtime support for turtle.
func RegisterTurtleSupport() {
	turtleRuntimeOnce.Do(func() {
		registerTurtleLexExact()
	})
}
