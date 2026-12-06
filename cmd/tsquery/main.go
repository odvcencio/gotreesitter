// Command tsquery generates type-safe Go code from tree-sitter .scm query files.
//
// Usage:
//
//	tsquery -input queries/go_functions.scm -lang go -output go_functions_query.go -package queries
//	tsquery -input queries/config.scm -blob config.bin -output config_query.go -package queries
//	tsquery -input queries/config.scm -no-validate -output config_query.go -package queries
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// validateQuery compiles the query against the named grammar, so an unknown
// node type, field name, or capture syntax fails here and not when the
// generated code first runs.
func validateQuery(querySource, langName string) error {
	entry := grammars.DetectLanguageByName(langName)
	if entry == nil {
		return fmt.Errorf("unknown language %q", langName)
	}
	_, err := gotreesitter.NewQuery(querySource, entry.Language())
	return err
}

// validateQueryWithBlob loads a compiled .bin grammar blob and compiles the
// query against it, so an unknown node type, field name, or capture syntax
// fails here and not when the generated code first runs.
func validateQueryWithBlob(querySource, blobPath string) error {
	data, err := os.ReadFile(blobPath)
	if err != nil {
		return fmt.Errorf("read grammar blob %s: %w", blobPath, err)
	}
	lang, err := gotreesitter.LoadLanguage(data)
	if err != nil {
		return fmt.Errorf("load grammar blob %s: %w", blobPath, err)
	}
	_, err = gotreesitter.NewQuery(querySource, lang)
	return err
}

func printUsage(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprintln(w, "usage: tsquery -input FILE.scm (-lang LANG | -blob FILE.bin | -no-validate) -output FILE.go -package PKG")
	fs.PrintDefaults()
}

func run(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("tsquery", flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("input", "", "path to .scm query file")
	lang := fs.String("lang", "", "grammar name from the grammars registry; the query is compiled against it")
	blob := fs.String("blob", "", "path to a compiled .bin grammar blob; the query is compiled against it")
	noValidate := fs.Bool("no-validate", false, "skip compiling and validating the query against a grammar")
	output := fs.String("output", "", "output Go file path")
	pkg := fs.String("package", "", "Go package name for generated file")
	name := fs.String("name", "", "override for query type name (default: derived from filename)")
	fs.Usage = func() { printUsage(stderr, fs) }

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "tsquery: unexpected positional argument %q\n", fs.Arg(0))
		printUsage(stderr, fs)
		return 2
	}

	validationModes := 0
	if *lang != "" {
		validationModes++
	}
	if *blob != "" {
		validationModes++
	}
	if *noValidate {
		validationModes++
	}

	if *input == "" || *output == "" || *pkg == "" || validationModes == 0 {
		printUsage(stderr, fs)
		return 2
	}
	if validationModes > 1 {
		fmt.Fprintln(stderr, "tsquery: specify only one of -lang, -blob, or -no-validate")
		printUsage(stderr, fs)
		return 2
	}

	querySource, err := os.ReadFile(*input)
	if err != nil {
		fmt.Fprintf(stderr, "error reading %s: %v\n", *input, err)
		return 1
	}

	switch {
	case *lang != "":
		if err := validateQuery(string(querySource), *lang); err != nil {
			fmt.Fprintf(stderr, "tsquery: %s: %v\n", *input, err)
			return 1
		}
	case *blob != "":
		if err := validateQueryWithBlob(string(querySource), *blob); err != nil {
			fmt.Fprintf(stderr, "tsquery: %s: %v\n", *input, err)
			return 1
		}
	}

	typeName := *name
	if typeName == "" {
		base := filepath.Base(*input)
		base = strings.TrimSuffix(base, filepath.Ext(base))
		typeName = toPascalCase(base)
	}

	code, err := Generate(string(querySource), typeName, *pkg, *lang)
	if err != nil {
		fmt.Fprintf(stderr, "error generating code: %v\n", err)
		return 1
	}

	if err := os.WriteFile(*output, []byte(code), 0644); err != nil {
		fmt.Fprintf(stderr, "error writing %s: %v\n", *output, err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}
