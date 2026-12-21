package grammarruntime

import "testing"

func TestWave2ScannerCheckpointIncompleteAndShortBuffers(t *testing.T) {
	t.Run("html", func(t *testing.T) {
		s := &htmlScannerState{ctags: []htmlCTag{{typ: 1}, {typ: 2}, {typ: 3}, {typ: 4}, {typ: 5}, {typ: 6}, {typ: 7}, {typ: 8}}}
		buf := make([]byte, 8)
		_ = (HTMLExternalScanner{}).Serialize(s, buf)
		if !s.CheckpointIncomplete() {
			t.Fatal("expected html CheckpointIncomplete on short buffer")
		}
		(HTMLExternalScanner{}).Deserialize(s, nil)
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
		_ = (CSharpExternalScanner{}).Serialize(s, make([]byte, 4))
		if !s.CheckpointIncomplete() {
			t.Fatal("expected csharp CheckpointIncomplete on short buffer")
		}
	})

	t.Run("scala", func(t *testing.T) {
		s := &scalaState{indents: make([]int16, 4)}
		_ = (ScalaExternalScanner{}).Serialize(s, make([]byte, 8))
		if !s.CheckpointIncomplete() {
			t.Fatal("expected scala CheckpointIncomplete on short buffer")
		}
	})

	t.Run("yaml", func(t *testing.T) {
		s := &yamlPayload{state: yamlState{indents: []yamlIndent{{typ: yIndRot}, {typ: yIndMap, length: 2}}}}
		_ = (YamlExternalScanner{}).Serialize(s, make([]byte, 10))
		if !s.CheckpointIncomplete() {
			t.Fatal("expected yaml CheckpointIncomplete when indent does not fit")
		}
	})

	t.Run("kotlin", func(t *testing.T) {
		s := &kotlinScannerState{delimiters: make([]kotlinDelimEntry, 2)}
		_ = (KotlinExternalScanner{}).Serialize(s, make([]byte, 2))
		if !s.CheckpointIncomplete() {
			t.Fatal("expected kotlin CheckpointIncomplete on short buffer")
		}
	})

	t.Run("bicep_haxe_luau_short_buffer_no_panic", func(t *testing.T) {
		bs := &bicepState{quoteBeforeEndCount: 1}
		if n := (BicepExternalScanner{}).Serialize(bs, nil); n != 0 || !bs.CheckpointIncomplete() {
			t.Fatalf("bicep short buf: n=%d incomplete=%v", n, bs.CheckpointIncomplete())
		}
		hs := &haxeState{justSawBrace: true}
		if n := (HaxeExternalScanner{}).Serialize(hs, nil); n != 0 || !hs.CheckpointIncomplete() {
			t.Fatalf("haxe short buf: n=%d incomplete=%v", n, hs.CheckpointIncomplete())
		}
		ls := &luauState{endingChar: '[', levelCount: 1}
		if n := (LuauExternalScanner{}).Serialize(ls, make([]byte, 1)); n != 0 || !ls.CheckpointIncomplete() {
			t.Fatalf("luau short buf: n=%d incomplete=%v", n, ls.CheckpointIncomplete())
		}
		lsWide := &luauState{endingChar: 200, levelCount: 1}
		_ = (LuauExternalScanner{}).Serialize(lsWide, make([]byte, 2))
		if !lsWide.CheckpointIncomplete() {
			t.Fatal("expected luau CheckpointIncomplete on endingChar > 127")
		}
	})

	t.Run("beancount_short_buf_and_wrap", func(t *testing.T) {
		s := &beancountState{orgSectionStack: []int16{0, 1}}
		if n := (BeancountExternalScanner{}).Serialize(s, make([]byte, 2)); n != 0 || !s.CheckpointIncomplete() {
			t.Fatalf("beancount short buf: n=%d incomplete=%v", n, s.CheckpointIncomplete())
		}
		s2 := &beancountState{orgSectionStack: []int16{0, 300}}
		_ = (BeancountExternalScanner{}).Serialize(s2, make([]byte, 8))
		if !s2.CheckpointIncomplete() {
			t.Fatal("expected beancount CheckpointIncomplete on element > 255")
		}
	})

	t.Run("doxygen_signed_char_boundary", func(t *testing.T) {
		s := &doxygenState{codeblockDelimiterLength: 128, codeblockStartColumn: 0}
		n := (DoxygenExternalScanner{}).Serialize(s, make([]byte, 2))
		if n != 2 || !s.CheckpointIncomplete() {
			t.Fatalf("doxygen >127: n=%d incomplete=%v, want (2, true)", n, s.CheckpointIncomplete())
		}
	})

	t.Run("templ_nonzero_state_incomplete", func(t *testing.T) {
		s := &templState{sawAtSymbol: true}
		if n := (TemplExternalScanner{}).Serialize(s, make([]byte, 8)); n != 0 || !s.CheckpointIncomplete() {
			t.Fatalf("templ sawAtSymbol: n=%d incomplete=%v, want (0, true)", n, s.CheckpointIncomplete())
		}
		sClean := &templState{sawAtSymbol: false}
		if n := (TemplExternalScanner{}).Serialize(sClean, make([]byte, 8)); n != 0 || sClean.CheckpointIncomplete() {
			t.Fatalf("templ clean: n=%d incomplete=%v, want (0, false)", n, sClean.CheckpointIncomplete())
		}
	})

	t.Run("djot_gdscript_nginx_norg_dockerfile_nickel_nim_typst_tlaplus_fortran_rst_rawstring", func(t *testing.T) {
		ds := &djotScannerState{openBlocks: make([]djotBlock, 2)}
		_ = (DjotExternalScanner{}).Serialize(ds, make([]byte, 4))
		if !ds.CheckpointIncomplete() {
			t.Fatal("djot incomplete expected")
		}
		gs := &gdscriptState{indents: []uint16{0, 300}}
		_ = (GdscriptExternalScanner{}).Serialize(gs, make([]byte, 8))
		if !gs.CheckpointIncomplete() {
			t.Fatal("gdscript incomplete expected")
		}
		ns := &nginxScannerState{indents: []uint16{0, 1, 2}}
		_ = (NginxExternalScanner{}).Serialize(ns, make([]byte, 1))
		if !ns.CheckpointIncomplete() {
			t.Fatal("nginx incomplete expected")
		}
		nrs := &norgState{lastToken: 300}
		_ = (NorgExternalScanner{}).Serialize(nrs, make([]byte, 24))
		if !nrs.CheckpointIncomplete() {
			t.Fatal("norg incomplete expected")
		}
		dfs := &dockerfileScannerState{heredocs: []string{"EOF"}}
		_ = (DockerfileExternalScanner{}).Serialize(dfs, make([]byte, 3))
		if !dfs.CheckpointIncomplete() {
			t.Fatal("dockerfile incomplete expected")
		}
		nks := &nickelState{expectedPercentCount: []uint8{1, 2}}
		_ = (NickelExternalScanner{}).Serialize(nks, make([]byte, 2))
		if !nks.CheckpointIncomplete() {
			t.Fatal("nickel incomplete expected")
		}
		nms := &nimState{layoutStack: []uint8{1, 2, 3}}
		_ = (NimExternalScanner{}).Serialize(nms, make([]byte, 2))
		if !nms.CheckpointIncomplete() {
			t.Fatal("nim incomplete expected")
		}
		ts := &typstScannerState{indentation: []uint32{0, 1}}
		_ = (TypstExternalScanner{}).Serialize(ts, make([]byte, 4))
		if !ts.CheckpointIncomplete() {
			t.Fatal("typst incomplete expected")
		}
		tla := newTlaNestedScanner()
		_ = (TlaplusExternalScanner{}).Serialize(tla, make([]byte, 1))
		if !tla.CheckpointIncomplete() {
			t.Fatal("tlaplus incomplete expected")
		}
		fs := &ftnState{depth: 1}
		_ = (FortranExternalScanner{}).Serialize(fs, make([]byte, 4))
		if !fs.CheckpointIncomplete() {
			t.Fatal("fortran incomplete expected")
		}
		rs := &rstScannerState{indentStack: []int{1, 2}}
		_ = (RstExternalScanner{}).Serialize(rs, make([]byte, 4))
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
