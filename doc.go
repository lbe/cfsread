// Package cfsread provides a cached file reader with transparent decompression
// and singleflight coalescing for concurrent access.
//
// # Purpose
//
// cfsread reads files from filesystem sources (embed.FS, os.Root, fstest.MapFS,
// or any io/fs.FS), decompresses them based on magic-byte detection, and caches
// the results in a bounded LRU cache. It is designed for read-mostly workloads
// that read the same files repeatedly, such as static assets and templates.
//
// # Concurrency model
//
// All Reader methods are safe for concurrent use. A singleflight.Group
// coalesces concurrent reads of the same (source ID, path) pair. One goroutine
// opens, reads, and decompresses the file. The other callers wait for that
// goroutine and share its result.
//
// # Cache and eviction
//
// The cache is an LRU with three optional bounds:
//   - MaxBytes:   per-entry size limit; entries exceeding this bypass the cache.
//   - MaxEntries: maximum number of cached items.
//   - MaxIdleAge: maximum idle time for an entry before it becomes eligible for
//     eviction during the next access (lazy sweep).
//
// Evictions are reported through the Metrics interface.
//
// # Decompression plugins
//
// A codec implements the decompress.Decompressor interface (Name, Magic,
// Decompress) and is registered with a decompress.Registry. The registry
// matches leading magic bytes, and the longest match wins. The
// github.com/lbe/cfsread/decompress/lz4 package provides an LZ4 frame plugin.
// The github.com/lbe/cfsread/decompress/zstd package provides an opt-in
// Zstandard frame plugin. Programs that do not import it do not link the
// Zstandard dependency.
//
// # Context support
//
// Read accepts a context.Context. Read checks for cancellation before it
// starts and again after it reads the file into memory, before decompression.
// An already-cancelled context returns immediately. Read does not check the
// context while I/O or decompression runs, so that work runs to completion.
//
// # Cache invalidation
//
// Invalidate(fsName, path) removes one cached entry. InvalidateFS(fsName)
// removes all entries for a filesystem. Use them when the underlying files
// change.
package cfsread
