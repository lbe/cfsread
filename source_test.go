package cfsread_test

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/lbe/cfsread"
)

//go:embed testdata/*
var embedded embed.FS

func TestSource_FromEmbedFS_Reads(t *testing.T) {
	sub, err := fs.Sub(embedded, "testdata")
	if err != nil {
		t.Fatalf("fs.Sub: %v", err)
	}
	src := cfsread.Source{ID: "test", FS: sub}

	data, err := fs.ReadFile(src.FS, "hello.txt")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if got := string(data); got != "hello world\n" {
		t.Errorf("got %q, want %q", got, "hello world\n")
	}
}

func TestNewRootSource_ReadsFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello world\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	src, closer, err := cfsread.NewRootSource("tmp", dir)
	if err != nil {
		t.Fatalf("NewRootSource: %v", err)
	}
	t.Cleanup(func() { _ = closer.Close() })

	data, err := fs.ReadFile(src.FS, "hello.txt")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if got := string(data); got != "hello world\n" {
		t.Errorf("got %q, want %q", got, "hello world\n")
	}
}

func TestNewRootSource_RejectsParentTraversal(t *testing.T) {
	dir := t.TempDir()

	src, closer, err := cfsread.NewRootSource("tmp", dir)
	if err != nil {
		t.Fatalf("NewRootSource: %v", err)
	}
	t.Cleanup(func() { _ = closer.Close() })

	_, err = fs.ReadFile(src.FS, "../escape")
	if err == nil {
		t.Fatal("expected error for parent traversal, got nil")
	}
}

func TestNewRootSource_RejectsSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "evil")
	if err := os.Symlink("/etc/passwd", link); err != nil {
		t.Skipf("symlink: %v", err)
	}

	src, closer, err := cfsread.NewRootSource("tmp", dir)
	if err != nil {
		t.Fatalf("NewRootSource: %v", err)
	}
	t.Cleanup(func() { _ = closer.Close() })

	_, err = fs.ReadFile(src.FS, "evil")
	if err == nil {
		t.Fatal("expected error for symlink escape, got nil")
	}
}

func TestNewRootSource_EmptyIDErrors(t *testing.T) {
	dir := t.TempDir()

	_, _, err := cfsread.NewRootSource("", dir)
	if err == nil {
		t.Fatal("expected error for empty id, got nil")
	}
}

func TestNewRootSource_MissingDirErrors(t *testing.T) {
	_, _, err := cfsread.NewRootSource("nope", "/no/such/directory/ever")
	if err == nil {
		t.Fatal("expected error for missing dir, got nil")
	}
}
