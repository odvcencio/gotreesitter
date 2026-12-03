//go:build !grammar_subset || grammar_subset_verilog

package grammarruntime

import "sync"

var verilogRuntimeOnce sync.Once

// RegisterVerilogSupport registers the runtime support for verilog.
func RegisterVerilogSupport() {
	verilogRuntimeOnce.Do(func() {
		registerVerilogLexExact()
	})
}
