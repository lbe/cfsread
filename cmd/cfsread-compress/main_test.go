package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lbe/cfsread"
	"github.com/lbe/cfsread/decompress"
	"github.com/lbe/cfsread/decompress/lz4"
	"github.com/lbe/cfsread/decompress/zstd"
)

func TestRunCodecs(t *testing.T) {
	reg := decompress.NewRegistry()
	if err := reg.Register(lz4.New()); err != nil {
		t.Fatal(err)
	}
	decoder, err := zstd.New(zstd.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(decoder.Close)
	if err := reg.Register(decoder); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		flags []string
		magic []byte
	}{
		{name: "default", magic: lz4.New().Magic()[0]},
		{name: "lz4 3", flags: []string{"-level=3"}, magic: lz4.New().Magic()[0]},
		{name: "lz4 6", flags: []string{"-level=6"}, magic: lz4.New().Magic()[0]},
		{name: "lz4 9", flags: []string{"-level=9"}, magic: lz4.New().Magic()[0]},
		{name: "zstd", flags: []string{"-codec=zstd"}, magic: decoder.Magic()[0]},
		{name: "zstd fastest", flags: []string{"-codec=zstd", "-level=fastest"}, magic: decoder.Magic()[0]},
		{name: "zstd better", flags: []string{"-codec=zstd", "-level=better"}, magic: decoder.Magic()[0]},
		{name: "zstd best", flags: []string{"-codec=zstd", "-level=best"}, magic: decoder.Magic()[0]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "template.html")
			plain := bytes.Repeat([]byte("hello from the reader"), 200)
			if err := os.WriteFile(path, plain, 0o600); err != nil {
				t.Fatal(err)
			}
			args := slices.Concat(tt.flags, []string{dir})
			var stderr bytes.Buffer
			if code := run(args, io.Discard, &stderr); code != 0 {
				t.Fatalf("run(%v) = %d, want 0. stderr: %s", args, code, &stderr)
			}
			assets := os.DirFS(dir)
			compressed, err := fs.ReadFile(assets, "template.html")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(compressed, tt.magic) {
				t.Fatalf("run(%v) generated prefix %x, want %x", args, compressed[:min(4, len(compressed))], tt.magic)
			}
			reader := cfsread.New(cfsread.Options{Registry: reg})
			source := cfsread.Source{ID: tt.name, FS: assets}
			got, err := reader.Read(t.Context(), source, "template.html")
			if err != nil || !bytes.Equal(got, plain) {
				t.Errorf("Read(template.html) = %d bytes, %v, want %d original bytes", len(got), err, len(plain))
			}
			if code := run(args, io.Discard, &stderr); code != 0 {
				t.Fatalf("second run(%v) = %d, want 0. stderr: %s", args, code, &stderr)
			}
			got, err = fs.ReadFile(assets, "template.html")
			if err != nil || !bytes.Equal(got, compressed) {
				t.Errorf("second run(%v) changed an existing frame: %v", args, err)
			}
		})
	}
}

func TestRunRejectsInvalidOptionsBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "asset.txt")
	plain := bytes.Repeat([]byte("compressible asset"), 200)
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-codec=unknown", dir},
		{"-codec=lz4", "-level=best", dir},
		{"-codec=zstd", "-level=9", dir},
	} {
		var stderr bytes.Buffer
		if code := run(args, io.Discard, &stderr); code != 2 {
			t.Errorf("run(%v) = %d, want 2. stderr: %s", args, code, &stderr)
		}
		got, err := fs.ReadFile(os.DirFS(dir), "asset.txt")
		if err != nil || !bytes.Equal(got, plain) {
			t.Errorf("run(%v) changed the input: %v", args, err)
		}
	}
}

func TestRunInputLimitAppliesOnlyToZstd(t *testing.T) {
	if testing.Short() {
		t.Skip("writes files above the 64 MiB Zstd limit")
	}
	plain := bytes.Repeat([]byte("asset text above the decoded-size limit\n"), zstd.DefaultMaxDecodedBytes/40+1)
	plain = plain[:zstd.DefaultMaxDecodedBytes+1]
	tests := []struct {
		flags []string
		want  []byte
	}{
		{flags: []string{"-codec=zstd"}, want: plain[:4]},
		{want: lz4.New().Magic()[0]},
	}
	for _, tt := range tests {
		dir := t.TempDir()
		path := filepath.Join(dir, "large.txt")
		if err := os.WriteFile(path, plain, 0o600); err != nil {
			t.Fatal(err)
		}
		args := slices.Concat(tt.flags, []string{dir})
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("run(%v) = %d, want 0. stderr: %s", args, code, &stderr)
		}
		got, err := os.ReadFile(path) //nolint:gosec // test temp dir
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(got, tt.want) {
			t.Errorf("run(%v) wrote prefix %x, want %x. stdout: %s", args, got[:min(4, len(got))], tt.want, &stdout)
		}
	}
}
