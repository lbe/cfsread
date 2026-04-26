package cfsread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lbe/cfsread/decompress"
	"github.com/lbe/cfsread/internal/cache"
	"golang.org/x/sync/singleflight"
)

// Sentinel errors returned by Reader methods.
var (
	// ErrReaderClosed is returned by Read after Close has been called.
	ErrReaderClosed = errors.New("cfsread: reader closed")
	// ErrInvalidSource is returned by Read when the Source is not usable.
	ErrInvalidSource = errors.New("cfsread: invalid source")
	// ErrEmptySourceID is returned by Read when Source.ID is empty.
	ErrEmptySourceID = errors.New("cfsread: empty source id")
	// ErrNilSourceFS is returned by Read when Source.FS is nil.
	ErrNilSourceFS = errors.New("cfsread: nil source fs")
)

// Reader reads files from filesystem sources with magic-dispatch decompression,
// an LRU byte cache, and singleflight coalescing for concurrent reads.
type Reader struct {
	cache    *cache.LRU
	registry *decompress.Registry
	group    singleflight.Group
	metrics  Metrics
	logger   Logger
	maxBytes int64
	closed   atomic.Bool
}

// Options configures a Reader.
type Options struct {
	// MaxBytes sets the per-entry byte limit; entries larger than this bypass
	// the cache. Zero means unlimited.
	MaxBytes int64
	// MaxEntries caps the number of cached items. Zero means unlimited.
	MaxEntries int
	// MaxIdleAge evicts entries idle longer than this duration. Zero means no
	// idle eviction.
	MaxIdleAge time.Duration
	// Registry supplies decompressors. A new empty registry is used if nil.
	Registry *decompress.Registry
	// Metrics receives cache and decompression observations. NopMetrics is
	// used if nil.
	Metrics Metrics
	// Logger receives debug/info messages. NopLogger is used if nil.
	Logger Logger
}

// New creates a Reader with the given options.
func New(opts Options) *Reader {
	reg := opts.Registry
	if reg == nil {
		reg = decompress.NewRegistry()
	}
	m := opts.Metrics
	if m == nil {
		m = NopMetrics{}
	}
	l := opts.Logger
	if l == nil {
		l = NopLogger{}
	}
	r := &Reader{
		cache: cache.New(cache.Config{
			MaxBytes: opts.MaxBytes,
			MaxItems: opts.MaxEntries,
			MaxAge:   opts.MaxIdleAge,
			OnEvict: func(reason cache.EvictionReason) {
				m.IncEviction(mapCacheEvictionReason(reason))
			},
		}),
		registry: reg,
		metrics:  m,
		logger:   l,
		maxBytes: opts.MaxBytes,
	}
	return r
}

// mapCacheEvictionReason converts an internal cache eviction reason to the
// public EvictionReason type.
func mapCacheEvictionReason(r cache.EvictionReason) EvictionReason {
	switch r {
	case cache.EvictionSize:
		return EvictionSize
	case cache.EvictionCount:
		return EvictionCount
	case cache.EvictionIdle:
		return EvictionIdle
	case cache.EvictionManual:
		return EvictionManual
	default:
		return EvictionManual
	}
}

// singleflightKey builds a collision-free key from source ID and path.
func singleflightKey(srcID, path string) string {
	var b strings.Builder
	b.Grow(len(srcID) + 1 + len(path))
	b.WriteString(srcID)
	b.WriteByte(0)
	b.WriteString(path)
	return b.String()
}

// Read returns the (possibly decompressed) contents of name within src.
// The returned byte slice is owned by the cache and must not be mutated.
//
// On cache hit, the slice is returned directly with zero allocations.
// On cache miss, the file is opened, read, optionally decompressed via
// magic-byte dispatch, and stored in the cache before being returned.
// Concurrent reads of the same (src.ID, name) are coalesced via singleflight
// so only one goroutine performs I/O.
//
// Returns an error if the Reader is closed, the context is cancelled, the
// file cannot be opened, or decompression fails.
func (r *Reader) Read(ctx context.Context, src Source, name string) ([]byte, error) {
	if r.closed.Load() {
		return nil, ErrReaderClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if src.ID == "" {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSource, ErrEmptySourceID)
	}
	if src.FS == nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSource, ErrNilSourceFS)
	}

	key := cache.Key{FSName: src.ID, Path: name}
	if v, ok := r.cache.Get(key); ok {
		r.metrics.IncCacheHit()
		return v, nil
	}

	sfKey := singleflightKey(src.ID, name)
	v, err, _ := r.group.Do(sfKey, func() (any, error) {
		return r.loadAndCache(ctx, src, name, key)
	})
	if err != nil {
		return nil, err
	}
	return v.([]byte), nil
}

func (r *Reader) loadAndCache(ctx context.Context, src Source, name string, key cache.Key) ([]byte, error) {
	// loadAndCache performs the cache-miss path: open, read, decompress, store.
	// It is called inside a singleflight.Do callback, so only one goroutine
	// executes this for a given (src.ID, name) at a time.
	r.metrics.IncCacheMiss()
	start := time.Now()
	defer func() { r.metrics.ObserveRead(time.Since(start)) }()

	f, err := src.FS.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var buf bytes.Buffer
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		buf.Grow(int(st.Size()))
	}
	if _, err := buf.ReadFrom(f); err != nil {
		return nil, err
	}
	raw := buf.Bytes()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	head := raw
	if n := r.registry.MaxMagicLen(); n > 0 && len(head) > n {
		head = head[:n]
	}
	if dec := r.registry.Match(head); dec != nil {
		decStart := time.Now()
		out, err := dec.Decompress(nil, raw)
		if err != nil {
			return nil, fmt.Errorf("cfsread: %s decompress %q: %w", dec.Name(), name, err)
		}
		r.metrics.ObserveDecompress(dec.Name(), int64(len(raw)), int64(len(out)), time.Since(decStart))
		r.logger.Debugf("cfsread: decompressed %q with %s (%d → %d bytes)", name, dec.Name(), len(raw), len(out))
		raw = out
	}

	if r.maxBytes > 0 && int64(len(raw)) > r.maxBytes {
		r.metrics.IncCacheBypass()
		return raw, nil
	}

	r.cache.Put(key, raw)
	return raw, nil
}

// Invalidate removes a single cached entry identified by fsName (the
// Source.ID) and path. Does nothing if the entry does not exist.
func (r *Reader) Invalidate(fsName, path string) {
	r.cache.Invalidate(cache.Key{FSName: fsName, Path: path})
}

// InvalidateFS removes all cached entries whose Source.ID matches fsName.
// Use this when an entire filesystem's contents have been refreshed.
func (r *Reader) InvalidateFS(fsName string) {
	r.cache.InvalidatePrefix(fsName)
}

// Close marks the reader as closed. Subsequent Read calls return an error.
// It is safe to call Close more than once.
func (r *Reader) Close() error {
	r.closed.Store(true)
	return nil
}
