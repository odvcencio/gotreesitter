package ref

import (
	"fmt"
	"sort"
	"strings"
)

// Divergence is the first record where a port and a reference differ.
type Divergence struct {
	Section   string
	Index     int    // index of the record within its section; -1 when unknown
	PortCount int    // records of the section in the port
	RefCount  int    // records of the section in the reference
	Port      string // the port's line; "" when the port has no record here
	Ref       string // the reference's line; "" when only digests are known or it has none
	RefMark   string // the mark of the reference's line when only digests are known
	Field     int    // first differing field, counted from 0; -1 when unknown
	PortField string
	RefField  string
}

func clip(s string) string {
	const max = 600
	if len(s) > max {
		return s[:max] + fmt.Sprintf("... (%d bytes)", len(s))
	}
	return s
}

// String names the record and prints both sides.
func (d *Divergence) String() string {
	var b strings.Builder
	if d.Index < 0 {
		return fmt.Sprintf("difference in section %q: its digest differs, but the marks of all %d records are equal", d.Section, d.RefCount)
	}
	fmt.Fprintf(&b, "first difference: section %q, record %d (port %d records, reference %d)", d.Section, d.Index, d.PortCount, d.RefCount)
	if d.Field >= 0 {
		fmt.Fprintf(&b, "\n  field %d: port %q, reference %q", d.Field, d.PortField, d.RefField)
	}
	port := d.Port
	if port == "" {
		port = "(none)"
	}
	fmt.Fprintf(&b, "\n  port:      %s", clip(port))
	switch {
	case d.Ref != "":
		fmt.Fprintf(&b, "\n  reference: %s", clip(d.Ref))
	case d.RefMark != "":
		fmt.Fprintf(&b, "\n  reference: a line whose SHA-256 starts with %s (the reference is stored as digests)", d.RefMark)
	default:
		b.WriteString("\n  reference: (none)")
	}
	return b.String()
}

func sortedKeys[A, B any](a map[string]A, b map[string]B) []string {
	var keys []string
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// firstField returns the first field where two lines differ.
func firstField(a, b string) (int, string, string) {
	fa, fb := strings.Split(a, "\t"), strings.Split(b, "\t")
	for i := 0; i < len(fa) || i < len(fb); i++ {
		var x, y string
		if i < len(fa) {
			x = fa[i]
		}
		if i < len(fb) {
			y = fb[i]
		}
		if x != y {
			return i, x, y
		}
	}
	return -1, "", ""
}

// Compare returns the first record where two record sets differ, or nil.
// Sections are compared in sorted order, records in order within a section.
func Compare(port, ref []string) *Divergence {
	ps, rs := Sections(port), Sections(ref)
	for _, s := range sortedKeys(ps, rs) {
		p, r := ps[s], rs[s]
		for i := 0; i < len(p) || i < len(r); i++ {
			d := &Divergence{Section: s, Index: i, PortCount: len(p), RefCount: len(r), Field: -1}
			if i < len(p) {
				d.Port = p[i]
			}
			if i < len(r) {
				d.Ref = r[i]
			}
			if d.Port == d.Ref {
				continue
			}
			if d.Port != "" && d.Ref != "" {
				d.Field, d.PortField, d.RefField = firstField(d.Port, d.Ref)
			}
			return d
		}
	}
	return nil
}

// CompareDigests returns the first record where the port differs from a
// reference stored as digests, or nil. Every section of either side is
// compared: a caller that leaves a section out must remove it from both.
func CompareDigests(port []string, ref map[string]SectionDigest) *Divergence {
	ps := Sections(port)
	for _, s := range sortedKeys(ps, ref) {
		p, r := ps[s], ref[s]
		got := digestLines(p)
		if got == r {
			continue
		}
		d := &Divergence{Section: s, Index: -1, PortCount: len(p), RefCount: r.Records(), Field: -1}
		for i := 0; i < len(p) || i < r.Records(); i++ {
			if got.mark(i) != r.mark(i) {
				d.Index, d.RefMark = i, r.mark(i)
				if i < len(p) {
					d.Port = p[i]
				}
				break
			}
		}
		return d
	}
	return nil
}
