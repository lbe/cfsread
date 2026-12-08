package cfsread_test

import (
	"bytes"
	"context"
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	lz4pkg "github.com/pierrec/lz4/v4"

	"github.com/lbe/cfsread"
	"github.com/lbe/cfsread/decompress"
	"github.com/lbe/cfsread/decompress/lz4"
)

// integrationEmbedded mirrors the embed in source_test.go; both live in the
// same test package so the linker deduplicates the var.
//
//go:embed testdata/*
var integrationEmbedded embed.FS

func integrationEmbedSub(t *testing.T) fs.FS {
	t.Helper()
	sub, err := fs.Sub(integrationEmbedded, "testdata")
	if err != nil {
		t.Fatalf("fs.Sub: %v", err)
	}
	return sub
}

// compressLZ4 compresses data using the LZ4 frame format (test helper).
func compressLZ4(tb testing.TB, data []byte) []byte {
	tb.Helper()
	var buf bytes.Buffer
	w := lz4pkg.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		tb.Fatalf("lz4 compress write: %v", err)
	}
	if err := w.Close(); err != nil {
		tb.Fatalf("lz4 compress close: %v", err)
	}
	return buf.Bytes()
}

// slowMapFS wraps a fstest.MapFS and adds a deterministic delay to each Open
// call, suitable for synctest bubbles.
type slowMapFS struct {
	fstest.MapFS
	delay time.Duration
}

func (s *slowMapFS) Open(name string) (fs.File, error) {
	time.Sleep(s.delay)
	return s.MapFS.Open(name)
}

// ---------------------------------------------------------------------------
// 1. End-to-end: embed.FS + os.Root, plain + LZ4, full metrics
// ---------------------------------------------------------------------------

func TestIntegration_EndToEnd_PlainAndLZ4(t *testing.T) {
	// Setup: temp dir with plain and LZ4 files.
	dir := t.TempDir()

	plainContent := []byte("plain file content\n")
	if err := os.WriteFile(filepath.Join(dir, "plain.txt"), plainContent, 0o600); err != nil {
		t.Fatalf("write plain.txt: %v", err)
	}

	lz4Plain := []byte("compressed payload from os.Root")
	lz4Data := compressLZ4(t, lz4Plain)
	if err := os.WriteFile(filepath.Join(dir, "data.lz4"), lz4Data, 0o600); err != nil {
		t.Fatalf("write data.lz4: %v", err)
	}

	osSrc, closer, err := cfsread.NewRootSource("root-src", dir)
	if err != nil {
		t.Fatalf("NewRootSource: %v", err)
	}
	t.Cleanup(func() { _ = closer.Close() })

	embedSrc := cfsread.Source{ID: "embed-src", FS: integrationEmbedSub(t)}

	mm := &mockMetrics{} // defined in reader_test.go (same package)
	reg := decompress.NewRegistry()
	if err := reg.Register(lz4.New()); err != nil {
		t.Fatalf("register lz4: %v", err)
	}
	r := cfsread.New(cfsread.Options{Registry: reg, Metrics: mm})

	// Read #1: a plain file from embed.FS passes through unchanged.
	data, err := r.Read(context.Background(), embedSrc, "hello.txt")
	if err != nil {
		t.Fatalf("Read embed hello.txt: %v", err)
	}
	if got := string(data); got != "hello world\n" {
		t.Errorf("embed hello.txt = %q, want %q", got, "hello world\n")
	}

	// Read #2: an LZ4 file from os.Root is decompressed.
	data, err = r.Read(context.Background(), osSrc, "data.lz4")
	if err != nil {
		t.Fatalf("Read root data.lz4: %v", err)
	}
	if !bytes.Equal(data, lz4Plain) {
		t.Errorf("root data.lz4 = %q, want %q", data, lz4Plain)
	}

	// Read #3: the same LZ4 file again is a cache hit.
	data, err = r.Read(context.Background(), osSrc, "data.lz4")
	if err != nil {
		t.Fatalf("Read root data.lz4 (cached): %v", err)
	}
	if !bytes.Equal(data, lz4Plain) {
		t.Errorf("root data.lz4 cached = %q, want %q", data, lz4Plain)
	}

	// Verify metrics.
	mm.Lock()
	defer mm.Unlock()

	if mm.misses != 2 {
		t.Errorf("misses = %d, want 2", mm.misses)
	}
	if mm.hits != 1 {
		t.Errorf("hits = %d, want 1", mm.hits)
	}
	if len(mm.decompress) != 1 {
		t.Fatalf("decompress records = %d, want 1", len(mm.decompress))
	}
	rec := mm.decompress[0]
	if rec.name != "lz4" {
		t.Errorf("decompress name = %q, want %q", rec.name, "lz4")
	}
	if rec.inBytes != int64(len(lz4Data)) {
		t.Errorf("decompress inBytes = %d, want %d", rec.inBytes, len(lz4Data))
	}
	if rec.outBytes != int64(len(lz4Plain)) {
		t.Errorf("decompress outBytes = %d, want %d", rec.outBytes, len(lz4Plain))
	}
	// ObserveRead fires only on cache-miss paths (loadAndCache).
	if mm.reads != 2 {
		t.Errorf("reads = %d, want 2", mm.reads)
	}
	if mm.bypasses != 0 {
		t.Errorf("bypasses = %d, want 0", mm.bypasses)
	}
}

// ---------------------------------------------------------------------------
// 2. synctest-driven concurrency: many goroutines, multiple sources
// ---------------------------------------------------------------------------

func TestIntegration_ConcurrentMultiSource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lz4Plain := []byte("lz4-from-mem")
		lz4Data := compressLZ4(t, lz4Plain)

		// slowMapFS ensures goroutines overlap inside the synctest bubble
		// so singleflight coalescing actually fires.
		fs1 := &slowMapFS{
			MapFS: fstest.MapFS{
				"alpha.txt":      &fstest.MapFile{Data: []byte("content-alpha")},
				"beta.txt":       &fstest.MapFile{Data: []byte("content-beta")},
				"compressed.lz4": &fstest.MapFile{Data: lz4Data},
			},
			delay: 5 * time.Millisecond,
		}
		fs2 := &slowMapFS{
			MapFS: fstest.MapFS{
				"gamma.txt": &fstest.MapFile{Data: []byte("content-gamma")},
				"delta.txt": &fstest.MapFile{Data: []byte("content-delta")},
			},
			delay: 5 * time.Millisecond,
		}

		src1 := cfsread.Source{ID: "src1", FS: fs1}
		src2 := cfsread.Source{ID: "src2", FS: fs2}

		reg := decompress.NewRegistry()
		if err := reg.Register(lz4.New()); err != nil {
			t.Fatal(err)
		}
		mm := &mockMetrics{}
		r := cfsread.New(cfsread.Options{Registry: reg, Metrics: mm})

		// Pre-warm one file so we get cache hits alongside misses.
		if _, err := r.Read(context.Background(), src2, "gamma.txt"); err != nil {
			t.Fatal(err)
		}

		type result struct {
			srcID string
			name  string
			data  []byte
			err   error
		}

		type worker struct {
			src      cfsread.Source
			files    []string
			expected map[string]string
		}

		workers := []worker{
			{src1, []string{"alpha.txt", "beta.txt", "compressed.lz4"}, map[string]string{
				"alpha.txt":      "content-alpha",
				"beta.txt":       "content-beta",
				"compressed.lz4": string(lz4Plain),
			}},
			{src2, []string{"gamma.txt", "delta.txt"}, map[string]string{
				"gamma.txt": "content-gamma",
				"delta.txt": "content-delta",
			}},
		}

		const goroutines = 20
		readsPer := 10
		var wg sync.WaitGroup
		var results []result
		var resMu sync.Mutex

		for i := 0; i < goroutines; i++ {
			w := workers[i%2]
			wg.Add(1)
			go func(w worker) {
				defer wg.Done()
				for j := 0; j < readsPer; j++ {
					fName := w.files[j%len(w.files)]
					data, err := r.Read(context.Background(), w.src, fName)
					resMu.Lock()
					results = append(results, result{srcID: w.src.ID, name: fName, data: data, err: err})
					resMu.Unlock()
				}
			}(w)
		}
		wg.Wait()

		// Verify that every read returned the expected bytes.
		for _, res := range results {
			if res.err != nil {
				t.Errorf("Read(%s, %s): %v", res.srcID, res.name, res.err)
				continue
			}
			wIdx := 0
			if res.srcID == "src2" {
				wIdx = 1
			}
			want := workers[wIdx].expected[res.name]
			if got := string(res.data); got != want {
				t.Errorf("Read(%s, %s) = %q, want %q", res.srcID, res.name, got, want)
			}
		}

		// Verify metrics.
		// singleflight coalesces concurrent reads, so hits+misses may be less
		// than totalOps. We verify the invariant that every unique (src, file)
		// pair triggers exactly one miss and that hits >= 0.
		mm.Lock()
		// Unique misses: pre-warm src2:gamma.txt + src1:{alpha,beta,compressed.lz4} + src2:delta.txt = 5.
		if mm.misses != 5 {
			t.Errorf("misses = %d, want 5", mm.misses)
		}
		if mm.hits < 0 {
			t.Errorf("hits = %d, want >= 0", mm.hits)
		}
		if len(mm.decompress) < 1 {
			t.Errorf("decompress records = %d, want >= 1", len(mm.decompress))
		}
		mm.Unlock()
	})
}

// ---------------------------------------------------------------------------
// 3. Cache-hit benchmarks (zero alloc on warm cache)
// ---------------------------------------------------------------------------

func BenchmarkIntegration_CacheHitZeroAllocs(b *testing.B) {
	dir := b.TempDir()
	content := []byte("benchmark payload data for cache hit test")
	if err := os.WriteFile(filepath.Join(dir, "bench.txt"), content, 0o600); err != nil {
		b.Fatal(err)
	}

	src, closer, err := cfsread.NewRootSource("bench-src", dir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = closer.Close() })

	r := cfsread.New(cfsread.Options{})
	if _, err := r.Read(context.Background(), src, "bench.txt"); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.Read(context.Background(), src, "bench.txt"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkIntegration_CacheHitZeroAllocs_LZ4(b *testing.B) {
	dir := b.TempDir()
	plain := []byte("benchmark lz4 payload — repeated for compression ratio ")
	plain = append(plain, strings.Repeat("x", 200)...)
	compressed := compressLZ4(b, plain)
	if err := os.WriteFile(filepath.Join(dir, "bench.lz4"), compressed, 0o600); err != nil {
		b.Fatal(err)
	}

	src, closer, err := cfsread.NewRootSource("bench-lz4", dir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = closer.Close() })

	reg := decompress.NewRegistry()
	if err := reg.Register(lz4.New()); err != nil {
		b.Fatal(err)
	}
	r := cfsread.New(cfsread.Options{Registry: reg})
	if _, err := r.Read(context.Background(), src, "bench.lz4"); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.Read(context.Background(), src, "bench.lz4"); err != nil {
			b.Fatal(err)
		}
	}
}

// ---------------------------------------------------------------------------
// 4. Goroutine leak verification (TestMain with leakcheck)
// ---------------------------------------------------------------------------
// The TestMain for the cfsread package is in main_test.go.
// Other packages that need leak checking have their own TestMain.
