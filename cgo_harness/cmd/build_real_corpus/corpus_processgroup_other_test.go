//go:build !unix

package main

import "os/exec"

const corpusProcessGroupsSupported = false

// configureCorpusCommandProcessGroup is a no-op on platforms without
// Unix process groups. Leaving cmd.Cancel nil keeps the default
// behaviour of exec.CommandContext, which kills the direct child only;
// cmd.WaitDelay still bounds the wait.
func configureCorpusCommandProcessGroup(cmd *exec.Cmd) {}

// corpusProcessAlive is a no-op stub on platforms without Unix process
// groups. Tests that need it skip before calling it.
func corpusProcessAlive(pid int) bool { return false }

// corpusKillProcess is a no-op stub on platforms without Unix process
// groups. Tests that need it skip before calling it.
func corpusKillProcess(pid int) {}
