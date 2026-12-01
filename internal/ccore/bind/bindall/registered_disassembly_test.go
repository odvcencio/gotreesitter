//go:build !gotreesitter_no_copyleft

package bindall

func init() { registeredScanners["disassembly"] = true }
