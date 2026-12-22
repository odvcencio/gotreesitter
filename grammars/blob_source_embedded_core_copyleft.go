//go:build !grammar_blobs_external && grammar_set_core && !gotreesitter_no_copyleft

package grammars

import "embed"

//go:embed grammar_blobs/caddy.bin
//go:embed grammar_blobs/disassembly.bin
var embeddedCoreCopyleftBlobFS embed.FS

func init() { coreCopyleftBlobFS = embeddedCoreCopyleftBlobFS }
