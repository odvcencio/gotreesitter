package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// firstError returns the first ERROR or MISSING node in document order.
func firstError(n *gotreesitter.Node, lang *gotreesitter.Language) *gotreesitter.Node {
	if n == nil || !n.HasErrorOrMissing() {
		return nil
	}
	if n.IsMissing() || n.Type(lang) == "ERROR" {
		return n
	}
	for i := 0; i < n.ChildCount(); i++ {
		if e := firstError(n.Child(i), lang); e != nil {
			return e
		}
	}
	return n
}

func (c *cli) parse(args []string) int {
	fs := c.flags("parse")
	lang := fs.String("l", "", "language name (default: detect from the file)")
	blob := fs.String("blob", "", "path to a compiled .bin grammar blob")
	asJSON := fs.Bool("json", false, "print JSON")
	if code, stop := parseFlags(fs, args); stop {
		return code
	}
	in, code := c.loadArgWithBlob(fs, *lang, *blob)
	if in == nil {
		return code
	}
	bt, err := in.parse()
	if err != nil {
		return c.fail("%v", err)
	}
	defer bt.Release()

	root, tl := bt.RootNode(), bt.Language()
	stopped := bt.ParseStoppedEarly()
	bad := root.HasErrorOrMissing() || stopped
	sexp := root.SExpr(tl)
	if *asJSON {
		if code := c.emitJSON(map[string]any{
			"file": in.name, "language": in.languageName(), "has_error": bad,
			"stopped_early": stopped, "sexp": sexp,
		}); code != 0 {
			return code
		}
	} else {
		fmt.Fprintln(c.stdout, sexp)
	}
	if !bad {
		return 0
	}
	if stopped {
		return c.parseStoppedEarly(in.name, bt.ParseStopReason())
	}
	if e := firstError(root, tl); e != nil {
		fmt.Fprintf(c.stderr, "%s:%s: syntax error (%s)\n", in.name, pos(e.StartPoint()), e.Type(tl))
	}
	return 1
}

func (c *cli) parseStoppedEarly(name string, reason gotreesitter.ParseStopReason) int {
	fmt.Fprintf(c.stderr, "%s: parse stopped early (%s)\n", name, reason)
	return 1
}

const queryBatchProtocolVersion = 1

func (c *cli) query(args []string) int {
	fs := c.flags("query")
	lang := fs.String("l", "", "language name (default: detect from the file)")
	blob := fs.String("blob", "", "path to a compiled .bin grammar blob")
	text := fs.String("q", "", "query source")
	qfile := fs.String("f", "", "file holding the query")
	asJSON := fs.Bool("json", false, "print JSON")
	batch := fs.Bool("batch", false, "read JSON strings from stdin and write one JSON result per document (requires -l or -blob)")
	batchVersion := fs.Int("batch-version", queryBatchProtocolVersion, "batch protocol version")
	if code, stop := parseFlags(fs, args); stop {
		return code
	}
	if *lang != "" && *blob != "" {
		return c.fail("specify only one of -l or -blob")
	}
	if (*text == "") == (*qfile == "") {
		return c.fail("query needs exactly one of -q or -f")
	}
	if *qfile != "" {
		b, err := os.ReadFile(*qfile)
		if err != nil {
			return c.fail("%v", err)
		}
		*text = string(b)
	}
	if *batch {
		if *batchVersion != queryBatchProtocolVersion {
			return c.fail("unsupported batch protocol version %d", *batchVersion)
		}
		if fs.NArg() != 0 || (*lang == "" && *blob == "") {
			return c.fail("query -batch requires -l or -blob and reads documents from stdin")
		}
		return c.queryBatch(*lang, *blob, *text)
	}
	in, code := c.loadArgWithBlob(fs, *lang, *blob)
	if in == nil {
		return code
	}
	bt, err := in.parse()
	if err != nil {
		return c.fail("%v", err)
	}
	defer bt.Release()

	tl := bt.Language()
	q, err := gotreesitter.NewQuery(*text, tl)
	if err != nil {
		return c.fail("query: %v", err)
	}
	if bt.ParseStoppedEarly() {
		return c.parseStoppedEarly(in.name, bt.ParseStopReason())
	}
	matches := queryMatches(q, bt, in.text)
	if *asJSON {
		return c.emitJSON(matches)
	}
	for _, m := range matches {
		for _, cp := range m.Captures {
			fmt.Fprintf(c.stdout, "%s-%s\t@%s\t%s\t%s\n", cp.Start, cp.End, cp.Name, cp.Type, snippet(cp.Text))
		}
	}
	return 0
}

func (c *cli) queryBatch(language, blobPath, pattern string) int {
	var (
		entry *grammars.LangEntry
		lang  *gotreesitter.Language
		err   error
	)
	if blobPath != "" {
		lang, _, err = loadLanguageFromBlob(blobPath)
		if err != nil {
			return c.fail("%v", err)
		}
	} else {
		entry = grammars.DetectLanguageByName(language)
		if entry == nil {
			return c.fail("unknown language %q (see: gotreesitter languages)", language)
		}
		lang = entry.Language()
	}
	query, err := gotreesitter.NewQuery(pattern, lang)
	if err != nil {
		return c.fail("query: %v", err)
	}
	parser := gotreesitter.NewParser(lang)
	decoder := json.NewDecoder(c.stdin)
	encoder := json.NewEncoder(c.stdout)
	for document := 1; ; document++ {
		var source *string
		if err := decoder.Decode(&source); err != nil {
			if errors.Is(err, io.EOF) {
				return 0
			}
			return c.fail("document %d: %v", document, err)
		}
		if source == nil {
			return c.fail("document %d: expected a JSON string", document)
		}
		in := input{name: fmt.Sprintf("document %d", document), text: []byte(*source), entry: entry, blobLang: lang}
		tree, err := in.parseWith(parser, lang)
		if err != nil {
			return c.parseFailure(in.name, err)
		}
		if tree.ParseStoppedEarly() {
			reason := tree.ParseStopReason()
			tree.Release()
			return c.parseStoppedEarly(in.name, reason)
		}
		matches := queryMatches(query, tree, in.text)
		tree.Release()
		if err := encoder.Encode(matches); err != nil {
			return c.fail("write result for %s: %v", in.name, err)
		}
	}
}

type queryCapture struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Start     string `json:"start"`
	End       string `json:"end"`
	StartByte uint32 `json:"start_byte"`
	EndByte   uint32 `json:"end_byte"`
	Text      string `json:"text"`
}

type queryMatch struct {
	Pattern  int            `json:"pattern"`
	Captures []queryCapture `json:"captures"`
}

func queryMatches(q *gotreesitter.Query, tree *gotreesitter.BoundTree, source []byte) []queryMatch {
	lang := tree.Language()
	var matches []queryMatch
	cur := q.Exec(tree.RootNode(), lang, source)
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		out := queryMatch{Pattern: m.PatternIndex}
		for _, cp := range m.Captures {
			r := cp.Range()
			out.Captures = append(out.Captures, queryCapture{
				cp.Name, cp.Node.Type(lang), pos(r.StartPoint), pos(r.EndPoint),
				r.StartByte, r.EndByte, cp.Text(source),
			})
		}
		matches = append(matches, out)
	}
	return matches
}
