package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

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

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test helper with known paths
	if err != nil {
		t.Fatal(err)
	}
	return data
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
	if !bytes.Contains(out, []byte(deprecationNotice)) {
		t.Errorf("usage does not name the replacement command: %s", out)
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
	if len(result) <= 4 || result[4]&0x08 != 0 {
		t.Error("legacy output should omit the LZ4 content-size field")
	}
}
