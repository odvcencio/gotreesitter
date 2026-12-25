package main

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

// version is the release that the program belongs to. The pack scripts set it
// with -ldflags "-X main.version=v1.0.0"; other builds leave it empty, and the
// Go build information names the version.
var version string

func (c *cli) printVersion(args []string) int {
	if len(args) > 0 {
		return c.fail("version takes no arguments")
	}
	info, _ := debug.ReadBuildInfo()
	fmt.Fprintln(c.stdout, versionLine(version, info))
	return 0
}

// versionLine names the release, the commit if the build recorded one, the Go
// version and the platform.
func versionLine(release string, info *debug.BuildInfo) string {
	var details []string
	if info != nil {
		if release == "" {
			release = info.Main.Version
		}
		var commit, changed string
		for _, s := range info.Settings {
			switch {
			case s.Key == "vcs.revision":
				commit = s.Value[:min(12, len(s.Value))]
			case s.Key == "vcs.modified" && s.Value == "true":
				changed = " with changes"
			}
		}
		if commit != "" {
			details = append(details, "commit "+commit+changed)
		}
	}
	if release == "" || release == "(devel)" {
		release = "devel"
	}
	details = append(details, runtime.Version(), runtime.GOOS+"/"+runtime.GOARCH)
	return "gotreesitter " + release + " (" + strings.Join(details, ", ") + ")"
}
