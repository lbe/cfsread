package main

import (
	"bufio"
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// harnessTemplates holds the source of each generated harness module.
// harness.go.txt embeds the staged assets directory and reads it back through
// cfsread. The clock templates time reads on each platform.
//
//go:embed harness.go.txt clock_other.go.txt clock_windows.go.txt
var harnessTemplates embed.FS

// harnessFiles maps each harness source file to its template.
var harnessFiles = map[string]string{
	"main.go":          "harness.go.txt",
	"clock_other.go":   "clock_other.go.txt",
	"clock_windows.go": "clock_windows.go.txt",
}

// registrations holds the registerCodec function compiled into each harness.
var registrations = map[string]string{
	"raw": `
func registerCodec(_ *decompress.Registry, _ int, _ bool) (func(), error) {
    return func(){}, nil
}`,
	"lz4": `
import "github.com/lbe/cfsread/decompress/lz4"

func registerCodec(reg *decompress.Registry, _ int, _ bool) (func(), error) {
    return func(){}, reg.Register(lz4.New())
}`,
	"zstd": `
import "github.com/lbe/cfsread/decompress/zstd"

func registerCodec(reg *decompress.Registry, slots int, _ bool) (func(), error) {
    codec, err := zstd.New(zstd.Options{Concurrency: slots})
    if err != nil { return nil, err }
    return codec.Close, reg.Register(codec)
}`,
	"stress": `
import (
    upstream "github.com/klauspost/compress/zstd"
    "github.com/lbe/cfsread/decompress/zstd"
)

type experimentalDecoder struct {
    upstream *upstream.Decoder
}

func (experimentalDecoder) Name() string { return "zstd" }
func (experimentalDecoder) Magic() [][]byte { return [][]byte{{0x28, 0xB5, 0x2F, 0xFD}} }

func (d experimentalDecoder) Decompress(dst, src []byte) ([]byte, error) {
    return d.upstream.DecodeAll(src, dst[:0])
}

func registerCodec(reg *decompress.Registry, slots int, lowmem bool) (func(), error) {
    dec, err := upstream.NewReader(nil,
        upstream.WithDecoderConcurrency(slots),
        upstream.WithDecoderLowmem(lowmem),
        upstream.WithDecoderMaxMemory(zstd.DefaultMaxDecodedBytes),
        upstream.WithDecoderMaxWindow(64<<20),
    )
    if err != nil { return nil, err }
    return dec.Close, reg.Register(experimentalDecoder{upstream: dec})
}`,
}

type sample map[string]json.RawMessage

type corpusResult struct {
	Corpus      string   `json:"corpus"`
	Mode        string   `json:"mode"`
	Skipped     int      `json:"skipped"`
	AssetBytes  int64    `json:"asset_bytes"`
	BinaryBytes int64    `json:"binary_bytes"`
	Samples     []sample `json:"samples"`
}

type sizeResult struct {
	SizeMiB int      `json:"size_mib"`
	Samples []sample `json:"samples"`
}

type queueResult struct {
	Slots   int      `json:"slots"`
	Jobs    int      `json:"jobs"`
	LowMem  string   `json:"lowmem"`
	Samples []sample `json:"samples"`
}

// buildHarness writes a harness module in directory, which must already
// hold the assets directory, and builds it against repo.
func buildHarness(cfg config, directory, codec string) (string, error) {
	goMod := "module assetbench\n\ngo 1.26\n\nrequire github.com/lbe/cfsread v0.0.0\n" +
		"replace github.com/lbe/cfsread => " + strconv.Quote(cfg.repo) + "\n"
	goSum, err := os.ReadFile(filepath.Join(cfg.repo, "go.sum"))
	if err != nil {
		return "", err
	}
	files := map[string][]byte{
		"go.mod":   []byte(goMod),
		"go.sum":   goSum,
		"codec.go": []byte("package main\n\nimport \"github.com/lbe/cfsread/decompress\"\n" + registrations[codec]),
	}
	for name, template := range harnessFiles {
		if files[name], err = harnessTemplates.ReadFile(template); err != nil {
			return "", err
		}
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(directory, name), data, 0o600); err != nil {
			return "", err
		}
	}
	binary := executable(filepath.Join(directory, "assetbench"))
	err = goCommand(directory, cfg.log, "build", "-mod=mod", "-buildvcs=false", "-trimpath", "-ldflags=-s -w", "-o", binary, ".")
	return binary, err
}

// stage copies original into directory/assets, compresses it unless codec
// is "raw", builds the harness, and checks that it reads back original.
// It returns the harness, the number of skipped files, and the staged size.
func stage(cfg config, directory, original, codec, compressor, level string, stress bool) (string, int, int64, error) {
	assets := filepath.Join(directory, "assets")
	if err := os.CopyFS(assets, os.DirFS(original)); err != nil {
		return "", 0, 0, err
	}
	skipped := 0
	if codec != "raw" {
		args := []string{"-codec=" + codec}
		if level != "" {
			args = append(args, "-level="+level)
		}
		cmd := exec.Command(compressor, append(args, assets)...) //nolint:gosec // compressor is built by this program
		cmd.Stderr = cfg.log
		output, err := cmd.Output()
		if err != nil {
			return "", 0, 0, fmt.Errorf("cfsread-compress %s: %w", strings.Join(args, " "), err)
		}
		lines := bufio.NewScanner(bytes.NewReader(output))
		for lines.Scan() {
			if strings.HasPrefix(lines.Text(), "skip  ") {
				skipped++
			}
		}
	}
	if stress {
		codec = "stress"
	}
	binary, err := buildHarness(cfg, directory, codec)
	if err != nil {
		return "", 0, 0, err
	}
	verify := exec.Command(binary, "-verify", original) //nolint:gosec // binary is built by this program
	verify.Stdout = cfg.log
	verify.Stderr = cfg.log
	if err := verify.Run(); err != nil {
		return "", 0, 0, fmt.Errorf("verify %s: %w", directory, err)
	}
	var size int64
	err = filepath.WalkDir(assets, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		return nil
	})
	return binary, skipped, size, err
}

// measure runs the harness once and adds the child's peak resident memory
// where the platform reports it.
func measure(binary string, flags ...string) (sample, error) {
	cmd := exec.Command(binary, flags...) //nolint:gosec // binary is built by this program
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	rss, hasRSS, err := runWithPeakRSS(cmd)
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", binary, err, stderr.String())
	}
	var result sample
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		return nil, fmt.Errorf("%s output: %w", binary, err)
	}
	if hasRSS {
		result["peak_rss_bytes"] = json.RawMessage(strconv.FormatInt(rss, 10))
	}
	return result, nil
}

func measureSamples(n int, binary string, flags ...string) ([]sample, error) {
	samples := make([]sample, 0, n)
	for range n {
		s, err := measure(binary, flags...)
		if err != nil {
			return nil, err
		}
		samples = append(samples, s)
	}
	return samples, nil
}

func ordinaryMeasurements(cfg config, scratch, compressor string) ([]corpusResult, error) {
	var results []corpusResult
	for _, c := range corpora {
		originals := filepath.Join(scratch, c.name, "originals")
		archiveDir := cfg.archives
		if archiveDir == "" {
			archiveDir = scratch
		}
		archive := filepath.Join(archiveDir, c.name+".tar.gz")
		if cfg.archives == "" {
			if err := download(c.url, archive); err != nil {
				return nil, err
			}
		}
		if err := unpack(c, archive, originals); err != nil {
			return nil, err
		}
		type mode struct{ codec, level string }
		modes := []mode{{"raw", ""}, {"lz4", ""}, {"zstd", ""}}
		if !cfg.baselineOnly {
			for _, level := range []string{"3", "6", "9"} {
				modes = append(modes, mode{"lz4", level})
			}
			for _, level := range []string{"fastest", "better", "best"} {
				modes = append(modes, mode{"zstd", level})
			}
		}
		for _, m := range modes {
			label := m.codec + "-" + m.level
			if m.level == "" {
				label = m.codec + "-default"
			}
			_, _ = fmt.Fprintf(cfg.log, "Measuring %s %s\n", c.name, label)
			binary, skipped, assetBytes, err := stage(cfg, filepath.Join(scratch, c.name, label), originals, m.codec, compressor, m.level, false)
			if err != nil {
				return nil, err
			}
			info, err := os.Stat(binary)
			if err != nil {
				return nil, err
			}
			samples, err := measureSamples(cfg.samples, binary)
			if err != nil {
				return nil, err
			}
			results = append(results, corpusResult{
				Corpus: c.name, Mode: label, Skipped: skipped,
				AssetBytes: assetBytes, BinaryBytes: info.Size(), Samples: samples,
			})
		}
	}
	return results, nil
}

// stressMeasurements uses sixteen 8 MiB files and one file each of 32 and
// 64 MiB, all compressible text, to measure Zstd memory and queueing.
func stressMeasurements(cfg config, scratch, compressor string) ([]any, error) {
	originals := filepath.Join(scratch, "stress-originals")
	if err := os.Mkdir(originals, 0o750); err != nil {
		return nil, err
	}
	seed := []byte(`{"asset":"gallery/template","title":"Pages and templates","format":"html"}` + "\n")
	sizes := []int{8, 32, 64}
	for _, size := range sizes {
		length := size << 20
		payload := bytes.Repeat(seed, length/len(seed)+1)[:length]
		count := 1
		if size == 8 {
			count = 16
		}
		for i := range count {
			name := filepath.Join(originals, fmt.Sprintf("%02dm-%02d.txt", size, i))
			if err := os.WriteFile(name, payload, 0o600); err != nil {
				return nil, err
			}
		}
	}
	binary, _, _, err := stage(cfg, filepath.Join(scratch, "stress"), originals, "zstd", compressor, "", true)
	if err != nil {
		return nil, err
	}
	var results []any
	for _, size := range sizes {
		samples, err := measureSamples(cfg.samples, binary, fmt.Sprintf("-file=%02dm-00.txt", size))
		if err != nil {
			return nil, err
		}
		results = append(results, sizeResult{SizeMiB: size, Samples: samples})
	}
	for _, slots := range []int{1, 2, 4} {
		for _, jobs := range []int{4, 8, 16} {
			for _, lowMem := range []string{"true", "false"} {
				flags := []string{"-stress", fmt.Sprintf("-slots=%d", slots), fmt.Sprintf("-jobs=%d", jobs), "-lowmem=" + lowMem}
				samples, err := measureSamples(cfg.samples, binary, flags...)
				if err != nil {
					return nil, err
				}
				results = append(results, queueResult{Slots: slots, Jobs: jobs, LowMem: lowMem, Samples: samples})
			}
		}
	}
	return results, nil
}
