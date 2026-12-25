package main

import (
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func TestVersionCommand(t *testing.T) {
	old := version
	version = "v9.8.7-rc.6"
	defer func() { version = old }()
	for _, arg := range []string{"version", "-version", "--version"} {
		code, out, stderr := runCLI(t, "", arg)
		if code != 0 || stderr != "" {
			t.Errorf("%s: exit %d, stderr %q", arg, code, stderr)
		}
		if !strings.HasPrefix(out, "gotreesitter v9.8.7-rc.6 (") || !strings.HasSuffix(out, runtime.Version()+", "+runtime.GOOS+"/"+runtime.GOARCH+")\n") {
			t.Errorf("%s printed %q", arg, out)
		}
	}
	if code, _, stderr := runCLI(t, "", "version", "x.go"); code != 2 || stderr == "" {
		t.Errorf("version with a file: exit %d, stderr %q, want 2 and a message", code, stderr)
	}
	if _, out, _ := runCLI(t, "", "help"); !strings.Contains(out, "\n  version ") {
		t.Error("help does not list the version command")
	}
}

// TestVersionLine checks where the version comes from: the pack scripts set it,
// "go install" of a release and "go build" in a checkout leave it to the Go
// build information.
func TestVersionLine(t *testing.T) {
	info := func(module string, settings ...string) *debug.BuildInfo {
		b := &debug.BuildInfo{Main: debug.Module{Version: module}}
		for i := 0; i < len(settings); i += 2 {
			b.Settings = append(b.Settings, debug.BuildSetting{Key: settings[i], Value: settings[i+1]})
		}
		return b
	}
	const commit = "5b862a3edbdd1e4630d0d1aa61a7838a4cd59d37"
	tail := runtime.Version() + ", " + runtime.GOOS + "/" + runtime.GOARCH + ")"
	for _, tc := range []struct {
		name, release string
		info          *debug.BuildInfo
		want          string
	}{
		{"packed program", "v1.0.0", info("(devel)", "vcs.revision", commit, "vcs.modified", "false"), "gotreesitter v1.0.0 (commit 5b862a3edbdd, " + tail},
		{"go install of a release", "", info("v1.0.0"), "gotreesitter v1.0.0 (" + tail},
		{"changed checkout", "", info("(devel)", "vcs.revision", commit, "vcs.modified", "true"), "gotreesitter devel (commit 5b862a3edbdd with changes, " + tail},
		{"short revision", "", info("", "vcs.revision", "abc"), "gotreesitter devel (commit abc, " + tail},
		{"no build information", "", nil, "gotreesitter devel (" + tail},
	} {
		if got := versionLine(tc.release, tc.info); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
