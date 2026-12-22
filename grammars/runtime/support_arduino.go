//go:build !grammar_subset || grammar_subset_arduino

package grammarruntime

import "sync"

var arduinoRuntimeOnce sync.Once

// RegisterArduinoSupport registers the runtime support for arduino.
func RegisterArduinoSupport() {
	arduinoRuntimeOnce.Do(func() {
		registerArduinoScanner()
		registerArduinoExternalLexStates()
		RegisterExternalScanner("arduino", ArduinoExternalScanner{})
	})
}
