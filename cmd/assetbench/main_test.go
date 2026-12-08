package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestRunRejectsInvalidArguments(t *testing.T) {
	for _, args := range [][]string{{"-samples=0"}, {"extra"}, {"-unknown"}} {
		var stderr bytes.Buffer
		if code := run(args, io.Discard, &stderr); code != 2 {
			t.Errorf("run(%q) = %d, want 2. stderr: %s", args, code, &stderr)
		}
	}
}

// TestStageAndMeasure builds the compressor and every harness variant
// against this repository and runs each one on a small corpus.
func TestStageAndMeasure(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the compressor and harnesses")
	}
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	cfg := config{repo: repo, samples: 1, log: &log}
	scratch := t.TempDir()
	compressor := executable(filepath.Join(scratch, "cfsread-compress"))
	if err := goCommand(repo, &log, "build", "-o", compressor, "./cmd/cfsread-compress"); err != nil {
		t.Fatalf("%v: %s", err, &log)
	}
	originals := filepath.Join(scratch, "originals")
	if err := os.MkdirAll(filepath.Join(originals, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"page.html":    bytes.Repeat([]byte("<p>compressible page text</p>\n"), 200),
		"sub/app.css":  bytes.Repeat([]byte("body { margin: 0; }\n"), 200),
		"tiny.txt":     []byte("x"),
		"sub/data.bin": {0x01, 0x02, 0x03},
	}
	var plainBytes int64
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(originals, filepath.FromSlash(name)), data, 0o600); err != nil {
			t.Fatal(err)
		}
		plainBytes += int64(len(data))
	}

	tests := []struct {
		codec, level string
		stress       bool
		flags        []string
		// positive lists the timings that must be greater than zero.
		positive []string
	}{
		{codec: "raw", positive: readMetrics},
		{codec: "lz4", positive: readMetrics},
		{codec: "lz4", level: "9", positive: readMetrics},
		{codec: "zstd", positive: readMetrics},
		{codec: "zstd", level: "best", positive: readMetrics},
		{codec: "zstd", stress: true, flags: []string{"-file=page.html"}, positive: []string{"ns_per_op"}},
		{codec: "zstd", stress: true, flags: []string{"-stress", "-slots=1", "-jobs=2", "-lowmem=false"}, positive: []string{"reads_per_second", "p95_ns"}},
	}
	for i, tt := range tests {
		name := strings.Join(append([]string{tt.codec, tt.level}, tt.flags...), " ")
		t.Run(name, func(t *testing.T) {
			log.Reset()
			directory := filepath.Join(scratch, "case", strconv.Itoa(i))
			binary, skipped, assetBytes, err := stage(cfg, directory, originals, tt.codec, compressor, tt.level, tt.stress)
			if err != nil {
				t.Fatalf("stage() = %v: %s", err, &log)
			}
			if tt.codec == "raw" {
				if skipped != 0 || assetBytes != plainBytes {
					t.Errorf("raw stage = %d skipped, %d bytes, want 0 and %d", skipped, assetBytes, plainBytes)
				}
			} else if skipped != 2 || assetBytes >= plainBytes {
				t.Errorf("%s stage = %d skipped, %d bytes, want 2 skipped and fewer than %d bytes", tt.codec, skipped, assetBytes, plainBytes)
			}
			result, err := measure(binary, tt.flags...)
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range tt.positive {
				if value, ok := metric(result, path); !ok || value <= 0 {
					t.Errorf("%s = %v (present %v), want a positive number", path, value, ok)
				}
			}
			_, hasRSS := result["peak_rss_bytes"]
			wantRSS := runtime.GOOS == "darwin" || runtime.GOOS == "freebsd" || runtime.GOOS == "linux" || runtime.GOOS == "windows"
			if hasRSS != wantRSS {
				t.Errorf("peak_rss_bytes present = %v, want %v on %s", hasRSS, wantRSS, runtime.GOOS)
			}
			if hasRSS {
				var rss int64
				if err := json.Unmarshal(result["peak_rss_bytes"], &rss); err != nil || rss < 1<<20 {
					t.Errorf("peak_rss_bytes = %s, want at least 1 MiB", result["peak_rss_bytes"])
				}
			}
		})
	}
}

var readMetrics = []string{"cold.ns_per_op", "warm.ns_per_op", "parallel.reads_per_second", "parallel.p95_ns"}

// metric returns the number at a dotted path such as "cold.ns_per_op".
func metric(s sample, path string) (float64, bool) {
	head, rest, nested := strings.Cut(path, ".")
	raw, ok := s[head]
	if !ok {
		return 0, false
	}
	if nested {
		var inner sample
		if json.Unmarshal(raw, &inner) != nil {
			return 0, false
		}
		return metric(inner, rest)
	}
	var value float64
	return value, json.Unmarshal(raw, &value) == nil
}
