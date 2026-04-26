# cfsread-lz4

Recursively compress files in a directory using LZ4 frame format. File names are preserved — only the content is replaced.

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

- Walks `<directory>` recursively, compressing each regular file in-place using LZ4 frame format.
- Only regular files are processed — directories, symlinks, pipes, devices, and other special files are skipped.
- Skips files whose leading bytes match a known compressed format:
  gzip, bzip2, xz, lz4, zstd, zip, rar, 7z, zlib
- Skips files that do not shrink under LZ4 compression (frame overhead exceeds savings).
- Skips empty files.
- Preserves original file permissions.
- Writes to a temporary file in the same directory, then renames over the original for atomic replacement. A crash mid-write will not leave a truncated file.

## Output

Prints one line per file to stdout:

```
ok    assets/template.html (8192 → 3214 bytes, 61% reduction)
skip  assets/image.png (no size reduction: 45012 → 45180 bytes)
skip  assets/data.gz (already compressed)
```

## Integration with cfsread

Files compressed with this tool are automatically decompressed by `cfsread.Reader` when the LZ4 decompressor is registered:

```go
reg := decompress.NewRegistry()
reg.Register(lz4.New())

r := cfsread.New(cfsread.Options{Registry: reg})
data, err := r.Read(ctx, src, "template.html") // transparently decompressed
```
