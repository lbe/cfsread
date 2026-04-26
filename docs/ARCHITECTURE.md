# Architecture

## Package layout

```
github.com/lbe/cfsread
├── cfsread (root)          # Reader, Source, Options, observability
├── decompress/             # Decompressor interface + Registry
│   └── lz4/                # LZ4 frame-format plugin
└── internal/
    ├── cache/              # Bounded LRU cache
    └── leakcheck/          # Test-only goroutine leak detection
```

All packages except `internal/` are exported and usable by downstream consumers.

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

The root package is the public API surface. It owns:

- **`Reader`** — the primary entry point. Orchestrates cache lookups, singleflight coalescing, decompression dispatch, and observability hooks.
- **`Source`** — pairs an `fs.FS` with a cache namespace ID. Constructed directly or via `NewRootSource`.
- **`Options`** — configures cache bounds, decompressor registry, metrics, and logger.
- **`Metrics` / `Logger`** — observation interfaces with no-op defaults.
- **`EvictionReason`** — enum for why a cache entry was removed.
- **Sentinel errors** — `ErrReaderClosed`, `ErrInvalidSource`, `ErrEmptySourceID`, `ErrNilSourceFS`.

The `Reader` does not own any background goroutines. All work happens synchronously on the caller's goroutine (or the singleflight callback's goroutine).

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

**Registration validation:**

- Rejects nil `Decompressor`
- Rejects zero-length `Magic()` return
- Rejects empty byte slices within `Magic()`
- Rejects duplicate magic sequences (returns `ErrDuplicateMagic`)
- Defensive-copies all magic bytes at registration time

**Dispatch:** `Match` inspects the first `MaxMagicLen` bytes of a file. Entries are sorted by descending magic length so the first `HasPrefix` match is the longest (most specific) one.

### `decompress/lz4`

The official LZ4 frame-format plugin. Implements `Decompressor` using [`github.com/pierrec/lz4/v4`](https://github.com/pierrec/lz4). Allocates a 4× expansion buffer for decompression output, reused when the caller provides a `dst` with sufficient capacity.

### `internal/cache`

Bounded LRU cache keyed by `(FSName, Path)`. Not exported — used exclusively by `Reader`.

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

**Eviction order on `Put`:**

1. Lazy sweep — advance a cursor from the tail, dropping up to `min(8, len/16+1)` expired entries
2. Count eviction — evict LRU tail while `Len > MaxItems`
3. Size eviction — evict LRU tail while `Bytes > MaxBytes`

**Passive age eviction on `Get`:** if a requested entry has exceeded `MaxAge`, it is evicted and a miss is returned.

**Concurrency:** protected by `sync.Mutex`. No background goroutines.

### `internal/leakcheck`

Test infrastructure. Provides `Check(m *testing.M) int` which runs a test suite and then inspects the `runtime/pprof` `goroutineleak` profile. Each test package uses this in its `TestMain`.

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
    Note over G1,SF: G1 is the first caller — executes the callback

    G2->>LRU: Get("app", "data.lz4")
    LRU-->>G2: miss
    G2->>SF: Do("app\x00data.lz4")
    Note over G2,SF: G2 blocks — same key in flight

    G3->>LRU: Get("app", "data.lz4")
    LRU-->>G3: miss
    G3->>SF: Do("app\x00data.lz4")
    Note over G3,SF: G3 also blocks

    Note over G1,FS: Only G1 performs I/O
    G1->>FS: Open("data.lz4")
    G1->>FS: ReadAll
    G1->>DEC: Match → Decompress
    G1->>LRU: Put(key, decompressed)
    G1-->>SF: return bytes

    SF-->>G1: bytes
    SF-->>G2: bytes (shared result)
    SF-->>G3: bytes (shared result)
```

Key properties:

- **Singleflight key** is `sourceID + "\x00" + path` — collision-free since source IDs are validated as non-empty.
- **Cache isolation:** sources with different IDs have independent cache namespaces and independent singleflight keys.
- **No thundering herd:** all concurrent readers of the same `(source, path)` share one in-flight operation.

---

## Cache key design

```go
type Key struct {
    FSName string  // Source.ID — the cache namespace
    Path   string  // file path within the fs.FS
}
```

Two sources can serve the same logical file path without colliding in the cache. This allows independent cache lifetimes and invalidation scopes per filesystem.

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
end
```

- `ErrInvalidSource` wraps either `ErrEmptySourceID` or `ErrNilSourceFS`, so `errors.Is(err, ErrInvalidSource)` catches both.
- `ErrDuplicateMagic` is wrapped with `fmt.Errorf("%w: ...")` to preserve `errors.Is` while including the conflicting magic bytes and decompressor name.
