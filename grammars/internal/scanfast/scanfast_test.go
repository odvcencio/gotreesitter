package scanfast

import (
	"math/rand"
	"testing"
)

func refSkipSpaces(src []byte) int {
	for i, b := range src {
		if b != ' ' && b != '\t' && b != '\r' && b != '\f' {
			return i
		}
	}
	return len(src)
}

func refScanLineIndent(src []byte) int {
	for i, b := range src {
		if b != ' ' && b != '\t' {
			return i
		}
	}
	return len(src)
}

func refScanUntilAny2(src []byte, b0, b1 byte) int {
	for i, b := range src {
		if b == b0 || b == b1 {
			return i
		}
	}
	return len(src)
}

func refScanUntilAny3(src []byte, b0, b1, b2 byte) int {
	for i, b := range src {
		if b == b0 || b == b1 || b == b2 {
			return i
		}
	}
	return len(src)
}

func refScanUntilAny4(src []byte, b0, b1, b2, b3 byte) int {
	for i, b := range src {
		if b == b0 || b == b1 || b == b2 || b == b3 {
			return i
		}
	}
	return len(src)
}

func refScanSpacesASCII(src []byte) int {
	for i, b := range src {
		if b != ' ' && b != '\t' && b != '\n' && b != '\r' {
			return i
		}
	}
	return len(src)
}

func refScanNewlines(src []byte) uint64 {
	var n uint64
	for _, b := range src {
		if b == '\n' {
			n++
		}
	}
	return n
}

func refScanIdentASCII(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	b := src[0]
	if !((b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_') {
		return 0
	}
	for i := 1; i < len(src); i++ {
		c := src[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return i
		}
	}
	return len(src)
}

func TestEdgeCases(t *testing.T) {
	if got := SkipSpaces(nil); got != 0 {
		t.Fatalf("SkipSpaces(nil) = %d, want 0", got)
	}
	if got := ScanSpacesASCII(nil); got != 0 {
		t.Fatalf("ScanSpacesASCII(nil) = %d, want 0", got)
	}
	if got := ScanNewlines(nil); got != 0 {
		t.Fatalf("ScanNewlines(nil) = %d, want 0", got)
	}
	if got := ScanLineIndent(nil); got != 0 {
		t.Fatalf("ScanLineIndent(nil) = %d, want 0", got)
	}
	if got := ScanUntilAny2(nil, '\n', 0); got != 0 {
		t.Fatalf("ScanUntilAny2(nil) = %d, want 0", got)
	}
	if got := ScanUntilAny3(nil, '"', '\\', '\n'); got != 0 {
		t.Fatalf("ScanUntilAny3(nil) = %d, want 0", got)
	}
	if got := ScanUntilAny4(nil, '"', '\\', '\n', 0); got != 0 {
		t.Fatalf("ScanUntilAny4(nil) = %d, want 0", got)
	}
	if got := ScanIdentASCII(nil); got != 0 {
		t.Fatalf("ScanIdentASCII(nil) = %d, want 0", got)
	}
	if got := ScanIdentASCII([]byte("0abc")); got != 0 {
		t.Fatalf("ScanIdentASCII(0abc) = %d, want 0", got)
	}
	buf := make([]byte, 80)
	for i := range buf {
		buf[i] = 'a'
	}
	for n := 0; n <= len(buf); n++ {
		s := buf[:n]
		if got := ScanIdentASCII(s); got != n {
			t.Fatalf("ScanIdentASCII(len=%d) = %d", n, got)
		}
		if got := ScanUntilAny4(s, '\n', '\\', '"', 0); got != uint64(n) {
			t.Fatalf("ScanUntilAny4 miss(len=%d) = %d", n, got)
		}
		for pos := 0; pos < n; pos++ {
			for _, delim := range []byte{0, '\n', '"', '\\', 0xff} {
				orig := s[pos]
				s[pos] = delim
				if got, want := ScanUntilAny2(s, delim, '<'), refScanUntilAny2(s, delim, '<'); got != want {
					t.Fatalf("ScanUntilAny2(n=%d,pos=%d,d=%x) = %d, want %d", n, pos, delim, got, want)
				}
				if got, want := ScanUntilAny3(s, delim, '<', '>'), refScanUntilAny3(s, delim, '<', '>'); got != want {
					t.Fatalf("ScanUntilAny3(n=%d,pos=%d,d=%x) = %d, want %d", n, pos, delim, got, want)
				}
				if got, want := int(ScanUntilAny4(s, delim, '<', '>', '&')), refScanUntilAny4(s, delim, '<', '>', '&'); got != want {
					t.Fatalf("ScanUntilAny4(n=%d,pos=%d,d=%x) = %d, want %d", n, pos, delim, got, want)
				}
				if got, want := ScanNewlines(s), refScanNewlines(s); got != want {
					t.Fatalf("ScanNewlines(n=%d,pos=%d,d=%x) = %d, want %d", n, pos, delim, got, want)
				}
				s[pos] = orig
			}
		}
	}
}

func TestRandomizedParity(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	alphabet := []byte{' ', '\t', '\r', '\f', '\n', 0, 'a', 'Z', '0', '_', '-', '"', '\\', '<', '>', '&', 0xc3, 0xa9, 0xff}
	for trial := 0; trial < 2000; trial++ {
		n := rng.Intn(257)
		src := make([]byte, n)
		for i := range src {
			src[i] = alphabet[rng.Intn(len(alphabet))]
		}
		b0 := alphabet[rng.Intn(len(alphabet))]
		b1 := alphabet[rng.Intn(len(alphabet))]
		b2 := alphabet[rng.Intn(len(alphabet))]
		b3 := alphabet[rng.Intn(len(alphabet))]

		if got, want := SkipSpaces(src), refSkipSpaces(src); got != want {
			t.Fatalf("trial %d SkipSpaces = %d, want %d", trial, got, want)
		}
		if got, want := ScanSpacesASCII(src), refScanSpacesASCII(src); got != want {
			t.Fatalf("trial %d ScanSpacesASCII = %d, want %d", trial, got, want)
		}
		if got, want := ScanSpacesAscii(src), PureGoScanSpacesAscii(src); got != want {
			t.Fatalf("trial %d ScanSpacesAscii != PureGo (%d vs %d)", trial, got, want)
		}
		if got, want := ScanNewlines(src), refScanNewlines(src); got != want {
			t.Fatalf("trial %d ScanNewlines = %d, want %d", trial, got, want)
		}
		if got, want := ScanNewlines(src), PureGoScanNewlines(src); got != want {
			t.Fatalf("trial %d ScanNewlines != PureGo (%d vs %d)", trial, got, want)
		}
		if got, want := ScanLineIndent(src), refScanLineIndent(src); got != want {
			t.Fatalf("trial %d ScanLineIndent = %d, want %d", trial, got, want)
		}
		if got, want := ScanUntilAny2(src, b0, b1), refScanUntilAny2(src, b0, b1); got != want {
			t.Fatalf("trial %d ScanUntilAny2 = %d, want %d", trial, got, want)
		}
		if got, want := ScanUntilAny3(src, b0, b1, b2), refScanUntilAny3(src, b0, b1, b2); got != want {
			t.Fatalf("trial %d ScanUntilAny3 = %d, want %d", trial, got, want)
		}
		if got, want := int(ScanUntilAny4(src, b0, b1, b2, b3)), refScanUntilAny4(src, b0, b1, b2, b3); got != want {
			t.Fatalf("trial %d ScanUntilAny4 = %d, want %d", trial, got, want)
		}
		if got, want := ScanUntilAny4(src, b0, b1, b2, b3), PureGoScanUntilAny4(src, b0, b1, b2, b3); got != want {
			t.Fatalf("trial %d ScanUntilAny4 != PureGo (%d vs %d)", trial, got, want)
		}
		if got, want := ScanIdentASCII(src), refScanIdentASCII(src); got != want {
			t.Fatalf("trial %d ScanIdentASCII = %d, want %d", trial, got, want)
		}
		if got, want := ScanIdentAscii(src), PureGoScanIdentAscii(src); got != want {
			t.Fatalf("trial %d ScanIdentAscii != PureGo (%d vs %d)", trial, got, want)
		}
	}
}

var benchSink uint64

func BenchmarkScanUntilAny4(b *testing.B) {
	src := make([]byte, 4096)
	for i := range src {
		src[i] = 'x'
	}
	src[len(src)-1] = '\n'
	b.Run("SIMD", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		var sum uint64
		for i := 0; i < b.N; i++ {
			sum += ScanUntilAny4(src, '"', '\\', '\n', 0)
		}
		benchSink = sum
	})
	b.Run("PureGo", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		var sum uint64
		for i := 0; i < b.N; i++ {
			sum += PureGoScanUntilAny4(src, '"', '\\', '\n', 0)
		}
		benchSink = sum
	})
}

func BenchmarkScanSpacesAscii(b *testing.B) {
	src := make([]byte, 2048)
	for i := range src {
		src[i] = ' '
	}
	src[len(src)-1] = 'x'
	b.Run("SIMD", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		var sum uint64
		for i := 0; i < b.N; i++ {
			sum += ScanSpacesAscii(src)
		}
		benchSink = sum
	})
	b.Run("PureGo", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		var sum uint64
		for i := 0; i < b.N; i++ {
			sum += PureGoScanSpacesAscii(src)
		}
		benchSink = sum
	})
}

func BenchmarkScanIdentAscii(b *testing.B) {
	src := make([]byte, 512)
	for i := range src {
		src[i] = 'a'
	}
	src[len(src)-1] = '('
	b.Run("SIMD", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		var sum uint64
		for i := 0; i < b.N; i++ {
			sum += ScanIdentAscii(src)
		}
		benchSink = sum
	})
	b.Run("PureGo", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		var sum uint64
		for i := 0; i < b.N; i++ {
			sum += PureGoScanIdentAscii(src)
		}
		benchSink = sum
	})
}

func BenchmarkScanNewlines(b *testing.B) {
	src := make([]byte, 8192)
	for i := range src {
		if i%40 == 39 {
			src[i] = '\n'
		} else {
			src[i] = 'x'
		}
	}
	b.Run("SIMD", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		var sum uint64
		for i := 0; i < b.N; i++ {
			sum += ScanNewlines(src)
		}
		benchSink = sum
	})
	b.Run("PureGo", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		var sum uint64
		for i := 0; i < b.N; i++ {
			sum += PureGoScanNewlines(src)
		}
		benchSink = sum
	})
}
