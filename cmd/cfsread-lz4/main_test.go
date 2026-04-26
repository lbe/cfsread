package main

import (
	"bytes"
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	lz4pkg "github.com/pierrec/lz4/v4"
)

func TestIsCompressed(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want bool
	}{
		{"gzip", []byte{0x1F, 0x8B, 0x08, 0x00}, true},
		{"bzip2", []byte{0x42, 0x5A, 0x68, 0x31}, true},
		{"xz", []byte{0xFD, 0x37, 0x7A, 0x58, 0x5A, 0x00, 0x00}, true},
		{"lz4", []byte{0x04, 0x22, 0x4D, 0x18, 0x00}, true},
		{"zstd", []byte{0x28, 0xB5, 0x2F, 0xFD, 0x00}, true},
		{"zip", []byte{0x50, 0x4B, 0x03, 0x04, 0x00}, true},
		{"rar v5", []byte{0x52, 0x61, 0x72, 0x21, 0x1A, 0x07, 0x01, 0x00}, true},
		{"7z", []byte{0x37, 0x7A, 0xBC, 0xAF, 0x27, 0x1C, 0x00}, true},
		{"zlib default", []byte{0x78, 0x9C, 0x00, 0x00}, true},
		{"zlib best", []byte{0x78, 0xDA, 0x00, 0x00}, true},
		{"plain text", []byte("hello world"), false},
		{"json", []byte(`{"key": "value"}`), false},
		{"html", []byte("<!DOCTYPE html>"), false},
		{"empty", []byte{}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := isCompressed(tc.data)
			if got != tc.want {
				t.Errorf("isCompressed(%v) = %v, want %v", tc.data[:min(len(tc.data), 8)], got, tc.want)
			}
		})
	}
}

// repeatable generates compressible payload of the given size.
func repeatable(seed string, size int) []byte {
	s := seed
	for len(s) < size {
		s += " " + seed
	}
	return []byte(s[:size])
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readDir(t *testing.T, dir string) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test helper with known paths
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func closeFile(t *testing.T, f *os.File) {
	t.Helper()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func makeDir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()

	// Large plain file — must be compressible enough for LZ4.
	plain := repeatable("hello world this is plain text for compression testing purposes", 2048)
	writeFile(t, filepath.Join(dir, "plain.txt"), plain)

	// Already gzip-compressed file.
	gzPath := filepath.Join(dir, "data.gz")
	f, err := os.Create(gzPath) //nolint:gosec // test temp dir
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	if _, err := gw.Write(repeatable("gz content", 500)); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	closeFile(t, f)

	// Already LZ4-compressed file.
	lz4Path := filepath.Join(dir, "data.lz4")
	lf, err := os.Create(lz4Path) //nolint:gosec // test temp dir
	if err != nil {
		t.Fatal(err)
	}
	lw := lz4pkg.NewWriter(lf)
	if _, err := lw.Write(repeatable("lz4 content", 500)); err != nil {
		t.Fatal(err)
	}
	if err := lw.Close(); err != nil {
		t.Fatal(err)
	}
	closeFile(t, lf)

	// Small file that won't compress well under LZ4 (frame overhead).
	writeFile(t, filepath.Join(dir, "small.bin"), []byte{0x01, 0x02})

	// Empty file — silently skipped.
	writeFile(t, filepath.Join(dir, "empty.txt"), []byte{})

	// Subdirectory with a compressible file.
	subDir := filepath.Join(dir, "sub")
	makeDir(t, subDir)
	subPlain := repeatable("subdirectory content that should compress well enough for lz4", 1024)
	writeFile(t, filepath.Join(subDir, "nested.txt"), subPlain)

	// Run compression.
	if err := run(dir); err != nil {
		t.Fatalf("run: %v", err)
	}

	// Verify plain.txt was compressed (starts with LZ4 magic).
	compressed := readFile(t, filepath.Join(dir, "plain.txt"))
	if len(compressed) == 0 {
		t.Fatal("plain.txt is empty after compression")
	}
	if !bytes.HasPrefix(compressed, []byte{0x04, 0x22, 0x4D, 0x18}) {
		t.Fatalf("plain.txt does not start with LZ4 magic: %x", compressed[:min(len(compressed), 4)])
	}

	// Verify gzip file is unchanged.
	gzData := readFile(t, gzPath)
	if !bytes.HasPrefix(gzData, []byte{0x1F, 0x8B}) {
		t.Fatal("gzip file was modified")
	}

	// Verify LZ4 file is unchanged.
	lz4Data := readFile(t, lz4Path)
	if !bytes.HasPrefix(lz4Data, []byte{0x04, 0x22, 0x4D, 0x18}) {
		t.Fatal("lz4 file was modified")
	}

	// Verify small file was NOT compressed (no size reduction).
	smallData := readFile(t, filepath.Join(dir, "small.bin"))
	if smallData[0] != 0x01 || smallData[1] != 0x02 {
		t.Fatal("small file was compressed despite no size reduction")
	}

	// Verify empty file is still empty.
	emptyData := readFile(t, filepath.Join(dir, "empty.txt"))
	if len(emptyData) != 0 {
		t.Fatal("empty file was modified")
	}

	// Verify subdirectory file was compressed.
	subData := readFile(t, filepath.Join(subDir, "nested.txt"))
	if !bytes.HasPrefix(subData, []byte{0x04, 0x22, 0x4D, 0x18}) {
		t.Fatalf("nested.txt does not start with LZ4 magic: %x", subData[:min(len(subData), 4)])
	}

	// Verify round-trip: decompress plain.txt and compare original content.
	r := lz4pkg.NewReader(bytes.NewReader(compressed))
	decompressed := make([]byte, len(plain))
	n, err := r.Read(decompressed)
	if err != nil {
		t.Fatalf("decompress: %v", err)
	}
	if string(decompressed[:n]) != string(plain) {
		t.Fatalf("round-trip mismatch: got %q, want %q", string(decompressed[:n]), string(plain))
	}
}

func TestIsCompressed_allKnownFormats(t *testing.T) {
	for i, m := range knownCompressedMagic {
		if !isCompressed(m) {
			t.Errorf("knownCompressedMagic[%d] (%x) not detected as compressed", i, m)
		}
	}
}

func TestRun_nonexistentDir(t *testing.T) {
	err := run("/no/such/directory/ever")
	if err == nil {
		t.Fatal("expected error for nonexistent directory")
	}
}

func TestRun_symlinkSkipped(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	writeFile(t, target, []byte("hello world hello world hello world"))
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink: %v", err)
	}

	if err := run(dir); err != nil {
		t.Fatalf("run: %v", err)
	}

	data := readFile(t, target)
	if string(data) != "hello world hello world hello world" {
		t.Fatal("symlink target was compressed — symlink should have been skipped")
	}
}

func TestCompressFile_readError(t *testing.T) {
	err := compressFile("/no/such/file/ever", nil)
	if err == nil {
		t.Fatal("expected error for unreadable file")
	}
}

func TestCompressFile_writeError(t *testing.T) {
	dir := t.TempDir()

	filePath := filepath.Join(dir, "readonly.txt")
	data := repeatable("compressible data for testing write failure", 512)
	writeFile(t, filePath, data)

	entries := readDir(t, dir)
	info, err := entries[0].Info()
	if err != nil {
		t.Fatal(err)
	}

	// Make the directory read-only so the temp file creation fails.
	if err := os.Chmod(dir, 0o555); err != nil { //nolint:gosec // test making dir read-only
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o755) }() //nolint:gosec // test cleanup

	err = compressFile(filePath, info)
	if err == nil {
		t.Fatal("expected error for write failure")
	}
}

func TestCompressFile_renameError(t *testing.T) {
	// Verify that if rename fails, the temp file is cleaned up.
	// This is hard to trigger on real filesystems since both files are
	// in the same directory. Instead, verify the normal path leaves no
	// temp files behind.
	dir := t.TempDir()
	filePath := filepath.Join(dir, "file.txt")
	writeFile(t, filePath, repeatable("data for rename test", 512))

	entries := readDir(t, dir)
	info, err := entries[0].Info()
	if err != nil {
		t.Fatal(err)
	}

	if err := compressFile(filePath, info); err != nil {
		t.Fatalf("compressFile: %v", err)
	}

	// Verify no temp files remain.
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".cfsread-lz4-") {
			t.Fatalf("temp file left behind: %s", f.Name())
		}
	}
}

func TestCompressFile_preservesPermissions(t *testing.T) {
	dir := t.TempDir()

	filePath := filepath.Join(dir, "executable.sh")
	data := repeatable("#!/bin/sh echo hello world from a shell script", 1024)
	writeFile(t, filePath, data)
	if err := os.Chmod(filePath, 0o755); err != nil { //nolint:gosec // test verifying permission preservation
		t.Fatal(err)
	}

	entries := readDir(t, dir)
	info, err := entries[0].Info()
	if err != nil {
		t.Fatal(err)
	}

	if err := compressFile(filePath, info); err != nil {
		t.Fatalf("compressFile: %v", err)
	}

	result := readFile(t, filePath)
	if !bytes.HasPrefix(result, []byte{0x04, 0x22, 0x4D, 0x18}) {
		t.Fatalf("file not compressed: %x", result[:min(len(result), 4)])
	}

	newInfo, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if newInfo.Mode().Perm() != 0o755 {
		t.Errorf("permissions changed: got %o, want %o", newInfo.Mode().Perm(), 0o755)
	}
}

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}

func TestMainFunc_noArgs(t *testing.T) {
	if os.Getenv("_TEST_MAIN") == "noargs" {
		os.Args = []string{"cfsread-lz4"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestMainFunc_noArgs") //nolint:gosec // subprocess test pattern
	cmd.Env = append(os.Environ(), "_TEST_MAIN=noargs")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected non-zero exit when no args provided")
	}
	if !bytes.Contains(out, []byte("usage: cfsread-lz4")) {
		t.Fatalf("expected usage message, got: %s", out)
	}
}

func TestMainFunc_nonexistentDir(t *testing.T) {
	if os.Getenv("_TEST_MAIN") == "noent" {
		os.Args = []string{"cfsread-lz4", "/no/such/dir"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestMainFunc_nonexistentDir") //nolint:gosec // subprocess test pattern
	cmd.Env = append(os.Environ(), "_TEST_MAIN=noent")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected non-zero exit for nonexistent directory")
	}
	if !bytes.Contains(out, []byte("error:")) {
		t.Fatalf("expected error message, got: %s", out)
	}
}

func TestMainFunc_success(t *testing.T) {
	if os.Getenv("_TEST_MAIN") == "ok" {
		dir := os.Getenv("_TEST_DIR")
		os.Args = []string{"cfsread-lz4", dir}
		main()
		return
	}

	dir := t.TempDir()
	data := repeatable("test data for successful compression run", 1024)
	writeFile(t, filepath.Join(dir, "file.txt"), data)

	cmd := exec.Command(os.Args[0], "-test.run=TestMainFunc_success") //nolint:gosec // subprocess test pattern
	cmd.Env = append(os.Environ(), "_TEST_MAIN=ok", "_TEST_DIR="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("expected success, got: %s", out)
	}
	if !bytes.Contains(out, []byte("ok    ")) {
		t.Fatalf("expected compression output, got: %s", out)
	}

	result := readFile(t, filepath.Join(dir, "file.txt"))
	if !bytes.HasPrefix(result, []byte{0x04, 0x22, 0x4D, 0x18}) {
		t.Fatalf("file not compressed: %x", result[:min(len(result), 4)])
	}
}
