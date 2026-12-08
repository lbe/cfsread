# Architecture

## Package layout

```
github.com/lbe/cfsread
├── cfsread (root)          # Reader, Source, Options, observability
├── decompress/             # Decompressor interface and Registry
│   ├── lz4/                # LZ4 frame-format plugin
│   └── zstd/               # Opt-in Zstandard frame-format plugin
├── cmd/
│   ├── assetbench/         # Optional benchmark runner for pinned corpora
│   ├── cfsread-compress/   # Asset compressor for LZ4 or Zstd
│   └── cfsread-lz4/        # Deprecated LZ4-only asset compressor
├── internal/
│   ├── assetcompress/      # Shared walk and in-place replacement for the commands
│   ├── cache/              # Bounded LRU cache
│   └── leakcheck/          # Test-only goroutine leak detection
└── magefiles/              # Mage development tasks
```

Downstream modules can import the library packages outside `internal/`. The `cmd/` packages are commands. The root package and `decompress/lz4` do not import the Zstandard dependency. Only programs that import `decompress/zstd` or build `cmd/cfsread-compress` link it.

---

## Data flow

The following diagram shows what happens when `Reader.Read` is called:

```mermaid
flowchart TD
    A["Read(ctx, src, name)"] --> B{Reader closed?}
    B -- yes --> ERR1["return ErrReaderClosed"]
    B -- no --> C{ctx cancelled?}
    C -- yes --> ERR2["return ctx.Err()"]
    C -- no --> D{Validate source}
    D -- "empty ID" --> ERR3["return ErrEmptySourceID"]
    D -- "nil FS" --> ERR4["return ErrNilSourceFS"]
    D -- ok --> E{Cache hit?}

    E -- yes --> F["return cached bytes<br/>(0 allocs)"]
    E -- no --> G{Singleflight:<br/>in-flight for this key?}

    G -- "another goroutine is loading" --> H["Wait for result"]
    G -- "first caller" --> I["loadAndCache()"]

    I --> J["Open file from src.FS"]
    J --> K["Read into buffer<br/>(prealloc via Stat)"]
    K --> L{ctx cancelled?}
    L -- yes --> ERR5["return ctx.Err()"]
    L -- no --> M{Magic match?}

    M -- yes --> N["Decompress(raw)"]
    N --> O{Decompress ok?}
    O -- no --> ERR6["return wrapped error"]
    O -- yes --> P{Exceeds MaxBytes?}

    M -- no --> P
    P -- yes --> Q["return raw<br/>(bypass cache)"]
    P -- no --> R["Cache.Put(key, raw)"]
    R --> S["return raw"]

    H --> T{Other goroutine<br/>succeeded?}
    T -- yes --> U["return shared result"]
    T -- no --> ERR7["return shared error"]
```

---

## Component responsibilities

### Root package (`cfsread`)

The root package holds the public API:

- `Reader` is the entry point. It runs cache lookups, singleflight coalescing, decompressor dispatch, and the metrics and logger calls.
- `Source` pairs an `fs.FS` with a cache namespace ID. Construct it directly or with `NewRootSource`.
- `Options` sets the cache bounds, decompressor registry, metrics, and logger.
- `Metrics` and `Logger` are observation interfaces with no-op defaults.
- `EvictionReason` says why a cache entry was removed.
- The sentinel errors are `ErrReaderClosed`, `ErrInvalidSource`, `ErrEmptySourceID`, and `ErrNilSourceFS`.

The `Reader` starts no background goroutines. All work runs on the caller's goroutine, or on the goroutine that runs the singleflight callback.

### `decompress`

Defines the plugin interface and the magic-byte dispatch registry.

```mermaid
classDiagram
    class Decompressor {
        <<interface>>
        +Name() string
        +Magic() [][]byte
        +Decompress(dst, src []byte) ([]byte, error)
    }

    class Registry {
        -mu: sync.RWMutex
        -entries: []magicEntry
        -maxMagic: int
        +NewRegistry() *Registry
        +Register(d Decompressor) error
        +Match(head []byte) Decompressor
        +MaxMagicLen() int
    }

    class magicEntry {
        prefix: []byte
        dec: Decompressor
    }

    Registry --> magicEntry : stores
    magicEntry --> Decompressor : references

    note for Registry "Entries sorted by descending magic length. First match = longest match."
```

`Register` validates each decompressor:

- It rejects a nil `Decompressor`.
- It rejects a `Magic()` result with no entries.
- It rejects an empty byte slice within `Magic()`.
- It rejects a magic sequence that is already registered and returns `ErrDuplicateMagic`.
- It copies all magic bytes, so later changes to the caller's slices have no effect.

`Match` inspects the first `MaxMagicLen` bytes of a file. Entries are sorted by descending magic length, so the first `HasPrefix` match is the longest one.

### `decompress/lz4`

The LZ4 frame-format plugin. It implements `Decompressor` with [`github.com/pierrec/lz4/v4`](https://github.com/pierrec/lz4). When the caller passes a `dst` with enough capacity, the plugin reuses it. When the caller passes no capacity and the first frame declares a content size of at most 8 MiB, the plugin reads the frame header and then allocates that size. Otherwise it allocates four times the compressed size. Frames without a content size still decode.

### `decompress/zstd`

The opt-in Zstandard frame-format plugin. It uses [`github.com/klauspost/compress/zstd`](https://pkg.go.dev/github.com/klauspost/compress/zstd). `zstd.New` builds one decoder that all calls share. The caller that registers the plugin owns it and calls `Close` after the last read.

- Detection requires the standard frame prefix `28 B5 2F FD`. A file that starts with a skippable frame is returned unchanged.
- `Options` sets the decoded-size limit (default 64 MiB), the frame window limit (default 64 MiB, and at most the decoded-size limit), and the number of decoder slots (default the smaller of four and `GOMAXPROCS` when `New` runs).
- `Decompress` holds a read lock and `Close` takes the write lock. `Close` waits for running decodes and can be called more than once. Later calls return `ErrClosed`.
- A call that finds every slot busy waits for one. The `Decompressor` interface has no context, so the wait cannot be cancelled.
- For concatenated frames without declared content sizes, the library checks the total after each frame. Peak output can reach about twice the limit before the decoder rejects the file.

### `cmd/cfsread-compress` and `cmd/cfsread-lz4`

Both commands rewrite assets in place before an application embeds them. `cfsread-compress` selects LZ4 or Zstd with `-codec` and the compression effort with `-level`, and checks both flags before it reads any file. LZ4 output records the content size. Zstd output skips inputs larger than `zstd.DefaultMaxDecodedBytes`. The deprecated `cfsread-lz4` writes LZ4 frames with its original settings and no content size.

### `internal/assetcompress`

The walk and file replacement shared by both commands. `Run` walks a directory without following symlinks and processes regular files only. It skips empty files, files with a known compressed prefix, and files that would not shrink. Each replacement writes a temporary file in the same directory, copies the permissions, and renames it over the original. The first error stops the walk and leaves files already replaced in place. Each command passes its own encoder.

### `internal/cache`

Bounded LRU cache keyed by `(FSName, Path)`. Only `Reader` uses it.

```mermaid
flowchart LR
    subgraph "LRU Cache"
        direction TB
        DLL["doubly-linked list<br/>(recency order)"]
        MAP["map[Key]*list.Element"]
        SWEEP["sweep cursor<br/>(advances on Put)"]
    end

    GET["Get(key)"] --> MAP
    MAP -- "found" --> DLL
    DLL --> PROMOTE["MoveToFront"]
    MAP -- "not found" --> MISS["return nil"]

    PUT["Put(key, value)"] --> UPSERT["upsert in map + list"]
    UPSERT --> SWEEP
    SWEEP --> |"expired?"| EVICT1["evict (idle)"]
    UPSERT --> COUNT{"> MaxItems?"}
    COUNT -- yes --> EVICT2["evict tail (count)"]
    COUNT -- no --> SIZE{"> MaxBytes?"}
    SIZE -- yes --> EVICT3["evict tail (size)"]
```

`Put` evicts in this order:

1. The lazy sweep advances a cursor from the tail and drops up to `min(8, len/16+1)` expired entries.
2. Count eviction removes the LRU tail while `Len > MaxItems`.
3. Size eviction removes the LRU tail while `Bytes > MaxBytes`.

`Get` evicts a requested entry that has exceeded `MaxAge` and returns a miss.

A `sync.Mutex` protects the cache. It starts no background goroutines.

### `internal/leakcheck`

A test helper. `Check(m *testing.M) int` runs a test suite and then inspects the `runtime/pprof` `goroutineleak` profile. The root, `decompress`, `decompress/lz4`, and `internal/cache` packages call it from `TestMain`.

---

## Concurrency model

```mermaid
sequenceDiagram
    participant G1 as Goroutine 1
    participant G2 as Goroutine 2
    participant G3 as Goroutine 3
    participant SF as singleflight.Group
    participant LRU as cache.LRU
    participant FS as fs.FS
    participant DEC as Decompressor

    G1->>LRU: Get("app", "data.lz4")
    LRU-->>G1: miss
    G1->>SF: Do("app\x00data.lz4", loadAndCache)
    Note over G1,SF: G1 is the first caller and runs the callback

    G2->>LRU: Get("app", "data.lz4")
    LRU-->>G2: miss
    G2->>SF: Do("app\x00data.lz4")
    Note over G2,SF: G2 blocks while the same key is in flight

    G3->>LRU: Get("app", "data.lz4")
    LRU-->>G3: miss
    G3->>SF: Do("app\x00data.lz4")
    Note over G3,SF: G3 also blocks

    Note over G1,FS: Only G1 performs I/O
    G1->>FS: Open("data.lz4")
    G1->>FS: ReadAll
    G1->>DEC: Match, then Decompress
    G1->>LRU: Put(key, decompressed)
    G1-->>SF: return bytes

    SF-->>G1: bytes
    SF-->>G2: bytes (shared result)
    SF-->>G3: bytes (shared result)
```

Properties:

- The singleflight key is `sourceID + "\x00" + path`. `Read` rejects an empty source ID, so a key always has a non-empty prefix before the separator.
- Sources with different IDs have separate cache namespaces and separate singleflight keys.
- All concurrent readers of the same `(source, path)` share one in-flight operation.

---

## Cache key design

```go
type Key struct {
    FSName string  // Source.ID, the cache namespace
    Path   string  // file path within the fs.FS
}
```

Two sources can serve the same file path without colliding in the cache. Each filesystem has its own cache entries and can be invalidated on its own.

---

## Error architecture

Errors use sentinel values with `errors.Is` support:

```mermaid
flowchart TD
    subgraph "Reader validation errors"
        EC["ErrReaderClosed"]
        IS["ErrInvalidSource"]
        IS --> EID["ErrEmptySourceID"]
        IS --> NFS["ErrNilSourceFS"]
    end

    subgraph "Registry validation errors"
        EN["ErrNilDecompressor"]
        EM["ErrNoMagic"]
        EE["ErrEmptyMagic"]
        ED["ErrDuplicateMagic<br/>(wrapped with details)"]
    end
```

- A source validation error from `Read` wraps both `ErrInvalidSource` and the specific cause, `ErrEmptySourceID` or `ErrNilSourceFS`. `errors.Is` matches either sentinel.
- `ErrDuplicateMagic` is wrapped with `fmt.Errorf("%w: ...")` to preserve `errors.Is` while including the conflicting magic bytes and decompressor name.
