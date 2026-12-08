# cfsread

[![Go Reference](https://pkg.go.dev/badge/github.com/lbe/cfsread.svg)](https://pkg.go.dev/github.com/lbe/cfsread)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Go Version](https://img.shields.io/badge/Go-1.26.0-blue.svg)](https://go.dev/dl/)
[![Go Report Card](https://goreportcard.com/badge/github.com/lbe/cfsread)](https://goreportcard.com/report/github.com/lbe/cfsread)
[![CI](https://github.com/lbe/cfsread/actions/workflows/ci.yml/badge.svg)](https://github.com/lbe/cfsread/actions/workflows/ci.yml)
[![Release](https://github.com/lbe/cfsread/actions/workflows/release.yml/badge.svg)](https://github.com/lbe/cfsread/actions/workflows/release.yml)
[![codecov](https://codecov.io/gh/lbe/cfsread/branch/main/graph/badge.svg)](https://codecov.io/gh/lbe/cfsread)

Cached file reader with transparent decompression and singleflight coalescing for Go.

## What it does

`cfsread` reads files from any `io/fs.FS` source, decompresses them based on magic-byte detection, and caches the results in a bounded LRU cache. Singleflight coalesces concurrent reads of the same file, so only one goroutine performs the I/O.

It is designed for read-mostly workloads that read the same files repeatedly, such as static assets and templates.

## Installation

```bash
go get github.com/lbe/cfsread
```

To install the asset compressor:

```bash
go install github.com/lbe/cfsread/cmd/cfsread-compress@latest
```

## Quick start

```go
package main

import (
    "context"
    "embed"
    "fmt"
    "io/fs"

    "github.com/lbe/cfsread"
    "github.com/lbe/cfsread/decompress"
    "github.com/lbe/cfsread/decompress/lz4"
)

//go:embed static/*
var embedded embed.FS

func main() {
    sub, err := fs.Sub(embedded, "static")
    if err != nil {
        panic(err)
    }
    src := cfsread.Source{ID: "app", FS: sub}

    // Registering decompressors is optional. Plain files pass through.
    reg := decompress.NewRegistry()
    if err := reg.Register(lz4.New()); err != nil {
        panic(err)
    }

    r := cfsread.New(cfsread.Options{
        MaxEntries: 1000,
        Registry:   reg,
    })
    defer r.Close()

    data, err := r.Read(context.Background(), src, "index.html")
    if err != nil {
        panic(err)
    }
    fmt.Println(string(data))
}
```

## Sources

A `Source` pairs an `io/fs.FS` with a stable string ID used for cache namespacing. The ID must be non-empty and unique per logical filesystem.

```go
// For an embed.FS, construct the Source directly.
src := cfsread.Source{ID: "embed", FS: myEmbedFS}

// NewRootSource confines reads to a directory and rejects traversal and symlink escapes.
src, closer, err := cfsread.NewRootSource("disk", "/var/data")
if err != nil {
    // handle error
}
defer closer.Close()
```

## Cache configuration

```go
r := cfsread.New(cfsread.Options{
    MaxBytes:   1 << 20,            // entries > 1 MB bypass the cache
    MaxEntries: 500,                // cap at 500 cached items
    MaxIdleAge: 10 * time.Minute,   // evict entries idle > 10 min
})
```

All bounds are optional. Zero means unlimited.

## Invalidation

```go
// Remove one cached entry.
r.Invalidate("disk", "config.yaml")

// Remove all entries for a filesystem.
r.InvalidateFS("disk")
```

## Observability

Implement `Metrics`, `Logger`, or both to observe the cache:

```go
type Metrics interface {
    IncCacheHit()
    IncCacheMiss()
    IncCacheBypass()
    IncEviction(reason EvictionReason)
    ObserveDecompress(name string, inBytes, outBytes int64, d time.Duration)
    ObserveRead(d time.Duration)
}

type Logger interface {
    Debugf(format string, args ...any)
    Infof(format string, args ...any)
}
```

Pass them via `Options.Metrics` and `Options.Logger`. No-op implementations (`NopMetrics`, `NopLogger`) are used by default.

## Optional Zstd decoding

Import `github.com/lbe/cfsread/decompress/zstd` and register it alongside LZ4 when constructing an asset reader. The caller owns the decoder and closes it after the final read.

```go
reg := decompress.NewRegistry()
if err := reg.Register(lz4.New()); err != nil {
    return err
}
decoder, err := zstd.New(zstd.Options{})
if err != nil {
    return err
}
defer decoder.Close()
if err := reg.Register(decoder); err != nil {
    return err
}
reader := cfsread.New(cfsread.Options{Registry: reg})
```

Zstd detection requires the standard frame prefix at the start of the file. The plugin defaults to a 64 MiB decoded-size limit and a 64 MiB frame window. These limits are separate from the reader's cache bounds. By default the plugin runs at most four decodes at once, or fewer when `GOMAXPROCS` is lower. Set `zstd.Options.Concurrency` to change it. A call that finds every slot busy waits and cannot be cancelled.

## Plugin authoring

Implement the `decompress.Decompressor` interface and register your implementation with a `decompress.Registry`.

- Implementations must be safe for concurrent use.
- `Magic` must return at least one non-empty byte sequence.
- If two decompressors share a magic prefix, `Register` returns an error.
- `Register` copies the magic bytes, so later changes to the returned slices have no effect.

## Error handling

`Read` returns typed sentinel errors for validation failures, supporting `errors.Is`:

```go
data, err := r.Read(ctx, src, name)
switch {
case errors.Is(err, cfsread.ErrReaderClosed):
    // reader was closed
case errors.Is(err, cfsread.ErrEmptySourceID):
    // Source.ID was empty
case errors.Is(err, cfsread.ErrNilSourceFS):
    // Source.FS was nil
}
```

The `decompress` package also exports sentinel errors for registration validation: `ErrNilDecompressor`, `ErrNoMagic`, `ErrEmptyMagic`, `ErrDuplicateMagic`.

## Performance characteristics

- **Zero-alloc cache hits.** Once a file is cached, `Read` returns the cached byte slice without allocating. The caller must not mutate the returned slice.
- **Singleflight coalescing.** Concurrent reads of the same `(source ID, path)` pair share one call that opens, reads, and decompresses the file. The other goroutines wait for its result.
- **Lazy eviction.** The cache checks idle age on access. It runs no background timer or goroutine.
- **Read buffer preallocation.** On a cache miss, `Read` sizes its read buffer from `Stat`.
- **LZ4 size hints.** `cfsread-compress` writes the decoded size into each LZ4 frame. The LZ4 plugin uses sizes up to 8 MiB to allocate its output once.

See [compression benchmarks](docs/COMPRESSION-BENCHMARKS.md) for measured LZ4 and Zstd sizes, latency, and memory.

## API overview

| Type / Function                   | Description                                |
| --------------------------------- | ------------------------------------------ |
| `Reader`                          | Core cached reader (thread-safe)           |
| `Reader.Read(ctx, src, name)`     | Read a file, using cache and decompression |
| `Reader.Invalidate(fsName, path)` | Remove one cached entry                    |
| `Reader.InvalidateFS(fsName)`     | Remove all entries for a filesystem        |
| `Reader.Close()`                  | Mark reader as closed                      |
| `Source`                          | `io/fs.FS` + string ID pair                |
| `NewRootSource(id, dir)`          | Confined `os.Root` source                  |
| `Options`                         | Cache bounds, registry, metrics, logger    |
| `decompress.Registry`             | Magic-byte dispatch table                  |
| `decompress.Decompressor`         | Plugin interface                           |
| `lz4.Decompressor`                | Official LZ4 frame-format plugin           |
| `zstd.Decompressor`               | Optional Zstandard frame-format plugin     |
| `Metrics` / `Logger`              | Observation interfaces                     |

## Pre-compressing assets

The `cfsread-compress` command compresses assets in place using LZ4 by default. Choose Zstd with `-codec=zstd` and register the matching decoder in your application.

```go
//go:generate go run github.com/lbe/cfsread/cmd/cfsread-compress -codec=zstd ./assets
```

The deprecated `cfsread-lz4` command still works. To migrate an existing directive, replace the command path with `github.com/lbe/cfsread/cmd/cfsread-compress`. LZ4 is the default codec. The new command writes the decoded size into each LZ4 frame, so its output bytes differ from `cfsread-lz4` output. To switch codecs, regenerate from the original assets. The command skips files that are already compressed.

See [cfsread-compress](cmd/cfsread-compress/README.md) for usage and skip rules.

## Architecture

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for package layout, data flow diagrams, and internal design.

## Development

Run the development tasks from the repository root with `go tool mage`. Go uses the Mage version pinned in `go.mod`.

| Command                  | Task                                                  |
| ------------------------ | ----------------------------------------------------- |
| `go tool mage -l`        | List available targets                                |
| `go tool mage test`      | Run tests with coverage                               |
| `go tool mage testRace`  | Run tests with the race detector                      |
| `go tool mage lint`      | Run golangci-lint                                     |
| `go tool mage format`    | Format files with gofmt and Prettier                  |
| `go tool mage bench`     | Run benchmarks with memory statistics                 |
| `go tool mage check`     | Run formatting, lint, and race tests in order         |
| `go tool mage clean`     | Clear the Go test cache                               |
| `go tool mage distClean` | Clear the test cache and remove local build artifacts |

Run `npm ci` once to install Prettier for `format` and `check`. The `format` and `check` targets rewrite files in place. The `lint` and `check` targets require `golangci-lint` on your PATH. See [Go race detector requirements](https://go.dev/doc/articles/race_detector#requirements) for supported platforms and C compiler requirements.

The `cmd/assetbench` benchmark runner is separate from the Mage targets. See [compression benchmarks](docs/COMPRESSION-BENCHMARKS.md) for its options.
