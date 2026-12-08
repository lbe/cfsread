package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPathParts(t *testing.T) {
	tests := []struct {
		name string
		want []string
	}{
		{"top/web/static/app.css", []string{"top", "web", "static", "app.css"}},
		{"top//web/./x", []string{"top", "web", "x"}},
		{"/abs/x", []string{"/", "abs", "x"}},
		{"top/a/../b", []string{"top", "a", "..", "b"}},
		{"top/", []string{"top"}},
	}
	for _, tt := range tests {
		if got := pathParts(tt.name); !slices.Equal(got, tt.want) {
			t.Errorf("pathParts(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestSelected(t *testing.T) {
	tests := []struct {
		selected func([]string) bool
		path     string
		want     bool
	}{
		{sfpgSelected, "web/static/app.css", true},
		{sfpgSelected, "web/templates/layout/base.html", true},
		{sfpgSelected, "web/static/.keep", false},
		{sfpgSelected, "web/static/_draft/x.css", false},
		{sfpgSelected, "web/other/x.css", false},
		{sfpgSelected, "web", false},
		{perlSelected, "lib/strict.pm", true},
		{perlSelected, "lib/File/Spec.pm", true},
		{perlSelected, "cpan/Digest-SHA/lib/Digest/SHA.pm", true},
		{perlSelected, "dist/Carp/lib/Carp.pm", true},
		{perlSelected, "ext/POSIX/lib/POSIX.pm", true},
		{perlSelected, "cpan/Digest-SHA/t/lib/Test.pm", false},
		{perlSelected, "lib/strict.t", false},
		{perlSelected, "t/lib/x.pm", false},
	}
	for _, tt := range tests {
		if got := tt.selected(strings.Split(tt.path, "/")); got != tt.want {
			t.Errorf("selected(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

type entry struct {
	name     string
	typeflag byte
	data     string
}

func writeArchive(t *testing.T, entries []entry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		header := &tar.Header{Name: e.name, Typeflag: e.typeflag, Mode: 0o644, Size: int64(len(e.data))}
		switch e.typeflag {
		case tar.TypeXGlobalHeader:
			header = &tar.Header{Typeflag: e.typeflag, PAXRecords: map[string]string{"comment": "sha"}}
		case tar.TypeSymlink:
			header.Linkname, header.Size = "target", 0
		case tar.TypeDir:
			header.Size = 0
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Size > 0 {
			if _, err := tw.Write([]byte(e.data)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "archive.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUnpack(t *testing.T) {
	archive := writeArchive(t, []entry{
		{typeflag: tar.TypeXGlobalHeader},
		{name: "sfpg-go-c3daf41/", typeflag: tar.TypeDir},
		{name: "sfpg-go-c3daf41/web/static/app.css", typeflag: tar.TypeReg, data: "body{}"},
		{name: "sfpg-go-c3daf41/web/static/.keep", typeflag: tar.TypeReg, data: "hidden"},
		{name: "sfpg-go-c3daf41/web/static/link.css", typeflag: tar.TypeSymlink},
		{name: "sfpg-go-c3daf41/web/templates/index.html", typeflag: tar.TypeReg, data: "<html>"},
		{name: "sfpg-go-c3daf41/README.md", typeflag: tar.TypeReg, data: "readme"},
	})
	want := map[string]string{"web/static/app.css": "body{}", "web/templates/index.html": "<html>"}
	manifest := map[string]string{}
	for name, data := range want {
		manifest[name] = sha256Hex([]byte(data))
	}
	c := corpus{name: "test", files: 2, bytes: 12, manifestSHA: manifestDigest(manifest), selected: sfpgSelected}

	destination := t.TempDir()
	if err := unpack(c, archive, destination); err != nil {
		t.Fatalf("unpack() = %v", err)
	}
	var got []string
	err := filepath.WalkDir(destination, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(destination, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path) //nolint:gosec // test temp dir
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		got = append(got, name)
		if string(data) != want[name] {
			t.Errorf("%s = %q, want %q", name, data, want[name])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Errorf("unpack wrote %q, want %d files", got, len(want))
	}
}

func TestUnpackRejects(t *testing.T) {
	file := func(name string) entry { return entry{name: name, typeflag: tar.TypeReg, data: "package x;"} }
	tests := []struct {
		name    string
		corpus  corpus
		entries []entry
		want    string
	}{
		{
			name:    "archive checksum",
			corpus:  corpus{name: "perl", files: 1, bytes: 10, archiveSHA: "00", selected: perlSelected},
			entries: []entry{file("perl/lib/a.pm")},
			want:    "archive checksum mismatch",
		},
		{
			name:    "parent directory",
			corpus:  corpus{name: "perl", files: 1, bytes: 10, selected: perlSelected},
			entries: []entry{file("perl/lib/../a.pm")},
			want:    "unexpected archive path",
		},
		{
			name:    "duplicate",
			corpus:  corpus{name: "perl", files: 1, bytes: 10, selected: perlSelected},
			entries: []entry{file("perl/lib/a.pm"), file("perl/lib/a.pm")},
			want:    "duplicate file",
		},
		{
			name:    "count",
			corpus:  corpus{name: "perl", files: 2, bytes: 10, selected: perlSelected},
			entries: []entry{file("perl/lib/a.pm")},
			want:    "file count or byte total",
		},
		{
			name:    "manifest",
			corpus:  corpus{name: "sfpg", files: 1, bytes: 10, manifestSHA: "00", selected: sfpgSelected},
			entries: []entry{file("sfpg/web/static/a.js")},
			want:    "manifest checksum mismatch",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := unpack(tt.corpus, writeArchive(t, tt.entries), t.TempDir())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("unpack() = %v, want error containing %q", err, tt.want)
			}
		})
	}
}
