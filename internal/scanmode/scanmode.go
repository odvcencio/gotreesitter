// Package scanmode holds the registry of scanner ports checked against their
// pinned C scanners, and the checkpoint completeness interface.
//
// Every built-in scanner port runs in C-faithful mode unconditionally. The
// reference is the pinned C scanner compiled with signed char for a
// little-endian target (the C oracle of CI is linux/amd64). A port follows it
// on every Go target, so a pure-Go parse gives the same tree on every platform.
// C itself gives other results on other targets where a scanner depends on the
// signedness of char or on native byte order; a port does not copy that. Where
// a port depends on either: hcl uses CHAR_MAX 127 and little-endian state
// fields; teal reads opening_quote as a signed char and keeps its state
// little-endian; racket builds the strcmp buffers of its here-string comparison
// little-endian. An unsigned-char target differs from the reference for an hcl
// heredoc identifier of 128 or more letters and for a teal quote byte at or
// above 0x80; a big-endian target differs for racket's here-string comparison
// and for the hcl and teal state layouts.
//
// A checked port registers its scanner type, the type of the payload its Create
// returns, a configuration snapshot callback, and an optional fast config
// equality callback. Binding snapshots the scanner configuration for cache
// identity and validates the payload type of registered scanners.
package scanmode

import (
	"reflect"
	"sync"
)

// CheckpointStatus lets a scanner payload report when its last serialization
// omitted data. A comparison with C can still inspect the exact wire bytes.
type CheckpointStatus interface{ CheckpointIncomplete() bool }

// Registered describes a scanner type that has been checked against its C scanner.
type Registered struct {
	// Payload is the concrete type of the payload the scanner's Create returns
	// (nil when Create returns nil).
	Payload  reflect.Type
	Snapshot func(scanner any) (private any, key []byte, ok bool)
	// SameConfig compares the configuration represented by Snapshot's key.
	SameConfig func(scanner, snapshot any) bool
}

// Reasons binding fails with. The core's error text for a refused grammar is one of
// these strings.
const (
	ReasonScannerNotRegistered = "ccore: the scanner is not one the core serves: it is neither a registered scanner nor the order adapter around one"
	ReasonScannerNil           = "ccore: the scanner value is nil (a nil interface, a typed nil, or an order adapter without an inner scanner)"
	ReasonPayloadNotRegistered = "ccore: the scanner's payload is not the registered payload type behind order adapter payloads"
)

var (
	mu       sync.RWMutex
	registry = map[reflect.Type]Registered{}
	bound    = map[reflect.Type]bool{}
)

// RegisterScanner records scanner's concrete type as checked against its pinned
// C scanner. payload is a value of the type Create returns: a typed nil pointer
// such as (*State)(nil), or nil when Create returns nil. A built-in port
// registers from its grammar's Register<Name>Support in grammars/runtime. It
// panics when the type is already registered and when a binding has used the
// type (Bind): a registration never changes after a binding has used it.
// Bindings of other types do not stop it, because Register<Name>Support runs from
// the init of the grammar's package, which Go can run after another package
// has parsed during its own init.
func RegisterScanner(scanner any, payload any, snapshot func(any) (any, []byte, bool), sameConfig ...func(any, any) bool) {
	if snapshot == nil {
		panic("scanmode: nil snapshot")
	}
	mu.Lock()
	defer mu.Unlock()
	t := reflect.TypeOf(scanner)
	if t == nil {
		panic("scanmode: nil scanner")
	}
	if _, dup := registry[t]; dup {
		panic("scanmode: RegisterScanner(" + t.String() + ") twice")
	}
	if bound[t] {
		panic("scanmode: RegisterScanner(" + t.String() + ") after a binding used it")
	}
	if len(sameConfig) > 1 {
		panic("scanmode: multiple configuration comparisons")
	}
	var same func(any, any) bool
	if len(sameConfig) == 1 {
		same = sameConfig[0]
	}
	registry[t] = Registered{Payload: reflect.TypeOf(payload), Snapshot: snapshot, SameConfig: same}
}

// Bind returns the registration of scanner's concrete type, as Lookup does, and
// ends registration for that type, registered or not. The core calls it when it
// binds a scanner.
func Bind(scanner any) (Registered, bool) {
	t := reflect.TypeOf(scanner)
	if t == nil {
		return Registered{}, false
	}
	mu.RLock()
	if bound[t] {
		r, ok := registry[t]
		mu.RUnlock()
		return r, ok
	}
	mu.RUnlock()
	mu.Lock()
	defer mu.Unlock()
	bound[t] = true
	r, ok := registry[t]
	return r, ok
}

// Lookup returns the registration of scanner's concrete type.
func Lookup(scanner any) (Registered, bool) {
	t := reflect.TypeOf(scanner)
	if t == nil {
		return Registered{}, false
	}
	mu.RLock()
	defer mu.RUnlock()
	r, ok := registry[t]
	return r, ok
}
