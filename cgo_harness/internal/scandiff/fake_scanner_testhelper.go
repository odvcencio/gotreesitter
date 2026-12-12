//go:build cgo

package scandiff

// Test-only support helpers: a fake C language whose external scanner counts
// every entry point, can crash on demand, and can wait for a second scanner
// to enter beside it. The driver tests in driver_test.go use it in place of a
// loaded grammar. cgo cannot appear in _test.go files, so the C side lives
// here in an ordinary file of this harness-internal package; nothing in the
// driver's production paths calls these functions.

/*
#cgo CFLAGS: -I${SRCDIR}/../coracle/include -I${SRCDIR}/../coracle/src -std=gnu11 -D_POSIX_C_SOURCE=200809L -D_DEFAULT_SOURCE -O1
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <string.h>
#include <signal.h>
#include <time.h>
#include "lexer.h"
#include "parser.h"
#include "language.h"

static volatile int sd_test_create_calls;
static volatile int sd_test_deser_calls;
static volatile int sd_test_scan_calls;
static volatile int sd_test_ser_calls;
static volatile unsigned sd_test_last_deser_len;
static volatile int sd_test_last_deser_null;
static volatile int sd_test_active;
static volatile int sd_test_max_active;
static volatile int sd_test_handler_seen;
static volatile int sd_test_mode; // 0 normal, 1 crash in scan, 2 crash in deserialize, 3 wait for a partner
static volatile int sd_test_wait_ms;

static void sd_test_dummy_handler(int sig) { (void)sig; }

static void *sd_test_create(void) {
  __sync_fetch_and_add(&sd_test_create_calls, 1);
  return calloc(1, 16);
}

static void sd_test_destroy(void *p) { free(p); }

static void sd_test_deserialize(void *p, const char *data, unsigned len) {
  (void)p;
  __sync_fetch_and_add(&sd_test_deser_calls, 1);
  sd_test_last_deser_len = len;
  sd_test_last_deser_null = (data == NULL);
  if (sd_test_mode == 2) raise(SIGSEGV);
  if (len > 0 && data) { volatile char sink = data[0]; (void)sink; }
}

static unsigned sd_test_serialize(void *p, char *buf) {
  (void)p;
  __sync_fetch_and_add(&sd_test_ser_calls, 1);
  buf[0] = 7;
  buf[1] = 9;
  return 2;
}

static int sd_test_segv_guarded(void) {
  struct sigaction cur;
  memset(&cur, 0, sizeof cur);
  if (sigaction(SIGSEGV, NULL, &cur) != 0) return 0;
  return cur.sa_handler != SIG_DFL && cur.sa_handler != SIG_IGN &&
         cur.sa_handler != sd_test_dummy_handler;
}

static bool sd_test_scan(void *p, TSLexer *lexer, const bool *valid) {
  (void)p;
  (void)valid;
  __sync_fetch_and_add(&sd_test_scan_calls, 1);
  int a = __sync_fetch_and_add(&sd_test_active, 1) + 1;
  int m;
  do {
    m = sd_test_max_active;
    if (a <= m) break;
  } while (!__sync_bool_compare_and_swap(&sd_test_max_active, m, a));
  if (sd_test_segv_guarded()) __sync_fetch_and_add(&sd_test_handler_seen, 1);
  if (sd_test_mode == 1) raise(SIGSEGV);
  if (sd_test_mode == 3) {
    for (int i = 0; i < sd_test_wait_ms && sd_test_active < 2; i++) {
      struct timespec ts = {0, 1000000};
      nanosleep(&ts, NULL);
    }
  }
  __sync_fetch_and_sub(&sd_test_active, 1);
  lexer->result_symbol = 0;
  return true;
}

static const bool sd_test_states[1] = {true};
static const TSSymbol sd_test_symbol_map[1] = {0};
static TSLanguage sd_test_lang;
static int sd_test_lang_ready;

static const TSLanguage *sd_test_language(void) {
  if (!sd_test_lang_ready) {
    memset(&sd_test_lang, 0, sizeof sd_test_lang);
    sd_test_lang.external_token_count = 1;
    sd_test_lang.state_count = 1;
    sd_test_lang.external_scanner.states = sd_test_states;
    sd_test_lang.external_scanner.symbol_map = sd_test_symbol_map;
    sd_test_lang.external_scanner.create = sd_test_create;
    sd_test_lang.external_scanner.destroy = sd_test_destroy;
    sd_test_lang.external_scanner.scan = sd_test_scan;
    sd_test_lang.external_scanner.serialize = sd_test_serialize;
    sd_test_lang.external_scanner.deserialize = sd_test_deserialize;
    sd_test_lang.name = "scandiff-test-fake";
    sd_test_lang_ready = 1;
  }
  return &sd_test_lang;
}

static void sd_test_reset_counters(void) {
  sd_test_create_calls = 0;
  sd_test_deser_calls = 0;
  sd_test_scan_calls = 0;
  sd_test_ser_calls = 0;
  sd_test_last_deser_len = 0;
  sd_test_last_deser_null = 0;
  sd_test_active = 0;
  sd_test_max_active = 0;
  sd_test_handler_seen = 0;
}

static void sd_test_set_mode(int mode, int wait_ms) {
  sd_test_mode = mode;
  sd_test_wait_ms = wait_ms;
}

static void sd_test_install_dummy(int sig) {
  struct sigaction sa;
  memset(&sa, 0, sizeof sa);
  sa.sa_handler = sd_test_dummy_handler;
  sigemptyset(&sa.sa_mask);
  sigaction(sig, &sa, NULL);
}

static unsigned long long sd_test_handler_addr(int sig) {
  struct sigaction cur;
  memset(&cur, 0, sizeof cur);
  if (sigaction(sig, NULL, &cur) != 0) return ~(unsigned long long)0;
  return (unsigned long long)(uintptr_t)(void *)cur.sa_handler;
}

static unsigned long long sd_test_dummy_addr(void) {
  return (unsigned long long)(uintptr_t)(void *)sd_test_dummy_handler;
}

static int sd_test_get_create(void) { return sd_test_create_calls; }
static int sd_test_get_deser(void) { return sd_test_deser_calls; }
static int sd_test_get_scan(void) { return sd_test_scan_calls; }
static int sd_test_get_ser(void) { return sd_test_ser_calls; }
static int sd_test_get_max_active(void) { return sd_test_max_active; }
static int sd_test_get_handler_seen(void) { return sd_test_handler_seen; }
static int sd_test_get_deser_len(void) { return (int)sd_test_last_deser_len; }
static int sd_test_get_deser_null(void) { return sd_test_last_deser_null; }

// The driver's guarded-signal table (driver.go: sd_signals: SIGSEGV,
// SIGBUS, SIGABRT, SIGFPE, SIGILL, SIGTRAP), mirrored here with the same C
// macros: sd_signals itself is static to driver.go's translation unit, so
// it cannot be referenced from this file. The test that the Go signal
// table names the same signals on this platform compares against this.
static const int sd_test_signals[] = {SIGSEGV, SIGBUS, SIGABRT, SIGFPE, SIGILL, SIGTRAP};
static int sd_test_signal_count(void) { return (int)(sizeof sd_test_signals / sizeof sd_test_signals[0]); }
static int sd_test_signal(int i) {
  if (i < 0 || i >= sd_test_signal_count()) return -1;
  return sd_test_signals[i];
}
*/
import "C"

import "unsafe"

// fakeLanguageForTest is the fake TSLanguage backing the driver tests.
func fakeLanguageForTest() unsafe.Pointer {
	return unsafe.Pointer(C.sd_test_language())
}

func fakeResetCountersForTest() { C.sd_test_reset_counters() }

// fakeSetModeForTest selects the fake scanner's behaviour: 0 normal,
// 1 crash in scan, 2 crash in deserialize, 3 linger in scan waiting for a
// partner (waitMS bounds the linger).
func fakeSetModeForTest(mode, waitMS int) { C.sd_test_set_mode(C.int(mode), C.int(waitMS)) }

type fakeCountsForTest struct {
	Create      int
	Deser       int
	Scan        int
	Serialize   int
	MaxActive   int
	HandlerSeen int
	DeserLen    int
	DeserNull   int
}

func fakeGetCountsForTest() fakeCountsForTest {
	return fakeCountsForTest{
		Create:      int(C.sd_test_get_create()),
		Deser:       int(C.sd_test_get_deser()),
		Scan:        int(C.sd_test_get_scan()),
		Serialize:   int(C.sd_test_get_ser()),
		MaxActive:   int(C.sd_test_get_max_active()),
		HandlerSeen: int(C.sd_test_get_handler_seen()),
		DeserLen:    int(C.sd_test_get_deser_len()),
		DeserNull:   int(C.sd_test_get_deser_null()),
	}
}

func fakeInstallDummyForTest(sig int) { C.sd_test_install_dummy(C.int(sig)) }

func fakeHandlerAddrForTest(sig int) uintptr { return uintptr(C.sd_test_handler_addr(C.int(sig))) }

func fakeDummyAddrForTest() uintptr { return uintptr(C.sd_test_dummy_addr()) }

func fakeSignalCountForTest() int { return int(C.sd_test_signal_count()) }

func fakeSignalForTest(i int) int { return int(C.sd_test_signal(C.int(i))) }
