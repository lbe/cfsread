//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"
)

var getProcessMemoryInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// processMemoryCounters is PROCESS_MEMORY_COUNTERS from psapi.h.
type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

const (
	processQueryLimitedInformation = 0x1000
	processVMRead                  = 0x0010
)

// runWithPeakRSS runs cmd and returns its peak working set in bytes. Wait
// closes the handle that os/exec holds, so a second handle, opened while the
// first keeps the process ID reserved, is used to read the peak after exit.
func runWithPeakRSS(cmd *exec.Cmd) (int64, bool, error) {
	if err := cmd.Start(); err != nil {
		return 0, false, err
	}
	pid := uint32(cmd.Process.Pid) //nolint:gosec // Windows process IDs are DWORD values
	handle, openErr := syscall.OpenProcess(processQueryLimitedInformation|processVMRead, false, pid)
	if openErr == nil {
		defer func() { _ = syscall.CloseHandle(handle) }()
	}
	if err := cmd.Wait(); err != nil {
		return 0, false, err
	}
	if openErr != nil {
		return 0, false, fmt.Errorf("OpenProcess: %w", openErr)
	}
	var counters processMemoryCounters
	counters.cb = uint32(unsafe.Sizeof(counters))
	ok, _, callErr := getProcessMemoryInfo.Call(uintptr(handle), uintptr(unsafe.Pointer(&counters)), uintptr(counters.cb)) //nolint:gosec // the struct matches PROCESS_MEMORY_COUNTERS
	if ok == 0 {
		return 0, false, fmt.Errorf("K32GetProcessMemoryInfo: %w", callErr)
	}
	return int64(counters.peakWorkingSetSize), true, nil //nolint:gosec // a working set fits in int64
}
