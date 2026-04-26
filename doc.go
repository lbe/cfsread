// Package cfsread provides a cached file reader with transparent decompression
// and singleflight coalescing for concurrent access.
//
// # Purpose
//
// cfsread reads files from filesystem sources (embed.FS, os.Root, fstest.MapFS,
// or any io/fs.FS), transparently decompresses them based on magic-byte
// detection, and caches the results in a bounded LRU cache. It is designed for
// high-throughput read-mostly workloads where the same files are read
// repeatedly — for example, serving static assets or loading configuration
// templates.
//
// # Concurrency Model
//
// All Reader methods are safe for concurrent use. A singleflight.Group
// coalesces concurrent reads of the same (source ID, path) pair so that only
// one goroutine performs the underlying filesystem I/O and decompression;
// the rest wait for and share the result. This eliminates thundering-herd
// behaviour under load.
//
// # Cache and Eviction
//
// The cache is an LRU with three optional bounds:
//   - MaxBytes:   per-entry size limit; entries exceeding this bypass the cache.
//   - MaxEntries: maximum number of cached items.
//   - MaxIdleAge: maximum idle time for an entry before it becomes eligible for
//     eviction during the next access (lazy sweep).
//
// Evictions are reported through the Metrics interface.
//
// # Decompression Plugins
//
// Decompression is pluggable. A codec implements the decompress.Decompressor
// interface (Name, Magic, Decompress) and is registered via
// decompress.Registry. Matching is based on leading magic bytes; the longest
// match wins. An official LZ4 frame-format plugin is provided in the
// github.com/lbe/cfsread/decompress/lz4 sub-package.
//
// # Context Support
//
// The Read method accepts a context.Context. Cancellation is checked before
// work begins and again after the file has been read into memory (before
// decompression output is used). An already-cancelled context returns
// immediately. However, once I/O or decompression has started, the operation
// runs to completion even if the context is cancelled mid-flight.
//
// # Cache Invalidation
//
// Two invalidation methods are provided:
//   - Invalidate(fsName, path) removes a single cached entry.
//   - InvalidateFS(fsName) removes all entries for a given filesystem.
//
// Both are useful when the underlying files change externally and the cache
// must be selectively refreshed.
package cfsread
