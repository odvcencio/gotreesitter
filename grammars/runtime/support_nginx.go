//go:build !grammar_subset || grammar_subset_nginx

package grammarruntime

import "sync"

var nginxRuntimeOnce sync.Once

// RegisterNginxSupport registers the runtime support for nginx.
func RegisterNginxSupport() {
	nginxRuntimeOnce.Do(func() {
		registerNginxScanner()
		RegisterExternalScanner("nginx", NginxExternalScanner{})
	})
}
