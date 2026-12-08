// Package zstd provides an opt-in Zstandard frame decoder for cfsread.
package zstd

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"

	zstdpkg "github.com/klauspost/compress/zstd"
)

// DefaultMaxDecodedBytes is the default limit on decoded bytes per file.
const DefaultMaxDecodedBytes = 64 << 20

// ErrClosed is returned when decoding is attempted after Close.
var ErrClosed = errors.New("zstd: decoder closed")

// Options configures a Decompressor. Zero-valued fields use their defaults.
type Options struct {
	// MaxDecodedBytes limits the total decoded output per file, including
	// concatenated frames. The default is DefaultMaxDecodedBytes.
	MaxDecodedBytes uint64
	// MaxWindowBytes limits the frame window. The default is 64 MiB.
	// The effective limit is at most MaxDecodedBytes.
	MaxWindowBytes uint64
	// Concurrency limits simultaneous decodes. The default is the smaller
	// of four and GOMAXPROCS at construction time.
	Concurrency int
}

// Decompressor decodes dictionary-free Zstandard frames and is safe for
// concurrent use. Construct it with New and release its resources with Close.
type Decompressor struct {
	mu      sync.RWMutex
	decoder *zstdpkg.Decoder
}

// New builds a Decompressor with the supplied options.
func New(opts Options) (*Decompressor, error) {
	if opts.MaxDecodedBytes == 0 {
		opts.MaxDecodedBytes = DefaultMaxDecodedBytes
	}
	if opts.MaxWindowBytes == 0 {
		opts.MaxWindowBytes = 64 << 20
	}
	if opts.Concurrency == 0 {
		opts.Concurrency = min(4, runtime.GOMAXPROCS(0))
	}
	if opts.MaxDecodedBytes < zstdpkg.MinWindowSize || opts.MaxDecodedBytes > math.MaxInt {
		return nil, fmt.Errorf("zstd: decoded-size limit must be between %d and %d bytes", zstdpkg.MinWindowSize, math.MaxInt)
	}

	decoder, err := zstdpkg.NewReader(nil,
		zstdpkg.WithDecoderConcurrency(opts.Concurrency),
		zstdpkg.WithDecoderLowmem(true),
		zstdpkg.WithDecoderMaxMemory(opts.MaxDecodedBytes),
		zstdpkg.WithDecoderMaxWindow(min(opts.MaxWindowBytes, opts.MaxDecodedBytes)),
	)
	if err != nil {
		return nil, fmt.Errorf("zstd: initialize decoder: %w", err)
	}
	return &Decompressor{decoder: decoder}, nil
}

// Name returns the codec name.
func (*Decompressor) Name() string { return "zstd" }

// Magic returns the standard Zstandard frame prefix.
func (*Decompressor) Magic() [][]byte { return [][]byte{{0x28, 0xB5, 0x2F, 0xFD}} }

// Decompress decodes src, reusing dst capacity when possible. The result may
// share memory with dst and never shares memory with the plugin's buffers. On
// failure Decompress returns nil, and dst may be partly overwritten.
//
// When every decoder slot is busy, Decompress waits for a free slot. The
// decompress.Decompressor interface has no context, so a waiting call cannot
// be cancelled.
func (d *Decompressor) Decompress(dst, src []byte) ([]byte, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.decoder == nil {
		return nil, ErrClosed
	}
	out, err := d.decoder.DecodeAll(src, dst[:0])
	if err != nil {
		return nil, fmt.Errorf("zstd: %w", err)
	}
	return out, nil
}

// Close waits for admitted decodes and releases the decoder's resources.
// It is safe to call Close more than once.
func (d *Decompressor) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.decoder != nil {
		d.decoder.Close()
		d.decoder = nil
	}
}
