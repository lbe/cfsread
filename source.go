// Package cfsread provides tools for reading and decompressing files from
// filesystem sources.
package cfsread

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// Source pairs an io/fs.FS with a stable identity used for cache namespacing.
// Two Sources with the same ID share cache entries; distinct IDs are isolated.
//
// Use a Source directly with an embed.FS or fstest.MapFS:
//
//	src := cfsread.Source{ID: "assets", FS: myEmbedFS}
//
// For filesystem-confined access, use NewRootSource.
type Source struct {
	// ID is the cache namespace for this source. Must be non-empty and unique
	// per logical filesystem if cache isolation is desired.
	ID string
	// FS is the underlying filesystem. Any io/fs.FS implementation is accepted.
	FS fs.FS
}

// NewRootSource opens dir as an *os.Root and returns a Source whose FS is
// confined to dir. Path traversal ("../") and symlink escapes are rejected
// by the OS. The returned io.Closer must be called when the Source is no
// longer needed to release the underlying file descriptor.
//
// Returns an error if id is empty or dir does not exist.
func NewRootSource(id, dir string) (Source, io.Closer, error) {
	if id == "" {
		return Source{}, nil, errors.New("cfsread: empty source id")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Source{}, nil, fmt.Errorf("cfsread: open root %q: %w", dir, err)
	}
	return Source{ID: id, FS: root.FS()}, root, nil
}
