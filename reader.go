package cfsread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"go.local/cfsread/decompress"
	internalcache "go.local/cfsread/internal/cache"
	"golang.org/x/sync/singleflight"
)

// Reader reads files from filesystem sources with magic-dispatch decompression,
// an LRU byte cache, and singleflight coalescing for concurrent reads.
type Reader struct {
	cache    *internalcache.LRU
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
		cache: internalcache.New(internalcache.Config{
			MaxBytes: opts.MaxBytes,
			MaxItems: opts.MaxEntries,
			MaxAge:   opts.MaxIdleAge,
			OnEvict: func(reason internalcache.EvictionReason) {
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
func mapCacheEvictionReason(r internalcache.EvictionReason) EvictionReason {
	switch r {
	case internalcache.EvictionSize:
		return EvictionSize
	case internalcache.EvictionCount:
		return EvictionCount
	case internalcache.EvictionIdle:
		return EvictionIdle
	case internalcache.EvictionManual:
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

// Read returns the content of name from src, using the cache and decompressing
// as needed. Concurrent reads of the same (src.ID, name) are coalesced via
// singleflight.
func (r *Reader) Read(ctx context.Context, src Source, name string) ([]byte, error) {
	if r.closed.Load() {
		return nil, errors.New("cfsread: reader closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	key := internalcache.Key{FSName: src.ID, Path: name}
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

func (r *Reader) loadAndCache(ctx context.Context, src Source, name string, key internalcache.Key) ([]byte, error) {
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

// Invalidate removes a single cached entry identified by fsName and path.
func (r *Reader) Invalidate(fsName, path string) {
	r.cache.Invalidate(internalcache.Key{FSName: fsName, Path: path})
}

// InvalidateFS removes all cached entries for the given filesystem name.
func (r *Reader) InvalidateFS(fsName string) {
	r.cache.InvalidatePrefix(fsName)
}

// Close marks the reader as closed. Subsequent Read calls return an error.
// It is safe to call Close more than once.
func (r *Reader) Close() error {
	r.closed.Store(true)
	return nil
}
