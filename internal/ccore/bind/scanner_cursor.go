package bind

import (
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

// ScannerRangeCursor adapts a ccore.ScannerCursor to scanner.RangeCursor so
// ExternalLexer can navigate included ranges without importing internal/ccore
// and without adding exported methods to root adapter types.
type ScannerRangeCursor struct {
	cur ccore.ScannerCursor
}

// Reset installs cur as the underlying included-range cursor.
func (c *ScannerRangeCursor) Reset(cur ccore.ScannerCursor) {
	c.cur = cur
}

// Clear zeroes the underlying cursor so pooled scanners retain no source or
// range slice references.
func (c *ScannerRangeCursor) Clear() {
	c.cur = ccore.ScannerCursor{}
}

func (c *ScannerRangeCursor) AtSelectedEnd(bytePos uint32) bool {
	return c.cur.AtSelectedEnd(bytePos)
}

func (c *ScannerRangeCursor) AtRangeStart(pos uint32, pt scanner.Point) bool {
	return c.cur.At(ccore.NewLength(pos, pt.Row, pt.Column)).AtRangeStart()
}

func (c *ScannerRangeCursor) MarkEndFrom(pos uint32, pt scanner.Point) (uint32, scanner.Point) {
	end := c.cur.At(ccore.NewLength(pos, pt.Row, pt.Column)).MarkEnd()
	return end.Bytes(), scanner.Point{Row: end.Row(), Column: end.Col()}
}

func (c *ScannerRangeCursor) AdvanceFrom(pos uint32, pt scanner.Point) (rune, uint32, uint32, scanner.Point) {
	cur := c.cur.At(ccore.NewLength(pos, pt.Row, pt.Column))
	r, width := cur.Advance()
	if width == 0 {
		return 0, 0, pos, pt
	}
	c.cur = cur
	np := cur.Position()
	return r, width, np.Bytes(), scanner.Point{Row: np.Row(), Column: np.Col()}
}

func (c *ScannerRangeCursor) Seek(pos uint32, pt scanner.Point) (uint32, scanner.Point, bool) {
	c.cur = c.cur.At(ccore.NewLength(pos, pt.Row, pt.Column))
	np := c.cur.Position()
	return np.Bytes(), scanner.Point{Row: np.Row(), Column: np.Col()}, c.cur.EOF()
}

func (c *ScannerRangeCursor) Advance() (rune, uint32, uint32, scanner.Point, bool) {
	r, width := c.cur.Advance()
	np := c.cur.Position()
	return r, width, np.Bytes(), scanner.Point{Row: np.Row(), Column: np.Col()}, c.cur.EOF()
}

var _ scanner.RangeCursor = (*ScannerRangeCursor)(nil)
