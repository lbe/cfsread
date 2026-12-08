//go:build darwin || freebsd || linux

package main

import (
	"os/exec"
	"runtime"
	"syscall"
)

// runWithPeakRSS runs cmd and returns its peak resident set size in bytes
// from the resource usage that wait4 reports. Darwin reports bytes, and
// FreeBSD and Linux report KiB.
func runWithPeakRSS(cmd *exec.Cmd) (int64, bool, error) {
	if err := cmd.Run(); err != nil {
		return 0, false, err
	}
	usage, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	if !ok {
		return 0, false, nil
	}
	rss := int64(usage.Maxrss)
	if runtime.GOOS != "darwin" {
		rss *= 1024
	}
	return rss, true, nil
}
