package ref

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SectionDigest stands for the record lines of one section in a stored
// reference. Sum decides whether other lines are equal to them. Marks has two hex
// digits per line, the first byte of the line's SHA-256: they tell how many lines
// there are, and which one differs.
type SectionDigest struct {
	Sum   string `json:"sum"`
	Marks string `json:"marks"`
}

// digestLines returns the digest of a section's lines. Sum is the first 16 bytes
// of the SHA-256 over the first 8 bytes of each line's SHA-256, in hex.
func digestLines(lines []string) SectionDigest {
	sum, marks := sha256.New(), make([]byte, len(lines))
	for i, l := range lines {
		d := sha256.Sum256([]byte(l))
		sum.Write(d[:8])
		marks[i] = d[0]
	}
	return SectionDigest{Sum: hex.EncodeToString(sum.Sum(nil)[:16]), Marks: hex.EncodeToString(marks)}
}

// Records returns how many lines the section has.
func (d SectionDigest) Records() int { return len(d.Marks) / 2 }

// mark returns the mark of line i, or "" when the section has no such line.
func (d SectionDigest) mark(i int) string {
	if i >= d.Records() {
		return ""
	}
	return d.Marks[2*i : 2*i+2]
}

// SectionOf returns the section of a record line: its layer and kind, and for L6
// also the field, so that a comparison can leave out one field.
func SectionOf(line string) string {
	f := strings.SplitN(line, "\t", 4)
	switch {
	case len(f) < 2:
		return line
	case f[0] == "L6" && len(f) == 4:
		return f[0] + " " + f[1] + " " + f[2]
	}
	return f[0] + " " + f[1]
}

// Sections groups record lines by section, keeping their order.
func Sections(lines []string) map[string][]string {
	out := map[string][]string{}
	for _, l := range lines {
		s := SectionOf(l)
		out[s] = append(out[s], l)
	}
	return out
}

// SectionDigests returns the digest of each section.
func SectionDigests(lines []string) map[string]SectionDigest {
	out := map[string]SectionDigest{}
	for s, l := range Sections(lines) {
		out[s] = digestLines(l)
	}
	return out
}

// DigestFile is the committed form of a reference (pure-Go tier). Sections
// holds the generator's output: L0 and L1 node types from the pinned inputs,
// L3 from parser-noopt.c, L1, L2, L4 and L5 from parser.c, and L6 from the
// pinned parser.c. Eligible reports whether the generator rewrote the pinned
// parser.c byte for byte apart from the version comment. Pinned holds the L1,
// L2, L4 and L5 sections of the pinned parser.c when its records differ from
// the generator's; it is empty otherwise.
type DigestFile struct {
	Grammar   string                   `json:"grammar"`
	Commit    string                   `json:"commit"`
	Generator string                   `json:"generator"`
	Eligible  bool                     `json:"eligible"`
	Sources   map[string]string        `json:"sources"`
	Sections  map[string]SectionDigest `json:"sections"`
	Pinned    map[string]SectionDigest `json:"pinned,omitempty"`
}

// DigestName is the name of a digest file in a grammar's testdata folder.
const DigestName = "digests.json"

// Marshal returns the bytes to commit. The keys are sorted.
func (f *DigestFile) Marshal() ([]byte, error) {
	b, err := json.MarshalIndent(f, "", "  ")
	return append(b, '\n'), err
}

// ReadDigestDir reads the digest file of a grammar's testdata folder. It returns
// the file and its text.
func ReadDigestDir(dir string) (*DigestFile, []byte, error) {
	path := filepath.Join(dir, DigestName)
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var f DigestFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	return &f, b, nil
}

// Select returns the sections that keep accepts.
func (f *DigestFile) Select(keep func(section string) bool) map[string]SectionDigest {
	out := map[string]SectionDigest{}
	for s, d := range f.Sections {
		if keep(s) {
			out[s] = d
		}
	}
	return out
}
