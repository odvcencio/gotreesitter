package scanfast

// SkipSpaces returns the number of leading horizontal whitespace bytes
// (' ', '\t', '\r', '\f'). It stops before '\n' so callers can advance byte
// offset and byte column without tracking row increments.
func SkipSpaces(src []byte) int {
	i := 0
	for i < len(src) {
		b := src[i]
		if b != ' ' && b != '\t' && b != '\r' && b != '\f' {
			return i
		}
		i++
	}
	return len(src)
}

// ScanSpacesASCII returns the number of leading ASCII whitespace bytes
// (' ', '\t', '\n', '\r'), dispatched to SIMD ScanSpacesAscii.
func ScanSpacesASCII(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	return int(ScanSpacesAscii(src))
}

// ScanLineIndent returns the number of leading space (' ') and tab ('\t') bytes
// on the current line.
func ScanLineIndent(src []byte) int {
	i := 0
	for i < len(src) {
		b := src[i]
		if b != ' ' && b != '\t' {
			return i
		}
		i++
	}
	return len(src)
}

// ScanUntilAny2 returns the index of the first byte matching b0 or b1, or
// len(src) if neither byte appears.
func ScanUntilAny2(src []byte, b0, b1 byte) int {
	if len(src) == 0 {
		return 0
	}
	return int(ScanUntilAny4(src, b0, b1, b0, b1))
}

// ScanUntilAny3 returns the index of the first byte matching b0, b1, or b2, or
// len(src) if none appears.
func ScanUntilAny3(src []byte, b0, b1, b2 byte) int {
	if len(src) == 0 {
		return 0
	}
	return int(ScanUntilAny4(src, b0, b1, b2, b0))
}

// ScanIdentASCII returns the length of the leading ASCII identifier matching
// [A-Za-z_][A-Za-z0-9_]*, or 0 if src is empty or does not start with an ASCII
// identifier byte.
func ScanIdentASCII(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	b := src[0]
	if !((b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_') {
		return 0
	}
	return 1 + int(ScanIdentAscii(src[1:]))
}
