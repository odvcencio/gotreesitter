//go:build !grammar_subset || grammar_subset_godot_resource

package grammarruntime

import "sync"

var godotResourceRuntimeOnce sync.Once

// RegisterGodot_resourceSupport registers the runtime support for godot_resource.
func RegisterGodot_resourceSupport() {
	godotResourceRuntimeOnce.Do(func() {
		registerGodotResourceScanner()
		registerGodotResourceLexExact()
		RegisterExternalScanner("godot_resource", GodotResourceExternalScanner{})
	})
}
