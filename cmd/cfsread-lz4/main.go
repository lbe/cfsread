// cfsread-lz4 recursively compresses files in a directory using LZ4 frame
// format. File names are not changed — only the content is replaced.
//
// Usage as a go:generate directive:
//
//	//go:generate go run github.com/lbe/cfsread/cmd/cfsread-lz4 ./assets
//
// Files whose leading bytes match a known compressed format (gzip, bzip2,
// xz, lz4, zstd, zip, rar, 7z, zlib) are skipped. Files that do not shrink
// under LZ4 compression are also skipped.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	lz4pkg "github.com/pierrec/lz4/v4"
)

// knownCompressedMagic lists magic byte sequences for well-known compressed
// formats. Files starting with any of these are skipped.
var knownCompressedMagic = [][]byte{
	// rar v5
	{0x52, 0x61, 0x72, 0x21, 0x1A, 0x07, 0x01, 0x00},
	// xz
	{0xFD, 0x37, 0x7A, 0x58, 0x5A, 0x00},
	// 7z
	{0x37, 0x7A, 0xBC, 0xAF, 0x27, 0x1C},
	// rar v1.5+
	{0x52, 0x61, 0x72, 0x21, 0x1C, 0x07},
	// zstd
	{0x28, 0xB5, 0x2F, 0xFD},
	// lz4 frame
	{0x04, 0x22, 0x4D, 0x18},
	// zip / jar / apk
	{0x50, 0x4B, 0x03, 0x04},
	// bzip2 ("BZh")
	{0x42, 0x5A, 0x68},
	// gzip
	{0x1F, 0x8B},
	// zlib (valid 2-byte headers: CM=8, CINFO=7, FCHECK varies)
	{0x78, 0x01},
	{0x78, 0x5E},
	{0x78, 0x9C},
	{0x78, 0xDA},
}

var maxMagicLen int

func init() {
	for _, m := range knownCompressedMagic {
		if len(m) > maxMagicLen {
			maxMagicLen = len(m)
		}
	}
}

// isCompressed reports whether head starts with a known compressed-format magic.
func isCompressed(head []byte) bool {
	for _, m := range knownCompressedMagic {
		if bytes.HasPrefix(head, m) {
			return true
		}
	}
	return false
}

func main() {
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintf(os.Stderr, "usage: cfsread-lz4 <directory>\n")
		fmt.Fprintf(os.Stderr, "  Recursively compresses files in <directory> using LZ4 frame format.\n")
		fmt.Fprintf(os.Stderr, "  Files already compressed in a known format are skipped.\n")
		fmt.Fprintf(os.Stderr, "  File names are not changed.\n")
		os.Exit(1)
	}

	dir := flag.Arg(0)
	if err := run(dir); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(dir string) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("stat %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return nil
		}

		return compressFile(path, info)
	})
}

func compressFile(path string, info fs.FileInfo) error {
	data, err := os.ReadFile(path) //nolint:gosec // path comes from filepath.WalkDir
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}

	if len(data) == 0 {
		return nil
	}

	head := data
	if len(head) > maxMagicLen {
		head = head[:maxMagicLen]
	}
	if isCompressed(head) {
		fmt.Printf("skip  %s (already compressed)\n", path)
		return nil
	}

	var buf bytes.Buffer
	w := lz4pkg.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("compress %s: %w", path, err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("compress %s: %w", path, err)
	}

	if buf.Len() >= len(data) {
		fmt.Printf("skip  %s (no size reduction: %d → %d bytes)\n", path, len(data), buf.Len())
		return nil
	}

	// Write to a temp file in the same directory, then rename for atomic replacement.
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".cfsread-lz4-*")
	if err != nil {
		return fmt.Errorf("create temp %s: %w", path, err)
	}
	tmpName := tmp.Name()

	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName) //nolint:gosec // cleanup path from WalkDir
		return fmt.Errorf("write temp %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName) //nolint:gosec // cleanup path from WalkDir
		return fmt.Errorf("close temp %s: %w", path, err)
	}
	if err := os.Chmod(tmpName, info.Mode()); err != nil { //nolint:gosec // tmpName is in same dir as path from WalkDir
		_ = os.Remove(tmpName) //nolint:gosec // cleanup path from WalkDir
		return fmt.Errorf("chmod temp %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil { //nolint:gosec // both paths from WalkDir
		_ = os.Remove(tmpName) //nolint:gosec // cleanup path from WalkDir
		return fmt.Errorf("rename temp %s: %w", path, err)
	}

	fmt.Printf("ok    %s (%d → %d bytes, %.0f%% reduction)\n",
		path, len(data), buf.Len(),
		float64(len(data)-buf.Len())/float64(len(data))*100)
	return nil
}
