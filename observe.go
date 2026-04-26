package cfsread

import "time"

// Metrics records cache and decompression events. All methods must be safe
// for concurrent use.
type Metrics interface {
	IncCacheHit()
	IncCacheMiss()
	IncCacheBypass()
	IncEviction(reason EvictionReason)
	ObserveDecompress(name string, inBytes, outBytes int64, d time.Duration)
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

// Logger outputs informational messages.
type Logger interface {
	Debugf(format string, args ...any)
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
