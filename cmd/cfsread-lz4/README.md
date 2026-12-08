# cfsread-lz4

**Deprecated.** Use [cfsread-compress](../cfsread-compress/README.md), which writes LZ4 by default. Its LZ4 frames include the decoded size, so its output bytes differ from this command's output.

`cfsread-lz4` compresses the files in a directory tree with the LZ4 frame format. It keeps file names and replaces only the content. When run with no directory, it prints its usage and the deprecation notice to stderr.

## Usage with go:generate

Add a generate directive in one of your `.go` files:

```go
//go:generate go run github.com/lbe/cfsread/cmd/cfsread-lz4 ./assets
```

Then run:

```bash
go generate ./...
```

## Direct usage

```bash
go run github.com/lbe/cfsread/cmd/cfsread-lz4 <directory>
```

## Behavior

- Walks `<directory>` recursively and compresses each regular file in place with the LZ4 frame format.
- Processes only regular files. It skips directories, symlinks, pipes, devices, and other special files.
- Skips files whose leading bytes match a known compressed format:
  gzip, bzip2, xz, lz4, zstd, zip, rar, 7z, zlib
- Skips files that do not shrink under LZ4 compression (frame overhead exceeds savings).
- Skips empty files.
- Preserves original file permissions.
- Writes to a temporary file in the same directory, then renames it over the original. A crash during the write does not leave a truncated file.
- Stops at the first error and exits with status 1. Files replaced before the error stay compressed.

## Output

Prints one line per file to stdout:

```
ok    assets/template.html (8192 → 3214 bytes, 61% reduction)
skip  assets/image.png (no size reduction: 45012 → 45180 bytes)
skip  assets/data.gz (already compressed)
```

## Integration with cfsread

`cfsread.Reader` decompresses these files when the LZ4 decompressor is registered:

```go
reg := decompress.NewRegistry()
reg.Register(lz4.New())

r := cfsread.New(cfsread.Options{Registry: reg})
data, err := r.Read(ctx, src, "template.html") // returns the decompressed bytes
```
