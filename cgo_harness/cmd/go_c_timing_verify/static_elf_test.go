package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

var staticELFRequired = []string{
	"main", "tree_sitter_go", "ts_parser_new", "ts_parser_set_language",
	"ts_parser_parse", "ts_parser_parse_string", "ts_tree_cursor_new",
	"ts_tree_cursor_goto_first_child", "ts_tree_cursor_goto_next_sibling",
	"ts_tree_cursor_goto_parent", "ts_tree_cursor_delete", "ts_tree_delete",
}

// buildStaticELF compiles a freestanding static x86-64 executable that defines
// the symbols in defined, using the C compiler of the harness image.
func buildStaticELF(t *testing.T, dir string, defined []string) string {
	t.Helper()
	cc, err := exec.LookPath("gcc")
	if err != nil {
		t.Fatalf("static ELF fixture needs gcc, which the harness image provides: %v", err)
	}
	var src strings.Builder
	src.WriteString("void _start(void) { for (;;) {} }\n")
	for _, name := range defined {
		if name == "main" {
			src.WriteString("int main(void) { return 0; }\n")
			continue
		}
		src.WriteString("void " + name + "(void) {}\n")
	}
	srcPath := filepath.Join(dir, "stub.c")
	if err := os.WriteFile(srcPath, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "stub")
	cmd := exec.Command(cc, "-static", "-no-pie", "-nostdlib", "-ffreestanding", "-o", out, srcPath)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile static ELF fixture: %v\n%s", err, b)
	}
	return out
}

func staticELFCase(t *testing.T, dir, artifactPath string) (artifactBinding, *staticELFBinding) {
	t.Helper()
	data, err := os.ReadFile(artifactPath)
	if err != nil {
		t.Fatal(err)
	}
	var st syscall.Stat_t
	if err := syscall.Stat(artifactPath, &st); err != nil {
		t.Fatal(err)
	}
	evidence := func(name string) fileBinding {
		body := []byte("receipt " + name)
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
		return fileBinding{Path: name, SHA256: hashBytes(body)}
	}
	artifact := artifactBinding{
		Path: filepath.Base(artifactPath), SHA256: hashBytes(data),
		Device: uint64(st.Dev), Inode: st.Ino, Size: uint64(st.Size),
	}
	binding := &staticELFBinding{
		Class: "ELFCLASS64", Data: "ELFDATA2LSB", OSABI: "ELFOSABI_SYSV:0",
		Machine: "EM_X86_64", Type: "ET_EXEC:2", Linkage: "elf:no_interp,no_dynamic,no_needed",
		RequiredSymbols: append([]string(nil), staticELFRequired...),
		RetainedReadelf: evidence("readelf.txt"), RetainedNM: evidence("nm.txt"),
		RetainedObjdump: evidence("objdump.txt"), RetainedLinkMap: evidence("map.txt"),
	}
	return artifact, binding
}

func TestVerifyStaticELFAcceptsStaticExecutable(t *testing.T) {
	dir := t.TempDir()
	path := buildStaticELF(t, dir, staticELFRequired)
	artifact, binding := staticELFCase(t, dir, path)
	if err := verifyStaticELF(dir, path, artifact, binding); err != nil {
		t.Fatalf("verifyStaticELF rejected a static ELF with every required symbol: %v", err)
	}
}

func TestVerifyStaticELFRejectsBadInputs(t *testing.T) {
	t.Run("missing required symbol", func(t *testing.T) {
		dir := t.TempDir()
		path := buildStaticELF(t, dir, staticELFRequired[:len(staticELFRequired)-1])
		artifact, binding := staticELFCase(t, dir, path)
		err := verifyStaticELF(dir, path, artifact, binding)
		if err == nil || !strings.Contains(err.Error(), "ts_tree_delete") {
			t.Fatalf("error = %v, want a missing ts_tree_delete rejection", err)
		}
	})
	t.Run("forbidden symbol", func(t *testing.T) {
		dir := t.TempDir()
		path := buildStaticELF(t, dir, append(append([]string(nil), staticELFRequired...), "gcov_dump"))
		artifact, binding := staticELFCase(t, dir, path)
		err := verifyStaticELF(dir, path, artifact, binding)
		if err == nil || !strings.Contains(err.Error(), "forbidden symbol") {
			t.Fatalf("error = %v, want a forbidden-symbol rejection", err)
		}
	})
	t.Run("not an ELF file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "plain")
		if err := os.WriteFile(path, []byte("not an elf file"), 0o755); err != nil {
			t.Fatal(err)
		}
		artifact, binding := staticELFCase(t, dir, path)
		if err := verifyStaticELF(dir, path, artifact, binding); err == nil {
			t.Fatal("verifyStaticELF accepted a file that is not an ELF")
		}
	})
	t.Run("truncated ELF", func(t *testing.T) {
		dir := t.TempDir()
		full := buildStaticELF(t, dir, staticELFRequired)
		data, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "truncated")
		if err := os.WriteFile(path, data[:40], 0o755); err != nil {
			t.Fatal(err)
		}
		artifact, binding := staticELFCase(t, dir, path)
		if err := verifyStaticELF(dir, path, artifact, binding); err == nil {
			t.Fatal("verifyStaticELF accepted a truncated ELF")
		}
	})
	t.Run("identity differs from the sealed artifact", func(t *testing.T) {
		dir := t.TempDir()
		path := buildStaticELF(t, dir, staticELFRequired)
		artifact, binding := staticELFCase(t, dir, path)
		artifact.Inode++
		err := verifyStaticELF(dir, path, artifact, binding)
		if err == nil || !strings.Contains(err.Error(), "sealed artifact identity") {
			t.Fatalf("error = %v, want an identity rejection", err)
		}
	})
	t.Run("manifest literal drift", func(t *testing.T) {
		dir := t.TempDir()
		path := buildStaticELF(t, dir, staticELFRequired)
		artifact, binding := staticELFCase(t, dir, path)
		binding.Machine = "EM_AARCH64"
		err := verifyStaticELF(dir, path, artifact, binding)
		if err == nil || !strings.Contains(err.Error(), "manifest ELF literals") {
			t.Fatalf("error = %v, want a manifest-literal rejection", err)
		}
	})
}
