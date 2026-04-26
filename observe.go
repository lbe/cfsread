package cfsread

import "time"

// Metrics records cache and decompression events. All methods must be safe
// for concurrent use. Implement this interface to observe cache behaviour
// for monitoring or alerting. Pass an instance via Options.Metrics; if nil,
// NopMetrics is used.
type Metrics interface {
	// IncCacheHit increments the counter for cache hits.
	IncCacheHit()
	// IncCacheMiss increments the counter for cache misses that trigger I/O.
	IncCacheMiss()
	// IncCacheBypass increments the counter for entries that skip the cache
	// because they exceed MaxBytes.
	IncCacheBypass()
	// IncEviction records an eviction with the given reason.
	IncEviction(reason EvictionReason)
	// ObserveDecompress records a completed decompression: the codec name,
	// compressed and decompressed sizes, and wall-clock duration.
	ObserveDecompress(name string, inBytes, outBytes int64, d time.Duration)
	// ObserveRead records the wall-clock duration of a full cache-miss read
	// (open + read + decompress + cache store).
	ObserveRead(d time.Duration)
}

// EvictionReason describes why a cache entry was removed.
type EvictionReason int

const (
	// EvictionSize indicates the entry exceeded the size limit.
	EvictionSize EvictionReason = iota
	// EvictionCount indicates the cache entry count limit was reached.
	EvictionCount
	// EvictionIdle indicates the entry was idle too long.
	EvictionIdle
	// EvictionManual indicates an explicit eviction.
	EvictionManual
)

// Logger outputs informational messages. Implement this interface to capture
// debug and info messages from the Reader. Pass an instance via Options.Logger;
// if nil, NopLogger is used.
type Logger interface {
	// Debugf logs a debug-level message with printf-style formatting.
	Debugf(format string, args ...any)
	// Infof logs an info-level message with printf-style formatting.
	Infof(format string, args ...any)
}

// NopMetrics is a no-op Metrics implementation.
type NopMetrics struct{}

// IncCacheHit increments the cache hit counter.
func (NopMetrics) IncCacheHit() {}

// IncCacheMiss increments the cache miss counter.
func (NopMetrics) IncCacheMiss() {}

// IncCacheBypass increments the cache bypass counter.
func (NopMetrics) IncCacheBypass() {}

// IncEviction increments the eviction counter for the given reason.
func (NopMetrics) IncEviction(EvictionReason) {}

// ObserveDecompress records a decompression observation.
func (NopMetrics) ObserveDecompress(string, int64, int64, time.Duration) {}

// ObserveRead records a read latency observation.
func (NopMetrics) ObserveRead(time.Duration) {}

// NopLogger is a no-op Logger implementation.
type NopLogger struct{}

// Debugf logs a debug-level message.
func (NopLogger) Debugf(string, ...any) {}

// Infof logs an info-level message.
func (NopLogger) Infof(string, ...any) {}
