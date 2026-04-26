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
type Source struct {
	ID string
	FS fs.FS
}

// NewRootSource opens dir as an *os.Root and returns a Source whose FS is
// confined to dir. The returned io.Closer must be closed when done.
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
