package pythonruntime

// This state and encoding serve Python-derived external scanners. Keep this
// file separate from Python registration so a subset does not publish Python
// metadata when it only includes a derivative grammar.
type Delimiter byte

const (
	DelimiterSingleQuote Delimiter = 1 << 0
	DelimiterDoubleQuote Delimiter = 1 << 1
	DelimiterBackQuote   Delimiter = 1 << 2
	DelimiterRaw         Delimiter = 1 << 3
	DelimiterFormat      Delimiter = 1 << 4
	DelimiterTriple      Delimiter = 1 << 5
	DelimiterBytes       Delimiter = 1 << 6
)

func (d Delimiter) IsFormat() bool { return d&DelimiterFormat != 0 }
func (d Delimiter) IsRaw() bool    { return d&DelimiterRaw != 0 }
func (d Delimiter) IsTriple() bool { return d&DelimiterTriple != 0 }
func (d Delimiter) IsBytes() bool  { return d&DelimiterBytes != 0 }

func (d Delimiter) EndChar() rune {
	switch {
	case d&DelimiterSingleQuote != 0:
		return '\''
	case d&DelimiterDoubleQuote != 0:
		return '"'
	case d&DelimiterBackQuote != 0:
		return '`'
	default:
		return 0
	}
}

type State struct {
	Indents                  []uint16
	Delimiters               []Delimiter
	InsideInterpolatedString bool
	serializationIncomplete  bool
}

// CheckpointIncomplete reports whether the last serialization omitted state or
// exceeded its output buffer or the pinned C serialization limit.
func (s *State) CheckpointIncomplete() bool {
	return s != nil && s.serializationIncomplete
}

// Python scanner state bytes are the bytes of the pinned C scanners
// (tree-sitter-python scanner.c:364-415, and the same layout in tree-sitter-mojo):
//
//	byte 0        inside_interpolated_string, as the scanner stored it
//	byte 1        delimiter count n (at most 255)
//	bytes 2..n+1  the delimiters, one byte each
//	then          the indent stack without the root sentinel, one little-endian
//	              16-bit word per entry; no count is written, the reader takes
//	              words until the bytes end
//
// The flag is state of its own, not derived from the delimiter stack: C sets
// it from the delimiter that a STRING_START pushes and clears it at the end of
// any string (scanner.c:180, :198, :353), so a plain string nested in an
// f-string interpolation leaves it false while an f-string delimiter is still
// on the stack. C's serialize stops adding indent words once the size reaches
// TREE_SITTER_SERIALIZATION_BUFFER_SIZE (scanner.c:383), which may leave the
// size at 1025.
const (
	serializationBufferSize = 1024
	maxDelimiterCount       = int(^uint8(0))
)

// SerializeState saves s in the layout of the scanners that write two-byte
// indents (python and mojo).
func SerializeState(s *State, buf []byte) int {
	return serializeState(s, buf, 2)
}

// DeserializeState is the reader of SerializeState.
func DeserializeState(s *State, buf []byte) {
	deserializeState(s, buf, 2)
}

// SerializeStateByteIndents writes the layout of SerializeState, with one byte
// per indent (the low byte), as tree-sitter-starlark (scanner.c:363-387) and
// tree-sitter-bitbake (scanner.c:515-539) do.
func SerializeStateByteIndents(s *State, buf []byte) int {
	return serializeState(s, buf, 1)
}

// DeserializeStateByteIndents is the reader of SerializeStateByteIndents
// (tree-sitter-starlark scanner.c:389-413, tree-sitter-bitbake scanner.c:541-565).
func DeserializeStateByteIndents(s *State, buf []byte) {
	deserializeState(s, buf, 1)
}

// serializeState writes the C layout and returns the size C's serialize returns
// (python scanner.c:364-390): the header, then indent words while the size is
// below the 1,024-byte serialization buffer size, which can end at 1,025 when an odd
// number of delimiters precedes two-byte indents. Bytes are written only inside buf.
// Checkpoint status records state the wire format cannot retain without changing
// these pinned-C bytes or returned size: delimiter truncation (scanner.c:369-370),
// omitted indents at the buffer limit (scanner.c:383), an undersized Go buffer, or
// a lost high byte in one-byte indent formats (starlark scanner.c:363-387, bitbake
// scanner.c:515-539). The root indent sentinel remains deliberately omitted.
func serializeState(s *State, buf []byte, indentWidth int) int {
	if s == nil {
		return 0
	}
	s.serializationIncomplete = false
	delimiterCount := len(s.Delimiters)
	if delimiterCount > maxDelimiterCount {
		s.serializationIncomplete = true
		delimiterCount = maxDelimiterCount
	}
	put := func(at int, b byte) {
		if at < len(buf) {
			buf[at] = b
		}
	}
	size := 0
	flag := byte(0)
	if s.InsideInterpolatedString {
		flag = 1
	}
	put(size, flag)
	size++
	put(size, byte(delimiterCount))
	size++
	for _, delimiter := range s.Delimiters[:delimiterCount] {
		put(size, byte(delimiter))
		size++
	}
	// Indents[0] is the scanner's root sentinel and is not serialized.
	i := 1
	for ; i < len(s.Indents) && size < serializationBufferSize; i++ {
		v := s.Indents[i]
		if indentWidth == 1 && v>>8 != 0 {
			s.serializationIncomplete = true
		}
		put(size, byte(v))
		size++
		if indentWidth == 2 {
			put(size, byte(v>>8))
			size++
		}
	}
	if i < len(s.Indents) || size > len(buf) || size > serializationBufferSize {
		s.serializationIncomplete = true
	}
	return size
}

func deserializeState(s *State, buf []byte, indentWidth int) {
	if s == nil {
		return
	}
	s.Delimiters = s.Delimiters[:0]
	s.Indents = append(s.Indents[:0], 0)
	// An empty snapshot clears the stacks but keeps the string flag, as C does
	// (python scanner.c:395-402, mojo :420-427, starlark :392-399).
	if len(buf) == 0 {
		return
	}
	s.InsideInterpolatedString = buf[0] != 0
	size := 1
	if len(buf) < 2 {
		return
	}
	delimiterCount := int(buf[1])
	size = 2
	// C copies delimiterCount bytes whatever the length; a shorter buffer
	// cannot be read past its end here, so only the bytes that exist are used.
	if delimiterCount > len(buf)-size {
		delimiterCount = len(buf) - size
	}
	for i := 0; i < delimiterCount; i++ {
		s.Delimiters = append(s.Delimiters, Delimiter(buf[size+i]))
	}
	size += delimiterCount
	for size+indentWidth <= len(buf) {
		v := uint16(buf[size])
		if indentWidth == 2 {
			v |= uint16(buf[size+1]) << 8
		}
		s.Indents = append(s.Indents, v)
		size += indentWidth
	}
}
