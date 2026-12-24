//go:build !grammar_subset

package grammarruntime

import (
	"math/rand/v2"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

// textAsInC is a scanner whose Scan is one of the two loops that C has, one character after the other.
type textAsInC struct {
	gotreesitter.ExternalScanner
	scan func(l *scanner.Lexer) bool
}

func (s textAsInC) Scan(_ any, lexer *gotreesitter.ExternalLexer, _ []bool) bool {
	if !s.scan(coreLexer(lexer)) {
		return false
	}
	lexer.SetResultSymbol(1)
	return true
}

// commentAsInC is scan_comment of tree-sitter-html (scanner.c:112-141), after <! (scanner.c:301-307).
func commentAsInC(l *scanner.Lexer) bool {
	l.MarkEnd()
	l.Advance(false)
	l.Advance(false)
	for range 2 {
		if l.CLookahead() != '-' {
			return false
		}
		l.Advance(false)
	}
	dashes := 0
	for l.CLookahead() != 0 {
		switch l.CLookahead() {
		case '-':
			dashes++
		case '>':
			if dashes >= 2 {
				l.Advance(false)
				l.MarkEnd()
				return true
			}
			dashes = 0
		default:
			dashes = 0
		}
		l.Advance(false)
	}
	return false
}

// rawTextAsInC is the loop of scan_raw_text (scanner.c:148-166).
func rawTextAsInC(end string, fold func(int32) int32) func(l *scanner.Lexer) bool {
	return func(l *scanner.Lexer) bool {
		l.MarkEnd()
		matched := 0
		for l.CLookahead() != 0 {
			if fold(l.CLookahead()) == int32(end[matched]) {
				if matched++; matched == len(end) {
					break
				}
				l.Advance(false)
			} else {
				matched = 0
				l.Advance(false)
				l.MarkEnd()
			}
		}
		return true
	}
}

// TestHTMLTextIsReadAsInC compares comments, scripts and styles of the six scanners that share the
// loops of html_tags_c.go with C's loops. The texts are random sequences of the strings that the loops
// treat in different ways.
func TestHTMLTextIsReadAsInC(t *testing.T) {
	// These three tokens have the same number in all six scanners.
	valid := func(token int) []bool {
		row := make([]bool, astroTokenCount)
		row[token] = true
		return row
	}
	pieces := []string{"-", "--", "->", "-->", ">", "<", "</", "</s", "</script", "</SCRIPT", "</Script>", "</style", "</STYLE", "</x>",
		"ļįœŃŒŉŐŔ", "ļ/script", // the low bytes of these characters are </SCRIPT
		"a", "s", "\n", "\r\n", "é", "€", "\xff", "\xe2\x82"}
	for _, port := range []struct {
		name          string
		scanner       gotreesitter.ExternalScanner
		script, style string
		fold          func(int32) int32
	}{
		{"html", hTMLExternalScanner{}, "</SCRIPT", "</STYLE", htmlCUpper},
		{"vue", vueExternalScanner{}, "</SCRIPT", "</STYLE", htmlCUpper},
		{"blade", bladeExternalScanner{}, "</SCRIPT", "</STYLE", htmlCUpper},
		{"angular", angularExternalScanner{}, "</SCRIPT", "</STYLE", htmlCUpper},
		{"astro", astroExternalScanner{}, "</script", "</style", func(ch int32) int32 { return ch }},
		{"svelte", svelteExternalScanner{}, "</SCRIPT", "</STYLE", func(ch int32) int32 { return int32(int8(htmlCUpper(ch))) }},
	} {
		inScript, inStyle := port.scanner.Create(), port.scanner.Create()
		portScan(port.scanner, inScript, "script", valid(htmlTokStartTagName))
		portScan(port.scanner, inStyle, "style", valid(htmlTokStartTagName))
		rng := rand.New(rand.NewPCG(5, 6))
		var ends [3]int
		for range 5000 {
			text := ""
			for range rng.IntN(10) {
				text += pieces[rng.IntN(len(pieces))]
			}
			if rng.IntN(4) == 0 {
				text += "\x00" + pieces[rng.IntN(len(pieces))]
			}
			for i, scan := range []struct {
				payload any
				token   int
				text    string
				inC     func(l *scanner.Lexer) bool
			}{
				{port.scanner.Create(), htmlTokComment, "<!--" + text, commentAsInC},
				{inScript, htmlTokRawText, text, rawTextAsInC(port.script, port.fold)},
				{inStyle, htmlTokRawText, text, rawTextAsInC(port.style, port.fold)},
			} {
				got := portScan(port.scanner, scan.payload, scan.text, valid(scan.token))
				want := portScan(textAsInC{port.scanner, scan.inC}, scan.payload, scan.text, valid(scan.token))
				want.sym = got.sym
				if got != want {
					t.Fatalf("%s: token %d of %q:\n%+v, want\n%+v", port.name, scan.token, scan.text, got, want)
				}
				if got.ok && int(got.end) < len(scan.text) {
					ends[i]++
				}
			}
		}
		for i, n := range ends {
			if n < 500 {
				t.Errorf("%s: %d comments, scripts and styles end before the text does; %d are too few to say anything", port.name, ends, ends[i])
			}
		}
	}
}
