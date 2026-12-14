//go:build unix

package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

const corpusProcessGroupsSupported = true

// configureCorpusCommandProcessGroup puts the command in its own process
// group and makes context cancellation kill the whole group, so a
// grandchild started by the direct child does not outlive the deadline.
func configureCorpusCommandProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

// corpusProcessAlive reports whether pid still runs. On Linux a zombie
// still answers kill(pid, 0), so read /proc/<pid>/stat and treat state Z
// (and a missing file) as not alive. The state follows the last ')'
// because the command name may contain spaces and parentheses. On other
// Unix systems kill(pid, 0) is enough.
func corpusProcessAlive(pid int) bool {
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return false
		}
		stat := string(data)
		if closeParen := strings.LastIndex(stat, ")"); closeParen >= 0 {
			if fields := strings.Fields(stat[closeParen+1:]); len(fields) > 0 {
				return fields[0] != "Z"
			}
		}
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func corpusKillProcess(pid int) {
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
