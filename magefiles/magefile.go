//go:build mage

// Package main defines the development tasks run by Mage.
package main

import (
	"path/filepath"

	"github.com/magefile/mage/mg"
	"github.com/magefile/mage/sh"
)

// Test runs the Go tests with coverage.
func Test() error {
	return sh.RunV(mg.GoCmd(), "test", "./...", "-cover")
}

// TestRace runs the Go tests with the race detector and bypasses the test cache.
func TestRace() error {
	return sh.RunV(mg.GoCmd(), "test", "./...", "-race", "-count=1")
}

// Lint runs golangci-lint on the Go packages.
func Lint() error {
	return sh.RunV("golangci-lint", "run", "--max-same-issues", "0", "./...")
}

// Format formats source files with gofmt and the project-local Prettier.
func Format() error {
	if err := sh.RunV("gofmt", "-w", "."); err != nil {
		return err
	}
	prettier := filepath.Join("node_modules", "prettier", "bin", "prettier.cjs")
	return sh.RunV("node", prettier, "--write", ".")
}

// Bench runs the Go benchmarks with memory statistics.
func Bench() error {
	return sh.RunV(mg.GoCmd(), "test", "-bench=.", "-benchmem", "-count=1", "-run=^$", "./...")
}

// Check formats source files, lints Go packages, and runs the race tests.
func Check() {
	mg.SerialDeps(Format, Lint, TestRace)
}

// Clean clears the Go test cache.
func Clean() error {
	return sh.RunV(mg.GoCmd(), "clean", "-testcache")
}

// DistClean clears the test cache and removes local build artifacts.
func DistClean() error {
	mg.Deps(Clean)
	return sh.RunV(mg.GoCmd(), "clean", "./...")
}
