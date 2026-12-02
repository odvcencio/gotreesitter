package engine

import (
	"encoding/gob"
	"io"
)

// PrimeStandaloneGobTypes primes gob wire type IDs for standalone engine usage
// (tests that do not link root gotreesitter). Root's load_language.go init()
// primes the canonical gotreesitter.Language type directly so wire type IDs
// remain byte-for-byte identical to shipped grammar blobs.
func PrimeStandaloneGobTypes() {
	enc := gob.NewEncoder(io.Discard)
	_ = enc.Encode(&LanguageFields{})
	_ = enc.Encode([]largeStateGotoPair{})
}
