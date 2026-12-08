// Package assetcompress compresses assets in-place for the command-line tools.
package assetcompress

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Options controls the encoder and status output used by Run.
type Options struct {
	// Encode returns a complete compressed frame for one file.
	Encode func([]byte) ([]byte, error)
	// Output receives status lines for files that are compressed or skipped.
	Output io.Writer
	// MaxInputBytes limits the size passed to Encode. Zero permits any size.
	MaxInputBytes int
}

// Run recursively compresses regular files in dir and stops at the first error.
func Run(dir string, opts Options) error {
	return filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("stat %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		return opts.compressFile(path, info)
	})
}

func (opts Options) compressFile(path string, info fs.FileInfo) error {
	if opts.MaxInputBytes > 0 && info.Size() > int64(opts.MaxInputBytes) {
		opts.reportOversize(path, info.Size())
		return nil
	}
	data, err := os.ReadFile(path) //nolint:gosec // path comes from filepath.WalkDir
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) == 0 {
		return nil
	}
	// Status output is best effort, including when stdout is a closed pipe.
	if isCompressed(data) {
		_, _ = fmt.Fprintf(opts.Output, "skip  %s (already compressed)\n", path)
		return nil
	}
	if opts.MaxInputBytes > 0 && len(data) > opts.MaxInputBytes {
		opts.reportOversize(path, int64(len(data)))
		return nil
	}
	encoded, err := opts.Encode(data)
	if err != nil {
		return fmt.Errorf("compress %s: %w", path, err)
	}
	if len(encoded) >= len(data) {
		_, _ = fmt.Fprintf(opts.Output, "skip  %s (no size reduction: %d → %d bytes)\n", path, len(data), len(encoded))
		return nil
	}
	if err := replaceFile(path, encoded, info.Mode()); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(opts.Output, "ok    %s (%d → %d bytes, %.0f%% reduction)\n",
		path, len(data), len(encoded), float64(len(data)-len(encoded))/float64(len(data))*100)
	return nil
}

func (opts Options) reportOversize(path string, size int64) {
	_, _ = fmt.Fprintf(opts.Output, "skip  %s (%d bytes exceeds the %d-byte decoded-size limit)\n", path, size, opts.MaxInputBytes)
}

func replaceFile(path string, data []byte, mode fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cfsread-compress-*")
	if err != nil {
		return fmt.Errorf("create temp %s: %w", path, err)
	}
	tmpName := tmp.Name()
	replaced := false
	defer func() {
		if !replaced {
			_ = os.Remove(tmpName) //nolint:gosec // cleanup of this invocation's temp file
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp %s: %w", path, err)
	}
	if err := os.Chmod(tmpName, mode); err != nil { //nolint:gosec // preserve source permissions
		return fmt.Errorf("chmod temp %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil { //nolint:gosec // replace an asset selected by WalkDir
		return fmt.Errorf("rename temp %s: %w", path, err)
	}
	replaced = true
	return nil
}
