//go:build cgo

// Package scandiff drives the compiled C external scanner of a grammar with the
// C runtime's own lexer, for the scanner differential test in cgo_harness.
//
// One Call does what ts_parser__lex does around an external scan
// (C/parser.c:536-545): position the lexer (ts_lexer_reset), ts_lexer_start,
// the scanner's deserialize, its scan, ts_lexer_finish and, when the scanner
// found a token, its serialize into the lexer's 1,024-byte buffer. The lexer is
// the vendored runtime's (ts_lexer_init, ts_lexer_set_input, ts_lexer_reset,
// ts_lexer_start, ts_lexer_finish): UTF-8 decoding, the -1 lookahead on a
// decode error, columns, the byte order mark and eof are C's own. Nothing here
// re-implements a lexer.
//
// Like ../corecords, the package reads private runtime headers without touching
// the vendored sources; the runtime object code is the binding's. The scanner
// entry points come from the TSLanguage struct of the loaded grammar, or, to
// measure branch coverage, from a second shared object that holds the same
// scanner source built with --coverage.
//
// A scanner can read out of bounds on a damaged saved state. Every call is
// guarded: a fatal signal inside the scanner returns to the caller as a crash
// record instead of ending the process.
package scandiff

/*
#cgo CFLAGS: -I${SRCDIR}/../coracle/include -I${SRCDIR}/../coracle/src -std=gnu11 -D_POSIX_C_SOURCE=200809L -D_DEFAULT_SOURCE -O1
#cgo linux LDFLAGS: -ldl
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <string.h>
#include <signal.h>
#include <setjmp.h>
#include <dlfcn.h>
#include "lexer.h"
#include "parser.h"
#include "language.h"

typedef void *(*sd_create_fn)(void);
typedef void (*sd_destroy_fn)(void *);
typedef bool (*sd_scan_fn)(void *, TSLexer *, const bool *);
typedef unsigned (*sd_serialize_fn)(void *, char *);
typedef void (*sd_deserialize_fn)(void *, const char *, unsigned);

typedef struct {
  const TSLanguage *lang;
  sd_create_fn create;
  sd_destroy_fn destroy;
  sd_scan_fn scan;
  sd_serialize_fn serialize;
  sd_deserialize_fn deserialize;
  void *dl;
  void *payload;
  char *src;
  uint32_t len;
  Lexer lexer;
  int lexer_live;
  int payload_made;
  uint32_t zero_payload; // bytes to clear right after create() (0: leave the scanner's own create() result)
  int rg_set;
  TSRange rg;
  uint32_t rows; // rows of the table external_scanner.states
  // The scanner gets copies of the mask and the saved state in zero-filled buffers, so a read past their end
  // sees zeros: the same on every run, not whatever follows a Go slice in memory. A mask that is a row of the
  // table is not copied (sd_mask).
  bool mbuf[512];
  char stbuf[TREE_SITTER_SERIALIZATION_BUFFER_SIZE];
  char dbg[TREE_SITTER_SERIALIZATION_BUFFER_SIZE]; // the lexer's serialization buffer, kept across calls as in a parse
} sd_driver;

typedef struct {
  int crash;         // 0 none; else the signal number
  int phase;         // 1 create, 2 deserialize, 3 scan, 4 serialize (where the crash happened)
  int invalid;       // 1: rejected before the scanner ran (state over the serialization contract, or a missing state pointer with a nonzero length)
  int guard_failed;  // 1: the crash guard could not be installed; the scanner did not run
  int found;
  uint32_t sym_index;  // result_symbol: index of the external token
  uint32_t symbol;     // symbol_map[result_symbol]
  uint32_t start, end;
  uint32_t srow, scol, erow, ecol;
  uint32_t look_end;
  int did_get_column;
  uint32_t state_len;  // the length the scanner reported, not clamped
  unsigned char state[TREE_SITTER_SERIALIZATION_BUFFER_SIZE];
} sd_out;

static __thread sigjmp_buf *sd_jmp;
static __thread volatile int sd_phase;

static const int sd_signals[] = {SIGSEGV, SIGBUS, SIGABRT, SIGFPE, SIGILL, SIGTRAP};
#define SD_NSIG ((int)(sizeof sd_signals / sizeof sd_signals[0]))

// Test accessors read the real sd_signals table above (same translation
// unit), so TestScannerSignalTableMatchesDriverSignals compares against
// the table the guard installs, not a mirrored copy in another file.
static int sd_driver_signal_count(void) { return SD_NSIG; }
static int sd_driver_signal_at(int i) {
  if (i < 0 || i >= SD_NSIG) return -1;
  return sd_signals[i];
}

// Guarded calls are serialized across all drivers by the package-wide Go lock
// in Call, so at most one guard exists at a time and this process-wide copy of
// the dispositions it replaced can serve both as what sd_guard_off_count
// restores and as what sd_handler forwards to (see below). sd_active_installed
// lives in static storage so its value survives a siglongjmp back to sd_call.
static struct sigaction sd_saved[SD_NSIG];
static volatile int sd_guard_active;
static volatile int sd_active_installed;

static int sd_sig_index(int sig) {
  for (int i = 0; i < SD_NSIG; i++) if (sd_signals[i] == sig) return i;
  return -1;
}

static void sd_handler(int sig) {
  if (sd_jmp) siglongjmp(*sd_jmp, sig);
  // The signal arrived on a thread that is not inside a guarded call. Do not
  // swallow it, and do not leave the disposition permanently reset to the
  // default: restore the disposition in effect before the guard and deliver
  // the signal to it. A Go mutex cannot make process-wide signal delivery
  // thread-correct in general; isolating guarded calls in a subprocess would
  // be the follow-up if unrelated-thread delivery ever mattered here.
  int i = sd_sig_index(sig);
  struct sigaction act;
  memset(&act, 0, sizeof act);
  if (i >= 0 && sd_guard_active) {
    act = sd_saved[i];
  } else {
    act.sa_handler = SIG_DFL;
    sigemptyset(&act.sa_mask);
  }
  sigaction(sig, &act, NULL);
  sigset_t set;
  sigemptyset(&set);
  sigaddset(&set, sig);
  sigprocmask(SIG_UNBLOCK, &set, NULL);
  raise(sig);
}

static void sd_guard_off_count(int n) {
  for (int i = 0; i < n; i++) sigaction(sd_signals[i], &sd_saved[i], NULL);
  sd_guard_active = 0;
}

// sd_guard_on snapshots every guarded disposition into sd_saved, then installs
// sd_handler. *installed is raised to i+1 before installing signal i, so a
// siglongjmp landing mid-install unwinds exactly the partial guard. Returns 0
// on success; on failure the partial install is unwound and -1 returned.
static int sd_guard_on(volatile int *installed) {
  struct sigaction sa;
  memset(&sa, 0, sizeof sa);
  sa.sa_handler = sd_handler;
  sigemptyset(&sa.sa_mask);
  sa.sa_flags = SA_ONSTACK | SA_NODEFER;
  *installed = 0;
  for (int i = 0; i < SD_NSIG; i++) {
    if (sigaction(sd_signals[i], NULL, &sd_saved[i]) != 0) return -1;
  }
  sd_guard_active = 1;
  for (int i = 0; i < SD_NSIG; i++) {
    *installed = i + 1;
    if (sigaction(sd_signals[i], &sa, NULL) != 0) {
      sd_guard_off_count(i);
      return -1;
    }
  }
  return 0;
}

static const char *sd_read(void *payload, uint32_t byte, TSPoint pos, uint32_t *bytes_read) {
  (void)pos;
  sd_driver *d = (sd_driver *)payload;
  if (byte >= d->len) { *bytes_read = 0; return ""; }
  *bytes_read = d->len - byte;
  return d->src + byte;
}

// sd_row_count is one more than the largest external lex state any parse state uses.
static uint32_t sd_row_count(const TSLanguage *lang) {
  uint32_t max = 0;
  for (uint32_t s = 0; s < lang->state_count; s++) {
    TSLexerMode m = ts_language_lex_mode_for_state(lang, s);
    if (m.external_lex_state > max) max = m.external_lex_state;
  }
  return max + 1;
}

static sd_driver *sd_new(const void *lang) {
  sd_driver *d = calloc(1, sizeof *d);
  d->lang = (const TSLanguage *)lang;
  d->rows = d->lang->external_scanner.states ? sd_row_count(d->lang) : 0;
  d->create = d->lang->external_scanner.create;
  d->destroy = d->lang->external_scanner.destroy;
  d->scan = d->lang->external_scanner.scan;
  d->serialize = d->lang->external_scanner.serialize;
  d->deserialize = d->lang->external_scanner.deserialize;
  return d;
}

// sd_use_so takes the five entry points from a shared object by their exported
// names (tree_sitter_<name>_external_scanner_*). It returns NULL on success.
static const char *sd_use_so(sd_driver *d, const char *path, const char *name) {
  d->dl = dlopen(path, RTLD_NOW | RTLD_LOCAL);
  if (!d->dl) return dlerror();
  char sym[256];
#define SD_LOAD(field, suffix) \
  snprintf(sym, sizeof sym, "tree_sitter_%s_external_scanner_" suffix, name); \
  *(void **)(&d->field) = dlsym(d->dl, sym); \
  if (!d->field) return "missing symbol: " suffix;
  SD_LOAD(create, "create")
  SD_LOAD(destroy, "destroy")
  SD_LOAD(scan, "scan")
  SD_LOAD(serialize, "serialize")
  SD_LOAD(deserialize, "deserialize")
#undef SD_LOAD
  return NULL;
}

static void sd_set_source(sd_driver *d, const char *src, uint32_t len) {
  free(d->src);
  d->src = malloc(len ? len : 1);
  if (len) memcpy(d->src, src, len);
  d->len = len;
}

static void sd_drop_payload(sd_driver *d) {
  d->payload = NULL; // leaked on purpose: after a crash the payload may be damaged
  d->payload_made = 0;
}

static void sd_set_zero_payload(sd_driver *d, uint32_t n) { d->zero_payload = n; }

static void sd_set_range(sd_driver *d, uint32_t sb, uint32_t sr, uint32_t sc, uint32_t eb, uint32_t er, uint32_t ec) {
  d->rg_set = 1;
  d->rg.start_byte = sb; d->rg.start_point.row = sr; d->rg.start_point.column = sc;
  d->rg.end_byte = eb; d->rg.end_point.row = er; d->rg.end_point.column = ec;
}
static void sd_clear_range(sd_driver *d) { d->rg_set = 0; }

// sd_reset_all gives the driver a fresh scanner payload, a fresh lexer and a zeroed serialization buffer.
static void sd_reset_all(sd_driver *d) {
  if (d->payload_made && d->destroy) d->destroy(d->payload);
  d->payload = NULL;
  d->payload_made = 0;
  if (d->lexer_live) { ts_lexer_delete(&d->lexer); d->lexer_live = 0; }
  memset(d->dbg, 0, sizeof d->dbg);
}

// sd_new_parse ends a parse: the payload is destroyed and the lexer dropped, the serialization buffer is kept
// (the core destroys the payload after a parse and keeps its buffer).
static void sd_new_parse(sd_driver *d) {
  if (d->payload_made && d->destroy) d->destroy(d->payload);
  d->payload = NULL;
  d->payload_made = 0;
  if (d->lexer_live) { memcpy(d->dbg, d->lexer.debug_buffer, sizeof d->dbg); ts_lexer_delete(&d->lexer); d->lexer_live = 0; }
}

static void sd_close_payload(sd_driver *d) {
  if (d->payload_made && d->destroy) d->destroy(d->payload);
  d->payload = NULL;
  d->payload_made = 0;
}

// sd_mask returns the mask as the scanner gets it. The runtime passes a pointer to a row of the table
// (C/language.h:213), so a scanner that reads one entry too many reads the next row; Nushell's does. For a mask
// that is a row the scanner gets that row, and for any other mask a copy with zeros behind it. Row 0 is never
// used for a scan.
static const bool *sd_mask(sd_driver *d, const bool *mask) {
  uint32_t n = d->lang->external_token_count;
  for (uint32_t i = 1; i < d->rows; i++) {
    const bool *row = d->lang->external_scanner.states + (size_t)i * n;
    if (memcmp(row, mask, n * sizeof *mask) == 0) return row;
  }
  memset(d->mbuf, 0, sizeof d->mbuf);
  memcpy(d->mbuf, mask, n < sizeof d->mbuf ? n : sizeof d->mbuf);
  return d->mbuf;
}

// sd_call is one external lex step. mask has external_token_count entries.
static void sd_call(sd_driver *d, uint32_t off, uint32_t row, uint32_t col,
                    const bool *mask, const char *state, uint32_t state_len, sd_out *out) {
  memset(out, 0, sizeof *out);
  // Admission at the native boundary, independent of the Go caller
  // (C/parser.h:14 defines TREE_SITTER_SERIALIZATION_BUFFER_SIZE; C/parser.c:409
  // asserts lengths against it and the deserialize branch at C/parser.c:433-438
  // passes the stored data and length straight through): never copy, never
  // invoke the scanner, and never truncate and continue when the advertised
  // state length is outside the contract or the pointer is missing.
  if (state_len > TREE_SITTER_SERIALIZATION_BUFFER_SIZE || (state_len > 0 && state == NULL)) {
    out->invalid = 1;
    return;
  }
  if (d->lexer_live) {
    memcpy(d->dbg, d->lexer.debug_buffer, sizeof d->dbg);
    ts_lexer_delete(&d->lexer);
  }
  ts_lexer_init(&d->lexer);
  memcpy(d->lexer.debug_buffer, d->dbg, sizeof d->dbg);
  d->lexer_live = 1;
  TSInput in = {.payload = d, .read = sd_read, .encoding = TSInputEncodingUTF8, .decode = NULL};
  ts_lexer_set_input(&d->lexer, in);
  if (d->rg_set) ts_lexer_set_included_ranges(&d->lexer, &d->rg, 1);
  Length pos = {off, {row, col}};
  ts_lexer_reset(&d->lexer, pos);

  const bool *valid = sd_mask(d, mask);
  memset(d->stbuf, 0, sizeof d->stbuf);
  if (state_len > 0) memcpy(d->stbuf, state, state_len);
  // The jump target is made valid (sigsetjmp) before the handler is exposed,
  // so a signal can never longjmp into an uninitialized buffer.
  sigjmp_buf env;
  sd_jmp = &env;
  int sig = sigsetjmp(env, 1);
  if (sig != 0) {
    sd_guard_off_count(sd_active_installed);
    sd_jmp = NULL;
    out->crash = sig;
    out->phase = sd_phase;
    sd_drop_payload(d);
    return;
  }
  if (sd_guard_on(&sd_active_installed) != 0) {
    sd_jmp = NULL;
    out->guard_failed = 1;
    return;
  }
  sd_phase = 1;
  if (!d->payload_made) {
    d->payload = d->create();
    if (d->payload && d->zero_payload) memset(d->payload, 0, d->zero_payload);
    d->payload_made = 1;
  }
  ts_lexer_start(&d->lexer);
  sd_phase = 2;
  // C passes data=NULL, length=0 when there is no previous external token.
  d->deserialize(d->payload, state_len ? d->stbuf : NULL, state_len);
  sd_phase = 3;
  bool found = d->scan(d->payload, &d->lexer.data, valid);
  out->did_get_column = d->lexer.did_get_column;
  uint32_t look = 0;
  ts_lexer_finish(&d->lexer, &look);
  out->look_end = look;
  out->found = found;
  if (found) {
    out->sym_index = d->lexer.data.result_symbol;
    out->symbol = d->lang->external_scanner.symbol_map[d->lexer.data.result_symbol];
    out->start = d->lexer.token_start_position.bytes;
    out->srow = d->lexer.token_start_position.extent.row;
    out->scol = d->lexer.token_start_position.extent.column;
    out->end = d->lexer.token_end_position.bytes;
    out->erow = d->lexer.token_end_position.extent.row;
    out->ecol = d->lexer.token_end_position.extent.column;
    sd_phase = 4;
    unsigned n = d->serialize(d->payload, d->lexer.debug_buffer);
    out->state_len = n;
    memcpy(out->state, d->lexer.debug_buffer, n > TREE_SITTER_SERIALIZATION_BUFFER_SIZE ? TREE_SITTER_SERIALIZATION_BUFFER_SIZE : n);
  }
  sd_guard_off_count(SD_NSIG);
  sd_jmp = NULL;
}

static uint32_t sd_external_count(sd_driver *d) { return d->lang->external_token_count; }
static const bool *sd_states(sd_driver *d) { return d->lang->external_scanner.states; }
static const char *sd_lang_name(sd_driver *d) { return d->lang->name; }
static int sd_has_scanner(sd_driver *d) { return d->create && d->scan && d->serialize && d->deserialize && d->lang->external_scanner.states; }

static void sd_free(sd_driver *d) {
  sd_close_payload(d);
  if (d->lexer_live) ts_lexer_delete(&d->lexer);
  free(d->src);
  if (d->dl) dlclose(d->dl);
  free(d);
}

// Coverage helpers (libgcov in the coverage shared object).
static int sd_gcov_flush(sd_driver *d) {
  if (!d->dl) return 1;
  void (*hook)(void) = (void (*)(void))dlsym(d->dl, "sd_gcov_hook");
  if (!hook) return 2;
  hook();
  return 0;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

// MaxStateLen is the single exported bound on a saved scanner state, derived
// from the C contract rather than restated: C/parser.h:14 defines
// TREE_SITTER_SERIALIZATION_BUFFER_SIZE.
const MaxStateLen = C.TREE_SITTER_SERIALIZATION_BUFFER_SIZE

// ValidateStateLen reports whether a saved scanner state of length n may be
// admitted to a call. C/parser.h:14 defines
// TREE_SITTER_SERIALIZATION_BUFFER_SIZE (1,024), C/parser.c:409 asserts that a
// serialized length does not exceed it, and the native deserialize branch at
// C/parser.c:433-438 passes the stored data and length straight to the
// scanner, so admitting a longer state would advertise more bytes than the
// serialization buffer holds. Intentionally damaged states up to the bound
// are admitted unchanged.
func ValidateStateLen(n int) error {
	if n < 0 {
		return fmt.Errorf("scanner state length %d is negative", n)
	}
	if n > MaxStateLen {
		return fmt.Errorf("scanner state length %d exceeds the %d-byte serialization contract (C/parser.h:14)", n, MaxStateLen)
	}
	return nil
}

// Record is what one scan call returns, from either side.
type Record struct {
	Crash      int // fatal signal inside the scanner (C side only), 0 when none
	CrashPhase int
	// InvalidInput is non-empty when the call was rejected before the scanner
	// ran (an over-contract state length, or a failed crash-guard install).
	// Crash stays 0: invalid input is not a scanner crash.
	InvalidInput string
	GuardFailed  bool // the crash guard could not be installed; the scanner did not run
	Found        bool
	SymIndex     uint32 // external token index the scanner set (C side only)
	Symbol       uint32 // symbol of the language (symbol_map applied on the C side)
	Start, End   uint32 // token bytes
	StartRow     uint32
	StartCol     uint32
	EndRow       uint32
	EndCol       uint32
	LookEnd      uint32 // farthest byte the lexer reached plus one (ts_lexer_finish)
	DidGetCol    bool
	State        []byte // serialized state, valid when Found
	StateLen     int64  // the length the scanner reported, signed and unconverted; below 0 or above 1,024 is an overflow
}

// Driver drives the C scanner of one language.
type Driver struct {
	d *C.sd_driver
}

// sdCallMu serializes the guarded C call across every Driver instance: the
// crash guard's sigaction state is process-wide while its jump target is
// thread-local, so two drivers entering at once would save and restore each
// other's handlers (the first to finish could leave the second unprotected,
// and the second's restore could leave the guard handler installed). Call
// holds this lock from before sd_call installs the guard until sd_call
// returns, on the normal and the recovered-crash paths alike. This serializes
// drivers against each other; it does not by itself make signal delivery to
// unrelated threads safe (see sd_handler in the C preamble).
var sdCallMu sync.Mutex

// CrashPhaseName names a crash phase.
func CrashPhaseName(p int) string {
	switch p {
	case 1:
		return "create"
	case 2:
		return "deserialize"
	case 3:
		return "scan"
	case 4:
		return "serialize"
	}
	return "?"
}

// New returns a driver for a loaded TSLanguage (the raw pointer of
// sitter.Language.Inner). When coverSO is not empty, the scanner entry points
// are taken from that shared object (built from the same scanner source with
// --coverage) under the exported name tree_sitter_<name>_external_scanner_*.
func New(lang unsafe.Pointer, coverSO, coverName string) (*Driver, error) {
	d := C.sd_new(lang)
	if C.sd_has_scanner(d) == 0 && coverSO == "" {
		C.sd_free(d)
		return nil, errors.New("the language has no external scanner")
	}
	if coverSO != "" {
		cs, cn := C.CString(coverSO), C.CString(coverName)
		defer C.free(unsafe.Pointer(cs))
		defer C.free(unsafe.Pointer(cn))
		if msg := C.sd_use_so(d, cs, cn); msg != nil {
			err := fmt.Errorf("coverage object %s: %s", coverSO, C.GoString(msg))
			C.sd_free(d)
			return nil, err
		}
	}
	return &Driver{d: d}, nil
}

// UninitializedCreate lists the pinned C scanners whose create() allocates the payload with ts_malloc and
// leaves it uninitialized. The first bytes they read are then whatever the heap held, so the same call gives
// different results from run to run and no port can match it. For a listed scanner the driver clears Bytes
// bytes right after create(), the state a fresh zeroed allocation has. The list is explicit: a scanner is
// never zeroed unless it is named here with the C line that shows the uninitialized allocation. A scanner
// whose create() initializes its payload must not be listed.
var UninitializedCreate = map[string]struct {
	Bytes int
	Cite  string
}{}

// ZeroPayloadAfterCreate clears the payload right after create() when the grammar name is in
// UninitializedCreate. It reports the bytes cleared and the citation; ok is false for any other grammar.
func (x *Driver) ZeroPayloadAfterCreate(name string) (bytes int, cite string, ok bool) {
	e, listed := UninitializedCreate[name]
	if !listed {
		return 0, "", false
	}
	C.sd_set_zero_payload(x.d, C.uint32_t(e.Bytes))
	return e.Bytes, e.Cite, true
}

// LangName is the name the grammar reports (ABI 15), used for the exported symbols.
func (x *Driver) LangName() string {
	p := C.sd_lang_name(x.d)
	if p == nil {
		return ""
	}
	return C.GoString(p)
}

// RowCount is the number of external lex states of the loaded language (rows of C's table, row 0 included).
func (x *Driver) RowCount() int { return int(x.d.rows) }

// ExternalCount is the number of external tokens.
func (x *Driver) ExternalCount() int { return int(C.sd_external_count(x.d)) }

// StateRow returns row i of C's external-lex-state table.
func (x *Driver) StateRow(i int) []bool {
	n := x.ExternalCount()
	base := unsafe.Pointer(C.sd_states(x.d))
	out := make([]bool, n)
	for j := 0; j < n; j++ {
		out[j] = *(*bool)(unsafe.Add(base, i*n+j))
	}
	return out
}

// SetSource gives the lexer's input (copied into C memory).
func (x *Driver) SetSource(src []byte) {
	if len(src) == 0 {
		C.sd_set_source(x.d, nil, 0)
		return
	}
	C.sd_set_source(x.d, (*C.char)(unsafe.Pointer(&src[0])), C.uint32_t(len(src)))
}

// Call runs the external lex step at byte offset off (row and column of that
// offset), with the valid-symbol mask and the saved state. An over-contract
// state length is rejected here, before any conversion to C.uint32_t and
// before the scanner is invoked, and comes back as Record.InvalidInput with
// Crash 0; sd_call enforces the same bound again at the native boundary.
func (x *Driver) Call(off int, row, col uint32, mask []bool, state []byte) Record {
	if err := ValidateStateLen(len(state)); err != nil {
		return Record{InvalidInput: err.Error()}
	}
	var out C.sd_out
	var mp *C.bool
	if len(mask) > 0 {
		mp = (*C.bool)(unsafe.Pointer(&mask[0]))
	}
	var sp *C.char
	if len(state) > 0 {
		sp = (*C.char)(unsafe.Pointer(&state[0]))
	}
	sdCallMu.Lock()
	C.sd_call(x.d, C.uint32_t(off), C.uint32_t(row), C.uint32_t(col), mp, sp, C.uint32_t(len(state)), &out)
	sdCallMu.Unlock()
	r := Record{
		Crash:       int(out.crash),
		CrashPhase:  int(out.phase),
		GuardFailed: out.guard_failed != 0,
		Found:       out.found != 0,
		SymIndex:    uint32(out.sym_index),
		Symbol:      uint32(out.symbol),
		Start:       uint32(out.start),
		End:         uint32(out.end),
		StartRow:    uint32(out.srow),
		StartCol:    uint32(out.scol),
		EndRow:      uint32(out.erow),
		EndCol:      uint32(out.ecol),
		LookEnd:     uint32(out.look_end),
		DidGetCol:   out.did_get_column != 0,
		StateLen:    int64(out.state_len),
	}
	if out.invalid != 0 {
		r.InvalidInput = fmt.Sprintf("scanner state length %d exceeds the %d-byte serialization contract (C/parser.h:14)", len(state), MaxStateLen)
	}
	if r.GuardFailed {
		r.InvalidInput = "crash guard installation failed; the scanner did not run"
	}
	if r.Found {
		n := uint32(out.state_len)
		if n > uint32(MaxStateLen) {
			n = uint32(MaxStateLen)
		}
		r.State = C.GoBytes(unsafe.Pointer(&out.state[0]), C.int(n))
	}
	return r
}

// Reset gives the driver a fresh payload, a fresh lexer and a zeroed serialization buffer.
func (x *Driver) Reset() { C.sd_reset_all(x.d) }

// NewParse ends a parse: fresh payload and lexer, the serialization buffer kept.
func (x *Driver) NewParse() { C.sd_new_parse(x.d) }

// SetRange gives the next calls one included range (bytes and points); ClearRange removes it.
func (x *Driver) SetRange(startByte, startRow, startCol, endByte, endRow, endCol uint32) {
	C.sd_set_range(x.d, C.uint32_t(startByte), C.uint32_t(startRow), C.uint32_t(startCol), C.uint32_t(endByte), C.uint32_t(endRow), C.uint32_t(endCol))
}

// ClearRange returns to the default range (the whole input).
func (x *Driver) ClearRange() { C.sd_clear_range(x.d) }

// GcovFlush writes the coverage counters of the coverage object to its .gcda
// files and resets them (0 on success).
func (x *Driver) GcovFlush() int { return int(C.sd_gcov_flush(x.d)) }

// Close destroys the scanner payload and frees the driver.
func (x *Driver) Close() {
	if x.d != nil {
		C.sd_free(x.d)
		x.d = nil
	}
}

// driverSignalCountForTest and driverSignalAtForTest expose the real C
// sd_signals table (sd_driver_signal_count/sd_driver_signal_at) to the
// driver tests in this package.
func driverSignalCountForTest() int { return int(C.sd_driver_signal_count()) }

func driverSignalAtForTest(i int) int { return int(C.sd_driver_signal_at(C.int(i))) }
