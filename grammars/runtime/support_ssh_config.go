//go:build !grammar_subset || grammar_subset_ssh_config

package grammarruntime

import "sync"

var sshConfigRuntimeOnce sync.Once

// RegisterSsh_configSupport registers the runtime support for ssh_config.
func RegisterSsh_configSupport() {
	sshConfigRuntimeOnce.Do(func() {
		registerSshConfigLexExact()
	})
}
