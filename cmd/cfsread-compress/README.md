# cfsread-compress

Compress assets in place before embedding them in an application that reads them with cfsread.

```sh
go run github.com/lbe/cfsread/cmd/cfsread-compress -codec=zstd ./assets
```

In a `go:generate` directive:

```go
//go:generate go run github.com/lbe/cfsread/cmd/cfsread-compress ./assets
```

LZ4 is the default. Use `-codec=zstd` for Zstandard and register the matching decoder in your reader.

Use `-level` to select the compression effort for the chosen codec. LZ4 accepts `default`, `3`, `6`, and `9`. Zstd accepts `fastest`, `default`, `better`, and `best`. The default for both codecs is `default`.

The command walks regular files recursively and keeps their names and permissions. It does not follow symlinks. LZ4 frames include the original content size, which the LZ4 decoder uses to size its output. The command skips empty files, files that already have a known compression prefix, and files that do not get smaller. With `-codec=zstd` it also skips inputs larger than the default decoder's 64 MiB limit. If you lower the decoder's limit, files above the new limit fail to read.

The command prints one `ok` or `skip` line per file to stdout. An invalid flag or codec and level combination exits with status 2 before any file changes. The first file error stops the walk with status 1. Files replaced before the error stay compressed.

To switch codecs, run the command on a fresh copy of the original assets.
