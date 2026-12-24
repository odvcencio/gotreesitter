package grammarruntime

import "testing"

func TestWave2ScannerCheckpointIncompleteAndShortBuffers(t *testing.T) {
	t.Run("html", func(t *testing.T) {
		s := &htmlScannerState{ctags: []htmlCTag{{typ: 1}, {typ: 2}, {typ: 3}, {typ: 4}, {typ: 5}, {typ: 6}, {typ: 7}, {typ: 8}}}
		buf := make([]byte, 8)
		_ = (hTMLExternalScanner{}).Serialize(s, buf)
		if !s.CheckpointIncomplete() {
			t.Fatal("expected html CheckpointIncomplete on short buffer")
		}
		(hTMLExternalScanner{}).Deserialize(s, nil)
		if s.CheckpointIncomplete() {
			t.Fatal("expected Deserialize to clear CheckpointIncomplete")
		}
	})

	t.Run("markdown", func(t *testing.T) {
		s := &mdState{openBlocks: make([]mdBlock, 4)}
		_ = (MarkdownExternalScanner{}).Serialize(s, make([]byte, 8))
		if !s.CheckpointIncomplete() {
			t.Fatal("expected markdown CheckpointIncomplete on short buffer")
		}
	})

	t.Run("csharp", func(t *testing.T) {
		s := &csState{interpolationStack: make([]csInterpolation, 3)}
		_ = (cSharpExternalScanner{}).Serialize(s, make([]byte, 4))
		if !s.CheckpointIncomplete() {
			t.Fatal("expected csharp CheckpointIncomplete on short buffer")
		}
	})

	t.Run("scala", func(t *testing.T) {
		s := &scalaState{indents: make([]int16, 4)}
		_ = (scalaExternalScanner{}).Serialize(s, make([]byte, 8))
		if !s.CheckpointIncomplete() {
			t.Fatal("expected scala CheckpointIncomplete on short buffer")
		}
	})

	t.Run("yaml", func(t *testing.T) {
		s := &yamlPayload{state: yamlState{indents: []yamlIndent{{typ: yIndRot}, {typ: yIndMap, length: 2}}}}
		_ = (yamlExternalScanner{}).Serialize(s, make([]byte, 10))
		if !s.CheckpointIncomplete() {
			t.Fatal("expected yaml CheckpointIncomplete when indent does not fit")
		}
	})

	t.Run("kotlin", func(t *testing.T) {
		s := &kotlinScannerState{delimiters: make([]kotlinDelimEntry, 2)}
		_ = (kotlinExternalScanner{}).Serialize(s, make([]byte, 2))
		if !s.CheckpointIncomplete() {
			t.Fatal("expected kotlin CheckpointIncomplete on short buffer")
		}
	})

	t.Run("bicep_haxe_luau_short_buffer_no_panic", func(t *testing.T) {
		bs := &bicepState{quoteBeforeEndCount: 1}
		if n := (bicepExternalScanner{}).Serialize(bs, nil); n != 0 || !bs.CheckpointIncomplete() {
			t.Fatalf("bicep short buf: n=%d incomplete=%v", n, bs.CheckpointIncomplete())
		}
		hs := &haxeState{justSawBrace: true}
		if n := (haxeExternalScanner{}).Serialize(hs, nil); n != 0 || !hs.CheckpointIncomplete() {
			t.Fatalf("haxe short buf: n=%d incomplete=%v", n, hs.CheckpointIncomplete())
		}
		ls := &luauState{endingChar: '[', levelCount: 1}
		if n := (luauExternalScanner{}).Serialize(ls, make([]byte, 1)); n != 0 || !ls.CheckpointIncomplete() {
			t.Fatalf("luau short buf: n=%d incomplete=%v", n, ls.CheckpointIncomplete())
		}
		lsWide := &luauState{endingChar: 200, levelCount: 1}
		_ = (luauExternalScanner{}).Serialize(lsWide, make([]byte, 2))
		if !lsWide.CheckpointIncomplete() {
			t.Fatal("expected luau CheckpointIncomplete on endingChar > 127")
		}
	})

	t.Run("beancount_short_buf_and_wrap", func(t *testing.T) {
		s := &beancountState{orgSectionStack: []int16{0, 1}}
		if n := (beancountExternalScanner{}).Serialize(s, make([]byte, 2)); n != 0 || !s.CheckpointIncomplete() {
			t.Fatalf("beancount short buf: n=%d incomplete=%v", n, s.CheckpointIncomplete())
		}
		s2 := &beancountState{orgSectionStack: []int16{0, 300}}
		_ = (beancountExternalScanner{}).Serialize(s2, make([]byte, 8))
		if !s2.CheckpointIncomplete() {
			t.Fatal("expected beancount CheckpointIncomplete on element > 255")
		}
	})

	t.Run("doxygen_signed_char_boundary", func(t *testing.T) {
		s := &doxygenState{codeblockDelimiterLength: 128, codeblockStartColumn: 0}
		n := (doxygenExternalScanner{}).Serialize(s, make([]byte, 2))
		if n != 2 || !s.CheckpointIncomplete() {
			t.Fatalf("doxygen >127: n=%d incomplete=%v, want (2, true)", n, s.CheckpointIncomplete())
		}
	})

	// The scan that sees an "@" finds no token, so no Serialize follows it. What it has
	// noted decides where the next element text ends, and stays unsaved after that.
	t.Run("templ_at_symbol", func(t *testing.T) {
		scanner := templExternalScanner{}
		s := scanner.Create().(*templState)
		for _, step := range []struct {
			text       string
			end        rune // the character that ends the element text, 0 if there is no text
			incomplete bool
		}{{"a.b<", '<', false}, {"@a", 0, true}, {"a.b<", '.', true}, {"a.b<", '<', true}} {
			lexer := newSQLExternalLexer([]byte(step.text), 0, 0, 0)
			found := scanner.Scan(s, lexer, []bool{false, false, false, true})
			if found != (step.end != 0) || found && lexer.Lookahead() != step.end {
				t.Fatalf("%q: found %t, stopped at %q, want %q", step.text, found, lexer.Lookahead(), step.end)
			}
			if n := scanner.Serialize(s, make([]byte, 8)); n != 0 {
				t.Fatalf("%q: Serialize = %d, want 0 as in C", step.text, n)
			}
			scanner.Deserialize(s, nil)
			if s.CheckpointIncomplete() != step.incomplete {
				t.Fatalf("%q: CheckpointIncomplete() = %t, want %t", step.text, !step.incomplete, step.incomplete)
			}
		}
	})

	t.Run("djot_gdscript_nginx_norg_dockerfile_nickel_nim_typst_tlaplus_fortran_rst_rawstring", func(t *testing.T) {
		ds := &djotScannerState{openBlocks: make([]djotBlock, 2)}
		_ = (djotExternalScanner{}).Serialize(ds, make([]byte, 4))
		if !ds.CheckpointIncomplete() {
			t.Fatal("djot incomplete expected")
		}
		gs := &gdscriptState{indents: []uint16{0, 300}}
		_ = (gdscriptExternalScanner{}).Serialize(gs, make([]byte, 8))
		if !gs.CheckpointIncomplete() {
			t.Fatal("gdscript incomplete expected")
		}
		ns := &nginxScannerState{indents: []uint16{0, 1, 2}}
		_ = (nginxExternalScanner{}).Serialize(ns, make([]byte, 1))
		if !ns.CheckpointIncomplete() {
			t.Fatal("nginx incomplete expected")
		}
		nrs := &norgState{lastToken: 300}
		_ = (norgExternalScanner{}).Serialize(nrs, make([]byte, 24))
		if !nrs.CheckpointIncomplete() {
			t.Fatal("norg incomplete expected")
		}
		dfs := &dockerfileScannerState{heredocs: []string{"EOF"}}
		_ = (dockerfileExternalScanner{}).Serialize(dfs, make([]byte, 3))
		if !dfs.CheckpointIncomplete() {
			t.Fatal("dockerfile incomplete expected")
		}
		nks := &nickelState{expectedPercentCount: []uint8{1, 2}}
		_ = (nickelExternalScanner{}).Serialize(nks, make([]byte, 2))
		if !nks.CheckpointIncomplete() {
			t.Fatal("nickel incomplete expected")
		}
		nms := &nimState{layoutStack: []uint8{1, 2, 3}}
		_ = (nimExternalScanner{}).Serialize(nms, make([]byte, 2))
		if !nms.CheckpointIncomplete() {
			t.Fatal("nim incomplete expected")
		}
		ts := &typstScannerState{indentation: []uint32{0, 1}}
		_ = (typstExternalScanner{}).Serialize(ts, make([]byte, 4))
		if !ts.CheckpointIncomplete() {
			t.Fatal("typst incomplete expected")
		}
		tla := newTlaNestedScanner()
		_ = (tlaplusExternalScanner{}).Serialize(tla, make([]byte, 1))
		if !tla.CheckpointIncomplete() {
			t.Fatal("tlaplus incomplete expected")
		}
		fs := &ftnState{depth: 1}
		_ = (fortranExternalScanner{}).Serialize(fs, make([]byte, 4))
		if !fs.CheckpointIncomplete() {
			t.Fatal("fortran incomplete expected")
		}
		rs := &rstScannerState{indentStack: []int{1, 2}}
		_ = (rstExternalScanner{}).Serialize(rs, make([]byte, 4))
		if !rs.CheckpointIncomplete() {
			t.Fatal("rst incomplete expected")
		}
		rws := &rawStringState{delimiter: []rune("abc")}
		_ = rawStringSerializePinnedC(rws, make([]byte, 4))
		if !rws.CheckpointIncomplete() {
			t.Fatal("rawstring incomplete expected")
		}
	})
}
