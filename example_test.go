package cfsread_test

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	lz4pkg "github.com/pierrec/lz4/v4"

	"github.com/lbe/cfsread"
	"github.com/lbe/cfsread/decompress"
	"github.com/lbe/cfsread/decompress/lz4"
)

//go:embed testdata/*
var exampleEmbedded embed.FS

func exampleEmbedSub() (fs.FS, error) {
	return fs.Sub(exampleEmbedded, "testdata")
}

func Example_basic() {
	sub, err := exampleEmbedSub()
	if err != nil {
		fmt.Fprintf(os.Stderr, "embed sub: %v\n", err)
		return
	}
	src := cfsread.Source{ID: "embed", FS: sub}
	r := cfsread.New(cfsread.Options{})

	data, err := r.Read(context.Background(), src, "hello.txt")
	if err != nil {
		fmt.Fprintf(os.Stderr, "read: %v\n", err)
		return
	}
	fmt.Printf("%s", data)

	// Subsequent reads are served from the LRU cache (zero alloc).
	if _, err := r.Read(context.Background(), src, "hello.txt"); err != nil {
		fmt.Fprintf(os.Stderr, "cached read: %v\n", err)
		return
	}

	// Output:
	// hello world
}

func Example_withLZ4() {
	// Create a temporary filesystem with an LZ4-compressed file.
	dir, err := os.MkdirTemp("", "cfsread-example")
	if err != nil {
		fmt.Fprintf(os.Stderr, "temp dir: %v\n", err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()

	// Compress data using the LZ4 frame format.
	plain := []byte("decompressed content")
	var buf bytes.Buffer
	w := lz4pkg.NewWriter(&buf)
	if _, err := w.Write(plain); err != nil {
		fmt.Fprintf(os.Stderr, "lz4 write: %v\n", err)
		return
	}
	if err := w.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "lz4 close: %v\n", err)
		return
	}
	compressed := buf.Bytes()

	if err := os.WriteFile(filepath.Join(dir, "data.lz4"), compressed, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "write: %v\n", err)
		return
	}

	// Register the LZ4 decompressor and read.
	reg := decompress.NewRegistry()
	if err := reg.Register(lz4.New()); err != nil {
		fmt.Fprintf(os.Stderr, "register: %v\n", err)
		return
	}

	src, closer, err := cfsread.NewRootSource("tmp", dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "root source: %v\n", err)
		return
	}
	defer func() { _ = closer.Close() }()

	r := cfsread.New(cfsread.Options{Registry: reg})
	data, err := r.Read(context.Background(), src, "data.lz4")
	if err != nil {
		fmt.Fprintf(os.Stderr, "read: %v\n", err)
		return
	}
	fmt.Printf("%s", data)

	// Output:
	// decompressed content
}

func Example_rootSource() {
	// Create a temporary directory with a file.
	dir, err := os.MkdirTemp("", "cfsread-example")
	if err != nil {
		fmt.Fprintf(os.Stderr, "temp dir: %v\n", err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()

	if err := os.WriteFile(filepath.Join(dir, "msg.txt"), []byte("from root\n"), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "write: %v\n", err)
		return
	}

	// NewRootSource confines reads to dir — path traversal and symlink
	// escapes are rejected by the operating system.
	src, closer, err := cfsread.NewRootSource("app-data", dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "root source: %v\n", err)
		return
	}
	defer func() { _ = closer.Close() }()

	r := cfsread.New(cfsread.Options{})
	data, err := r.Read(context.Background(), src, "msg.txt")
	if err != nil {
		fmt.Fprintf(os.Stderr, "read: %v\n", err)
		return
	}
	fmt.Printf("%s", data)

	// Output:
	// from root
}

func Example_invalidation() {
	// Use an in-memory filesystem so we can mutate it.
	memFS := &mutableMapFS{files: map[string][]byte{
		"config.txt": []byte("v1"),
	}}
	src := cfsread.Source{ID: "mem", FS: memFS}
	r := cfsread.New(cfsread.Options{})

	data, _ := r.Read(context.Background(), src, "config.txt")
	fmt.Printf("first read: %s\n", data)

	// External change — update the underlying file.
	memFS.files["config.txt"] = []byte("v2")

	// Cache still holds the old data.
	data, _ = r.Read(context.Background(), src, "config.txt")
	fmt.Printf("cached: %s\n", data)

	// Invalidate the stale entry and re-read.
	r.Invalidate("mem", "config.txt")
	data, _ = r.Read(context.Background(), src, "config.txt")
	fmt.Printf("refreshed: %s\n", data)

	// Output:
	// first read: v1
	// cached: v1
	// refreshed: v2
}

// ---------------------------------------------------------------------------
// Test helpers for examples
// ---------------------------------------------------------------------------

// mutableMapFS is a minimal writable fs.FS for Example_invalidation.
type mutableMapFS struct {
	files map[string][]byte
}

func (m *mutableMapFS) Open(name string) (fs.File, error) {
	data, ok := m.files[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &byteReader{name: name, data: data}, nil
}

// byteReader implements fs.File backed by a []byte slice.
type byteReader struct {
	name string
	data []byte
	off  int
}

func (f *byteReader) Stat() (fs.FileInfo, error) {
	return &memFileInfo{name: f.name, size: int64(len(f.data))}, nil
}

func (f *byteReader) Read(b []byte) (int, error) {
	if f.off >= len(f.data) {
		return 0, io.EOF
	}
	n := copy(b, f.data[f.off:])
	f.off += n
	return n, nil
}

func (f *byteReader) Close() error { return nil }

// memFileInfo implements fs.FileInfo for in-memory files.
type memFileInfo struct {
	name string
	size int64
}

func (i *memFileInfo) Name() string       { return i.name }
func (i *memFileInfo) Size() int64        { return i.size }
func (i *memFileInfo) Mode() fs.FileMode  { return 0o444 }
func (i *memFileInfo) ModTime() time.Time { return time.Time{} }
func (i *memFileInfo) IsDir() bool        { return false }
func (i *memFileInfo) Sys() any           { return nil }
