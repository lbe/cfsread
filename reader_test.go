package cfsread_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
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

// ---------------------------------------------------------------------------
// Test doubles
// ---------------------------------------------------------------------------

// countingFS wraps an fs.FS and counts Open calls per path.
type countingFS struct {
	fs    fs.FS
	mu    sync.Mutex
	opens map[string]int
}

func (c *countingFS) Open(name string) (fs.File, error) {
	c.mu.Lock()
	c.opens[name]++
	c.mu.Unlock()
	return c.fs.Open(name)
}

func (c *countingFS) openCount(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opens[name]
}

// slowCountingFS adds a deterministic delay to each Open call for use inside
// synctest bubbles where time.Sleep advances the fake clock.
type slowCountingFS struct {
	countingFS
	delay time.Duration
}

func (s *slowCountingFS) Open(name string) (fs.File, error) {
	time.Sleep(s.delay)
	return s.countingFS.Open(name)
}

// decompRecord captures a single ObserveDecompress call.
type decompRecord struct {
	name     string
	inBytes  int64
	outBytes int64
}

// mockMetrics records metric calls for test assertions.
type mockMetrics struct {
	sync.Mutex
	hits       int
	misses     int
	bypasses   int
	evictions  []cfsread.EvictionReason
	decompress []decompRecord
	reads      int
}

func (m *mockMetrics) IncCacheHit() {
	m.Lock()
	m.hits++
	m.Unlock()
}

func (m *mockMetrics) IncCacheMiss() {
	m.Lock()
	m.misses++
	m.Unlock()
}

func (m *mockMetrics) IncCacheBypass() {
	m.Lock()
	m.bypasses++
	m.Unlock()
}

func (m *mockMetrics) IncEviction(reason cfsread.EvictionReason) {
	m.Lock()
	m.evictions = append(m.evictions, reason)
	m.Unlock()
}

func (m *mockMetrics) ObserveDecompress(name string, inBytes, outBytes int64, _ time.Duration) {
	m.Lock()
	m.decompress = append(m.decompress, decompRecord{name: name, inBytes: inBytes, outBytes: outBytes})
	m.Unlock()
}

func (m *mockMetrics) ObserveRead(_ time.Duration) {
	m.Lock()
	m.reads++
	m.Unlock()
}

// failDecompressor matches a magic prefix but always fails to decompress.
type failDecompressor struct{}

func (*failDecompressor) Name() string    { return "fail" }
func (*failDecompressor) Magic() [][]byte { return [][]byte{{0xFE, 0xDC}} }
func (*failDecompressor) Decompress(_, _ []byte) ([]byte, error) {
	return nil, errors.New("synthetic decompress failure")
}

// lz4Compress compresses data using the LZ4 frame format for test fixtures.
func lz4Compress(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := lz4pkg.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		t.Fatalf("lz4 compress write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("lz4 compress close: %v", err)
	}
	return buf.Bytes()
}

// embedSub returns a sub-FS rooted at testdata using the embedded variable
// declared in source_test.go (same package).
func embedSub(t *testing.T) fs.FS {
	t.Helper()
	sub, err := fs.Sub(embedded, "testdata")
	if err != nil {
		t.Fatalf("fs.Sub: %v", err)
	}
	return sub
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

// mustRead reads and fatals on error. Reduces boilerplate in tests that
// exercise metrics and eviction rather than error handling.
func mustRead(ctx context.Context, t *testing.T, r *cfsread.Reader, src cfsread.Source, name string) []byte {
	t.Helper()
	data, err := r.Read(ctx, src, name)
	if err != nil {
		t.Fatalf("Read(%s, %s): %v", src.ID, name, err)
	}
	return data
}

func TestReader_PlainPassthrough(t *testing.T) {
	src := cfsread.Source{ID: "test", FS: embedSub(t)}
	r := cfsread.New(cfsread.Options{})

	data, err := r.Read(context.Background(), src, "hello.txt")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got := string(data); got != "hello world\n" {
		t.Errorf("got %q, want %q", got, "hello world\n")
	}
}

func TestReader_LZ4AutoDetectViaMagic(t *testing.T) {
	plain := []byte("hello from lz4")
	compressed := lz4Compress(t, plain)

	// Sanity-check LZ4 frame magic.
	if !bytes.HasPrefix(compressed, []byte{0x04, 0x22, 0x4D, 0x18}) {
		t.Fatalf("compressed data does not start with LZ4 magic: %x", compressed[:min(len(compressed), 4)])
	}

	reg := decompress.NewRegistry()
	if err := reg.Register(lz4.New()); err != nil {
		t.Fatalf("register lz4: %v", err)
	}

	memFS := fstest.MapFS{
		"test.lz4": &fstest.MapFile{Data: compressed},
	}
	src := cfsread.Source{ID: "test", FS: memFS}
	r := cfsread.New(cfsread.Options{Registry: reg})

	data, err := r.Read(context.Background(), src, "test.lz4")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !bytes.Equal(data, plain) {
		t.Errorf("got %q, want %q", data, plain)
	}
}

func TestReader_CacheHitSkipsUnderlyingOpen(t *testing.T) {
	cfs := &countingFS{fs: embedSub(t), opens: make(map[string]int)}
	src := cfsread.Source{ID: "test", FS: cfs}
	r := cfsread.New(cfsread.Options{})

	if _, err := r.Read(context.Background(), src, "hello.txt"); err != nil {
		t.Fatalf("first Read: %v", err)
	}
	if _, err := r.Read(context.Background(), src, "hello.txt"); err != nil {
		t.Fatalf("second Read: %v", err)
	}

	if got := cfs.openCount("hello.txt"); got != 1 {
		t.Errorf("Open called %d times, want 1", got)
	}
}

func TestReader_CacheBypassOversizedFile(t *testing.T) {
	bigData := bytes.Repeat([]byte("x"), 100)
	memFS := fstest.MapFS{
		"big.txt": &fstest.MapFile{Data: bigData},
	}
	mm := &mockMetrics{}
	src := cfsread.Source{ID: "test", FS: memFS}
	r := cfsread.New(cfsread.Options{
		MaxBytes: 10,
		Metrics:  mm,
	})

	data, err := r.Read(context.Background(), src, "big.txt")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !bytes.Equal(data, bigData) {
		t.Error("data mismatch")
	}

	mm.Lock()
	if mm.bypasses != 1 {
		t.Errorf("bypasses = %d, want 1", mm.bypasses)
	}
	mm.Unlock()
}

func TestReader_SingleflightCoalescesConcurrentReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfs := &slowCountingFS{
			countingFS: countingFS{fs: embedSub(t), opens: make(map[string]int)},
			delay:      10 * time.Millisecond,
		}
		src := cfsread.Source{ID: "test", FS: cfs}
		r := cfsread.New(cfsread.Options{})

		const n = 10
		var wg sync.WaitGroup
		wg.Add(n)
		for i := 0; i < n; i++ {
			go func() {
				defer wg.Done()
				data, err := r.Read(context.Background(), src, "hello.txt")
				if err != nil {
					t.Errorf("Read: %v", err)
					return
				}
				if string(data) != "hello world\n" {
					t.Errorf("got %q, want %q", data, "hello world\n")
				}
			}()
		}
		wg.Wait()

		if got := cfs.openCount("hello.txt"); got != 1 {
			t.Errorf("Open called %d times, want 1 (singleflight should coalesce)", got)
		}
	})
}

func TestReader_SingleflightIsolatedAcrossSources(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fs1 := fstest.MapFS{"data.txt": &fstest.MapFile{Data: []byte("from-1")}}
		fs2 := fstest.MapFS{"data.txt": &fstest.MapFile{Data: []byte("from-2")}}

		r := cfsread.New(cfsread.Options{})
		src1 := cfsread.Source{ID: "src1", FS: fs1}
		src2 := cfsread.Source{ID: "src2", FS: fs2}

		var (
			wg   sync.WaitGroup
			res1 []byte
			res2 []byte
			err1 error
			err2 error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			res1, err1 = r.Read(context.Background(), src1, "data.txt")
		}()
		go func() {
			defer wg.Done()
			res2, err2 = r.Read(context.Background(), src2, "data.txt")
		}()
		wg.Wait()

		if err1 != nil {
			t.Fatalf("Read src1: %v", err1)
		}
		if err2 != nil {
			t.Fatalf("Read src2: %v", err2)
		}
		if string(res1) != "from-1" {
			t.Errorf("src1: got %q, want %q", res1, "from-1")
		}
		if string(res2) != "from-2" {
			t.Errorf("src2: got %q, want %q", res2, "from-2")
		}
	})
}

func TestReader_ContextCancellationPropagates(t *testing.T) {
	r := cfsread.New(cfsread.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	src := cfsread.Source{ID: "test", FS: embedSub(t)}
	_, err := r.Read(ctx, src, "hello.txt")
	if err == nil {
		t.Fatal("expected error from cancelled context, got nil")
	}
}

func TestReader_DistinctSourceIDsIsolateCache(t *testing.T) {
	memFS := fstest.MapFS{
		"data.txt": &fstest.MapFile{Data: []byte("hello")},
	}
	mm := &mockMetrics{}
	r := cfsread.New(cfsread.Options{Metrics: mm})

	src1 := cfsread.Source{ID: "src1", FS: memFS}
	src2 := cfsread.Source{ID: "src2", FS: memFS}

	if _, err := r.Read(context.Background(), src1, "data.txt"); err != nil {
		t.Fatalf("Read src1: %v", err)
	}
	if _, err := r.Read(context.Background(), src2, "data.txt"); err != nil {
		t.Fatalf("Read src2: %v", err)
	}

	mm.Lock()
	if mm.misses != 2 {
		t.Errorf("misses = %d, want 2", mm.misses)
	}
	if mm.hits != 0 {
		t.Errorf("hits = %d, want 0", mm.hits)
	}
	mm.Unlock()
}

func TestReader_DecompressionErrorReturned(t *testing.T) {
	reg := decompress.NewRegistry()
	if err := reg.Register(&failDecompressor{}); err != nil {
		t.Fatalf("register fail: %v", err)
	}

	memFS := fstest.MapFS{
		"bad.bin": &fstest.MapFile{Data: []byte{0xFE, 0xDC, 0x01, 0x02, 0x03}},
	}
	src := cfsread.Source{ID: "test", FS: memFS}
	r := cfsread.New(cfsread.Options{Registry: reg})

	_, err := r.Read(context.Background(), src, "bad.bin")
	if err == nil {
		t.Fatal("expected error from failing decompressor, got nil")
	}
	if !strings.Contains(err.Error(), "synthetic decompress failure") {
		t.Errorf("error = %v, want containing 'synthetic decompress failure'", err)
	}
}

func TestReader_InvalidateEvictsFromCache(t *testing.T) {
	cfs := &countingFS{fs: embedSub(t), opens: make(map[string]int)}
	src := cfsread.Source{ID: "test", FS: cfs}
	r := cfsread.New(cfsread.Options{})

	if _, err := r.Read(context.Background(), src, "hello.txt"); err != nil {
		t.Fatalf("first Read: %v", err)
	}
	r.Invalidate("test", "hello.txt")
	if _, err := r.Read(context.Background(), src, "hello.txt"); err != nil {
		t.Fatalf("second Read: %v", err)
	}

	if got := cfs.openCount("hello.txt"); got != 2 {
		t.Errorf("Open called %d times, want 2", got)
	}
}

func TestReader_InvalidateFSRemovesAllEntriesForSource(t *testing.T) {
	memFS := fstest.MapFS{
		"a.txt": &fstest.MapFile{Data: []byte("aaa")},
		"b.txt": &fstest.MapFile{Data: []byte("bbb")},
	}
	cfs := &countingFS{fs: memFS, opens: make(map[string]int)}
	src := cfsread.Source{ID: "test", FS: cfs}
	r := cfsread.New(cfsread.Options{})

	mustRead(context.Background(), t, r, src, "a.txt")
	mustRead(context.Background(), t, r, src, "b.txt")

	r.InvalidateFS("test")

	mustRead(context.Background(), t, r, src, "a.txt")
	mustRead(context.Background(), t, r, src, "b.txt")

	if got := cfs.openCount("a.txt"); got != 2 {
		t.Errorf("a.txt Open called %d times, want 2", got)
	}
	if got := cfs.openCount("b.txt"); got != 2 {
		t.Errorf("b.txt Open called %d times, want 2", got)
	}
}

func TestReader_MetricsCacheHitAndMiss(t *testing.T) {
	memFS := fstest.MapFS{
		"data.txt": &fstest.MapFile{Data: []byte("hello")},
	}
	mm := &mockMetrics{}
	r := cfsread.New(cfsread.Options{Metrics: mm})
	src := cfsread.Source{ID: "test", FS: memFS}

	mustRead(context.Background(), t, r, src, "data.txt") // miss
	mustRead(context.Background(), t, r, src, "data.txt") // hit

	mm.Lock()
	if mm.misses != 1 {
		t.Errorf("misses = %d, want 1", mm.misses)
	}
	if mm.hits != 1 {
		t.Errorf("hits = %d, want 1", mm.hits)
	}
	mm.Unlock()
}

func TestReader_MetricsDecompress(t *testing.T) {
	plain := []byte("hello world from lz4")
	compressed := lz4Compress(t, plain)

	reg := decompress.NewRegistry()
	if err := reg.Register(lz4.New()); err != nil {
		t.Fatalf("register lz4: %v", err)
	}

	memFS := fstest.MapFS{
		"test.lz4": &fstest.MapFile{Data: compressed},
	}
	mm := &mockMetrics{}
	r := cfsread.New(cfsread.Options{Registry: reg, Metrics: mm})
	src := cfsread.Source{ID: "test", FS: memFS}

	data, err := r.Read(context.Background(), src, "test.lz4")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !bytes.Equal(data, plain) {
		t.Errorf("got %q, want %q", data, plain)
	}

	mm.Lock()
	if len(mm.decompress) != 1 {
		t.Fatalf("decompress records = %d, want 1", len(mm.decompress))
	}
	rec := mm.decompress[0]
	if rec.name != "lz4" {
		t.Errorf("name = %q, want %q", rec.name, "lz4")
	}
	if rec.inBytes != int64(len(compressed)) {
		t.Errorf("inBytes = %d, want %d", rec.inBytes, len(compressed))
	}
	if rec.outBytes != int64(len(plain)) {
		t.Errorf("outBytes = %d, want %d", rec.outBytes, len(plain))
	}
	mm.Unlock()
}

func TestReader_MetricsBypass(t *testing.T) {
	bigData := bytes.Repeat([]byte("y"), 50)
	memFS := fstest.MapFS{
		"big.txt": &fstest.MapFile{Data: bigData},
	}
	mm := &mockMetrics{}
	r := cfsread.New(cfsread.Options{
		MaxBytes: 5,
		Metrics:  mm,
	})
	src := cfsread.Source{ID: "test", FS: memFS}

	mustRead(context.Background(), t, r, src, "big.txt")

	mm.Lock()
	if mm.bypasses != 1 {
		t.Errorf("bypasses = %d, want 1", mm.bypasses)
	}
	if mm.hits != 0 {
		t.Errorf("hits = %d, want 0", mm.hits)
	}
	mm.Unlock()
}

func TestReader_MetricsEviction(t *testing.T) {
	memFS := fstest.MapFS{
		"a.txt": &fstest.MapFile{Data: []byte("aaa")},
		"b.txt": &fstest.MapFile{Data: []byte("bbb")},
	}
	mm := &mockMetrics{}
	r := cfsread.New(cfsread.Options{
		MaxEntries: 1,
		Metrics:    mm,
	})
	src := cfsread.Source{ID: "test", FS: memFS}

	mustRead(context.Background(), t, r, src, "a.txt")
	mustRead(context.Background(), t, r, src, "b.txt") // evicts a.txt

	mm.Lock()
	if len(mm.evictions) == 0 {
		t.Fatal("expected at least one eviction")
	}
	if mm.evictions[0] != cfsread.EvictionCount {
		t.Errorf("eviction reason = %v, want %v", mm.evictions[0], cfsread.EvictionCount)
	}
	mm.Unlock()
}

func TestReader_CloseIdempotent(_ *testing.T) {
	r := cfsread.New(cfsread.Options{})
	_ = r.Close()
	_ = r.Close() // must not panic
}

func TestReader_ReadAfterCloseReturnsError(t *testing.T) {
	r := cfsread.New(cfsread.Options{})
	_ = r.Close()

	src := cfsread.Source{ID: "test", FS: embedSub(t)}
	_, err := r.Read(context.Background(), src, "hello.txt")
	if err == nil {
		t.Fatal("expected error after Close, got nil")
	}
	if !errors.Is(err, cfsread.ErrReaderClosed) {
		t.Errorf("error = %v, want errors.Is(ErrReaderClosed)", err)
	}
}

// ---------------------------------------------------------------------------
// Benchmarks
// ---------------------------------------------------------------------------

func TestReader_EmptySourceIDErrors(t *testing.T) {
	r := cfsread.New(cfsread.Options{})
	src := cfsread.Source{ID: "", FS: embedSub(t)}
	_, err := r.Read(context.Background(), src, "hello.txt")
	if err == nil {
		t.Fatal("expected error for empty source ID, got nil")
	}
	if !errors.Is(err, cfsread.ErrEmptySourceID) {
		t.Errorf("error = %v, want errors.Is(ErrEmptySourceID)", err)
	}
	if !errors.Is(err, cfsread.ErrInvalidSource) {
		t.Errorf("error = %v, want errors.Is(ErrInvalidSource)", err)
	}
}

func TestReader_NilFSPanicsPrevented(t *testing.T) {
	r := cfsread.New(cfsread.Options{})
	src := cfsread.Source{ID: "test", FS: nil}
	_, err := r.Read(context.Background(), src, "hello.txt")
	if err == nil {
		t.Fatal("expected error for nil FS, got nil")
	}
	if !errors.Is(err, cfsread.ErrNilSourceFS) {
		t.Errorf("error = %v, want errors.Is(ErrNilSourceFS)", err)
	}
	if !errors.Is(err, cfsread.ErrInvalidSource) {
		t.Errorf("error = %v, want errors.Is(ErrInvalidSource)", err)
	}
}

func TestReader_NilFSDoesNotPanic(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Read with nil FS panicked: %v", r)
		}
	}()
	r := cfsread.New(cfsread.Options{})
	src := cfsread.Source{ID: "test", FS: nil}
	_, _ = r.Read(context.Background(), src, "hello.txt")
}

func BenchmarkReader_CacheHitZeroAllocs(b *testing.B) {
	sub, err := fs.Sub(embedded, "testdata")
	if err != nil {
		b.Fatalf("fs.Sub: %v", err)
	}
	src := cfsread.Source{ID: "bench", FS: sub}
	r := cfsread.New(cfsread.Options{})

	// Pre-warm the cache.
	if _, err := r.Read(context.Background(), src, "hello.txt"); err != nil {
		b.Fatalf("warm-up Read: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.Read(context.Background(), src, "hello.txt"); err != nil {
			b.Fatalf("Read: %v", err)
		}
	}
}
