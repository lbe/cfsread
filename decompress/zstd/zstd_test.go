package zstd_test

import (
	"bytes"
	"errors"
	"os"
	"sync"
	"testing"

	zstdpkg "github.com/klauspost/compress/zstd"

	zstd "github.com/lbe/cfsread/decompress/zstd"
)

func newDecoder(t *testing.T, opts zstd.Options) *zstd.Decompressor {
	t.Helper()
	dec, err := zstd.New(opts)
	if err != nil {
		t.Fatalf("zstd.New(%+v): %v", opts, err)
	}
	t.Cleanup(dec.Close)
	return dec
}

func TestReferenceFrame(t *testing.T) {
	frame, err := os.ReadFile("testdata/reference.zst")
	if err != nil {
		t.Fatal(err)
	}
	dec := newDecoder(t, zstd.Options{})
	dst := make([]byte, 8, 128)
	got, err := dec.Decompress(dst, frame)
	if err != nil {
		t.Fatalf("Decompress(reference frame): %v", err)
	}
	if want := "cfsread Zstandard interoperability fixture\n"; string(got) != want {
		t.Errorf("Decompress(reference frame) = %q, want %q", got, want)
	}
	if len(got) > 0 && &got[0] != &dst[0] {
		t.Error("Decompress(reference frame) allocated despite sufficient destination capacity")
	}
}

func TestDecompressFrames(t *testing.T) {
	enc, err := zstdpkg.NewWriter(nil, zstdpkg.WithZeroFrames(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := enc.Close(); err != nil {
			t.Error(err)
		}
	})
	valid := enc.EncodeAll([]byte("valid payload"), nil)
	tests := []struct {
		name    string
		frame   []byte
		wantErr bool
	}{
		{name: "empty frame", frame: enc.EncodeAll(nil, nil)},
		{name: "truncated frame", frame: valid[:len(valid)-1], wantErr: true},
		{name: "corrupt frame", frame: []byte("corrupt input"), wantErr: true},
	}
	dec := newDecoder(t, zstd.Options{})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := dec.Decompress(nil, tt.frame)
			if (err != nil) != tt.wantErr || len(got) != 0 {
				t.Errorf("Decompress(%s) = (%q, %v), want empty output and error presence %t", tt.name, got, err, tt.wantErr)
			}
		})
	}
}

func TestDecodeLimits(t *testing.T) {
	const limit = 4 << 10
	dec := newDecoder(t, zstd.Options{MaxDecodedBytes: limit})
	enc, err := zstdpkg.NewWriter(nil, zstdpkg.WithSingleSegment(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := enc.Close(); err != nil {
			t.Error(err)
		}
	})
	plain := bytes.Repeat([]byte("a"), limit+1)
	got, err := dec.Decompress(nil, enc.EncodeAll(plain[:limit], nil))
	if err != nil || !bytes.Equal(got, plain[:limit]) {
		t.Errorf("Decompress(%d bytes) = %d bytes, %v, want exact output at limit", limit, len(got), err)
	}
	got, err = dec.Decompress(nil, enc.EncodeAll(plain, nil))
	if got != nil || !errors.Is(err, zstdpkg.ErrDecoderSizeExceeded) {
		t.Errorf("Decompress(%d bytes) = %d bytes, %v, want size limit error", len(plain), len(got), err)
	}

	windowLimited := newDecoder(t, zstd.Options{MaxDecodedBytes: 2 * limit, MaxWindowBytes: 1 << 10})
	got, err = windowLimited.Decompress(nil, enc.EncodeAll(plain[:limit], nil))
	if got != nil || !errors.Is(err, zstdpkg.ErrWindowSizeExceeded) {
		t.Errorf("Decompress(%d-byte window) = %d bytes, %v, want window limit error", limit, len(got), err)
	}
}

func TestConcatenatedFramesWithoutContentSizes(t *testing.T) {
	var compressed bytes.Buffer
	enc, err := zstdpkg.NewWriter(&compressed, zstdpkg.WithWindowSize(1<<10), zstdpkg.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	const payloadSize = 1 << 10
	if _, err := enc.Write(bytes.Repeat([]byte("a"), payloadSize)); err != nil {
		t.Fatal(err)
	}
	if err := enc.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	var header zstdpkg.Header
	if err := header.Decode(compressed.Bytes()); err != nil || header.HasFCS {
		t.Fatalf("streamed frame has a content size or invalid header: %+v, %v", header, err)
	}
	frames := bytes.Repeat(compressed.Bytes(), 2)
	dec := newDecoder(t, zstd.Options{MaxDecodedBytes: 2*payloadSize - 1})
	got, err := dec.Decompress(nil, frames)
	if got != nil || !errors.Is(err, zstdpkg.ErrDecoderSizeExceeded) {
		t.Errorf("Decompress(concatenated frames) = %d bytes, %v, want size limit error", len(got), err)
	}
}

func TestConcurrentDecompressAndClose(t *testing.T) {
	frame, err := os.ReadFile("testdata/reference.zst")
	if err != nil {
		t.Fatal(err)
	}
	dec := newDecoder(t, zstd.Options{Concurrency: 2})
	const want = "cfsread Zstandard interoperability fixture\n"
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			got, err := dec.Decompress(nil, frame)
			if err != nil || string(got) != want {
				t.Errorf("Decompress(reference frame) = %q, %v, want %q and nil", got, err, want)
			}
		})
	}
	wg.Wait()

	start := make(chan struct{})
	for range 8 {
		wg.Go(func() {
			<-start
			got, err := dec.Decompress(nil, frame)
			if errors.Is(err, zstd.ErrClosed) && got == nil {
				return
			}
			if err != nil || string(got) != want {
				t.Errorf("Decompress(concurrent Close) = %q, %v, want %q or ErrClosed", got, err, want)
			}
		})
	}
	close(start)
	dec.Close()
	wg.Wait()
	got, err := dec.Decompress(nil, frame)
	if got != nil || !errors.Is(err, zstd.ErrClosed) {
		t.Errorf("Decompress(after Close) = %q, %v, want nil and ErrClosed", got, err)
	}
}
