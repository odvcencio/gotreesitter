//go:build !grammar_subset || grammar_subset_dockerfile

package grammarruntime

import "sync"

var dockerfileRuntimeOnce sync.Once

// RegisterDockerfileSupport registers the runtime support for dockerfile.
func RegisterDockerfileSupport() {
	dockerfileRuntimeOnce.Do(func() {
		registerDockerfileScanner()
		registerDockerfileLexExact()
		registerDockerfileExternalLexStates()
		RegisterExternalScanner("dockerfile", DockerfileExternalScanner{})
	})
}
