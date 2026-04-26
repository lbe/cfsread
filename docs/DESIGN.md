# Package Design: fsread (Revised)

## Package Layout

```text
fsread/
├── fsread.go           // Reader, Options, public API
├── cache.go            // LRU cache (size+count+idle-age eviction)
├── singleflight.go     // wrapper over x/sync/singleflight
├── sniff.go            // magic-byte dispatch
├── decompressor.go     // Decompressor interface + Registry
├── metrics.go          // Metrics, Hooks, Logger interfaces
└── plugin/
    └── lz4/
        └── lz4.go      // lz4 Decompressor implementation
```

## Core Interfaces

### Decompressor

```go
type Decompressor interface {
    Name() string
    Magic() [][]byte
    Decompress(w io.Writer, r io.Reader) error
}
```

### Registry

```go
type Registry struct { /* ... */ }

func NewRegistry() *Registry
func (r *Registry) Register(d Decompressor) error  // errors on magic conflict
func (r *Registry) Match(prefix []byte) Decompressor
func (r *Registry) MaxMagicLen() int
```

### Cache

```go
type Cache interface {
    Get(key Key) ([]byte, bool)        // updates last-access on hit
    Put(key Key, val []byte, meta SourceMeta)
    Invalidate(key Key)
    InvalidatePrefix(fsName string)    // drop all entries for a named FS
    Stats() CacheStats
}

type Key struct {
    FSName string
    Path   string
}

type SourceMeta struct {
    Size      int64
    ModTime   time.Time
    Mutable   bool
    StatedAt  time.Time   // when we last stat-validated
}
```

### Reader (public API)

```go
type Reader struct { /* ... */ }

func New(opts Options) (*Reader, error)

// Read returns decompressed bytes (or raw bytes if uncompressed).
// fsName is the caller-supplied identity used in cache keys; it must
// be stable for a given fsys across the process lifetime.
func (r *Reader) Read(fsName string, fsys fs.FS, path string) ([]byte, error)

func (r *Reader) Invalidate(fsName, path string)
func (r *Reader) InvalidateFS(fsName string)
func (r *Reader) Stats() Stats
func (r *Reader) Close() error
```

Caller contract: the same fsName must always refer to the same logical filesystem. Reusing a name across different roots will produce stale reads — documented prominently.

### Options

```go
type Options struct {
    // Cache sizing. Zero disables that dimension.
    MaxBytes   int64         // total decompressed payload bytes
    MaxEntries int           // max number of cached files
    MaxIdleAge time.Duration // evict if not accessed within this window

    // How long a stat result is trusted before re-stat-ing a mutable FS.
    // Default: 500 * time.Second. Set to 0 to stat on every hit.
    StatTTL time.Duration

    // Mark specific named filesystems as immutable (skip stat entirely).
    // embed.FS instances should typically be listed here.
    ImmutableFS []string

    // Decompressors. If nil, passthrough only.
    Registry *Registry

    // Observability
    Metrics Metrics
    Hooks   Hooks
    Logger  Logger
}

const DefaultStatTTL = 500 * time.Second
```

## Read Flow (revised)

```text
Read(fsName, fsys, path)
  │
  ├─► key = {fsName, path}
  │
  ├─► Cache.Get(key)        // touches last-access on hit
  │     ├─ hit + fsName immutable          → return         [HIT]
  │     ├─ hit + now - meta.StatedAt < TTL → return         [HIT]
  │     ├─ hit + stat matches meta         → refresh StatedAt; return [HIT]
  │     └─ hit + stale (size/mtime differ) → Invalidate; fall through
  │
  ├─► singleflight.Do(key):
  │     ├─ open + stat
  │     ├─ peek N bytes (N = registry.MaxMagicLen)
  │     ├─ decompressor = registry.Match(prefix)
  │     ├─ stream-decompress, or ReadAll if no match
  │     ├─ if len(out) > MaxBytes: skip Put; return         [BYPASS]
  │     ├─ Cache.Put(key, out, meta{StatedAt: now})
  │     └─ return out
```

## LRU Cache: Idle-Age Eviction

Each entry tracks lastAccess, updated on every Get. The list is ordered by recency of access (front = most recent), so MaxIdleAge eviction = walk from the tail and stop at the first entry whose lastAccess is within the window.

```go
type entry struct {
    key        Key
    val        []byte
    meta       SourceMeta
    lastAccess time.Time
    size       int64
}
```

Eviction triggers (in order, on Put):

1. **Idle**: while tail.lastAccess < now - MaxIdleAge → evict tail.
2. **Count**: while entries > MaxEntries → evict tail.
3. **Bytes**: while bytes > MaxBytes → evict tail.

On Get: if hit and now - lastAccess > MaxIdleAge, treat as miss + evict (lazy expiry). Otherwise update lastAccess and move to front.

Background janitor: if MaxIdleAge > 0, a goroutine started by `New` walks the tail at an interval of min(MaxIdleAge/4, 60s). Stopped by `Close`.

All cache operations under a single `sync.Mutex`.

## Stat TTL Semantics

```text
on cache hit for mutable fs:
    age = now - meta.StatedAt
    if age < StatTTL:
        trust cache, return
    else:
        stat the file
        if size == meta.Size && mtime == meta.ModTime:
            meta.StatedAt = now    // extend trust window
            return cached bytes
        else:
            invalidate, fall through to fresh read
```

- StatTTL = 0 means stat on every hit (always-fresh mode).
- Immutable FSes ignore StatTTL entirely.

## Observability

Unchanged from prior design — Metrics, Hooks, Logger interfaces with nil-safe defaults. Added one counter:

```go
type Metrics interface {
    IncCacheHit()
    IncCacheMiss()
    IncCacheBypass()
    IncStatRevalidate()                      // new: TTL expired, restated
    IncEviction(reason EvictionReason)       // Size|Count|Idle|Stale|Manual
    ObserveDecompress(name string, in, out int64, d time.Duration)
    ObserveRead(d time.Duration)
}
```

## lz4 Plugin

Unchanged:

```go
package lz4

import (
    "io"

    "github.com/pierrec/lz4/v4"
)

var magic = []byte{0x04, 0x22, 0x4D, 0x18} // LZ4 frame magic, LE

type Decompressor struct{}

func New() *Decompressor                              { return &Decompressor{} }
func (Decompressor) Name() string                     { return "lz4" }
func (Decompressor) Magic() [][]byte                  { return [][]byte{magic} }
func (Decompressor) Decompress(w io.Writer, r io.Reader) error {
    _, err := io.Copy(w, lz4.NewReader(r))
    return err
}
```

## Example Usage

```go
//go:embed assets/*
var assets embed.FS

func main() {
    reg := fsread.NewRegistry()
    _ = reg.Register(lz4plugin.New())

    r, _ := fsread.New(fsread.Options{
        MaxBytes:    128 << 20,
        MaxEntries:  512,
        MaxIdleAge:  10 * time.Minute,
        StatTTL:     fsread.DefaultStatTTL, // 500s
        ImmutableFS: []string{"assets"},
        Registry:    reg,
    })
    defer r.Close()

    // Immutable: cache authoritative, no stat.
    cfg, _ := r.Read("assets", assets, "assets/config.json.lz4")

    // Mutable: stat-checked at most once per StatTTL.
    data, _ := r.Read("vardata", os.DirFS("/var/data"), "input.bin.lz4")

    _ = cfg; _ = data
}
```

## Caller Contracts (to document in package godoc)

- fsName must be a stable identifier for the logical filesystem; reusing a name across different roots causes stale reads.
- fsys passed for a given fsName must consistently address the same files.
- For mutable filesystems, writes performed outside this package within the StatTTL window will not be observed until the window elapses (or Invalidate is called explicitly).
- Files larger than MaxBytes are returned but not cached.
