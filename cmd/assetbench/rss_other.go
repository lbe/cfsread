//go:build !(darwin || freebsd || linux || windows)

package main

import "os/exec"

// runWithPeakRSS runs cmd. This platform does not report the child's peak
// resident set size.
func runWithPeakRSS(cmd *exec.Cmd) (int64, bool, error) { return 0, false, cmd.Run() }
