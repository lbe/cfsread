// Package leakcheck installs a TestMain helper that fails the suite if
// any goroutine leaks past test completion, using runtime/pprof's
// goroutineleak profile (Go 1.26+).
package leakcheck

import (
	"os"
	"runtime/pprof"
	"testing"
)

// Check runs m.Run, then collects the goroutineleak profile and
// returns a non-zero exit code if leaks are present.
func Check(m *testing.M) int {
	code := m.Run()
	if code != 0 {
		return code
	}
	p := pprof.Lookup("goroutineleak")
	if p != nil && p.Count() > 0 {
		_ = p.WriteTo(os.Stderr, 1)
		return 1
	}
	return 0
}
