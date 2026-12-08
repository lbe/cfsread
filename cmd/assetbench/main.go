// The assetbench command measures cfsread on pinned Perl and SFPG Go assets.
//
// It downloads the pinned corpora and builds cfsread-compress. For each mode
// it builds a standalone harness that embeds the staged assets, and it checks
// that every mode reads back the original files. It prints the measurements
// as JSON to stdout. Run it from the repository root:
//
//	go run ./cmd/assetbench
//
// See docs/COMPRESSION-BENCHMARKS.md for the options and the recorded results.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

type config struct {
	archives     string
	repo         string
	samples      int
	baselineOnly bool
	log          io.Writer
}

type report struct {
	Go         string         `json:"go"`
	Platform   string         `json:"platform"`
	GOMAXPROCS string         `json:"gomaxprocs"`
	Corpora    []corpusResult `json:"corpora"`
	Stress     []any          `json:"stress,omitempty"`
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("assetbench", flag.ContinueOnError)
	flags.SetOutput(stderr)
	cfg := config{log: stderr}
	flags.StringVar(&cfg.archives, "archives", "", "directory with the pinned upstream archives")
	flags.StringVar(&cfg.repo, "repo", ".", "checkout used to build the reader and compressor")
	flags.IntVar(&cfg.samples, "samples", 3, "fresh process samples per configuration")
	flags.BoolVar(&cfg.baselineOnly, "baseline-only", false, "measure plain and default codec settings")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintf(stderr, "error: unexpected arguments: %s\n", strings.Join(flags.Args(), " "))
		return 2
	}
	if cfg.samples < 1 {
		_, _ = fmt.Fprintln(stderr, "error: -samples must be positive")
		return 2
	}
	rep, err := benchmark(cfg)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(rep); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func benchmark(cfg config) (*report, error) {
	repo, err := filepath.Abs(cfg.repo)
	if err != nil {
		return nil, err
	}
	cfg.repo = repo
	if _, ok := os.LookupEnv("GOMAXPROCS"); !ok {
		if err := os.Setenv("GOMAXPROCS", "4"); err != nil {
			return nil, err
		}
	}
	scratch, err := os.MkdirTemp("", "cfsread-assetbench-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()

	compressor := executable(filepath.Join(scratch, "cfsread-compress"))
	if err := goCommand(cfg.repo, cfg.log, "build", "-o", compressor, "./cmd/cfsread-compress"); err != nil {
		return nil, err
	}
	version, err := exec.Command("go", "version").Output()
	if err != nil {
		return nil, fmt.Errorf("go version: %w", err)
	}
	rep := &report{
		Go:         strings.TrimSpace(string(version)),
		Platform:   runtime.GOOS + "-" + runtime.GOARCH,
		GOMAXPROCS: os.Getenv("GOMAXPROCS"),
	}
	if rep.Corpora, err = ordinaryMeasurements(cfg, scratch, compressor); err != nil {
		return nil, err
	}
	if !cfg.baselineOnly {
		if rep.Stress, err = stressMeasurements(cfg, scratch, compressor); err != nil {
			return nil, err
		}
	}
	return rep, nil
}

func executable(path string) string {
	if runtime.GOOS == "windows" {
		return path + ".exe"
	}
	return path
}

func goCommand(dir string, log io.Writer, args ...string) error {
	cmd := exec.Command("go", args...) //nolint:gosec // arguments are built by this program
	cmd.Dir = dir
	cmd.Stdout = log
	cmd.Stderr = log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
	}
	return nil
}
